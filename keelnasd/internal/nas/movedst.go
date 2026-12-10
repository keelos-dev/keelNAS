package nas

// Moving data between two keelNAS (docs/09), the target side, mode 1 ("全部搬过去") ending in
// "结束": pair with the source's token line, plan (pre-checks: name clashes, uid/gid clashes,
// space), then a task that makes an end snapshot on the source, estimates exactly, receives
// every dataset (the first picked snapshot full, then -i between neighbours, then the end
// snapshot; `zfs receive -u -s`, resumed with the receive token when a stream breaks), makes
// the local users and takes over the retention. "finish" makes the datasets read-write,
// mounts them, turns the shares and iSCSI targets on and lets the source drop its end
// snapshot. Tasks are kept in move-tasks.json on the system disk and go on after a restart.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const moveTasksFile = "move-tasks.json" // next to state.json, system disk only (holds the source's secret)

// mvRetries: a broken stream is taken up again this many times (with the resume token)
// before the task fails; mvRetryWait between the tries (tests set it to 0).
var (
	mvRetries   = 3
	mvRetryWait = 30 * time.Second
)

// MoveSource is where a task takes its data from (the token line's parts and what info said).
type MoveSource struct {
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Secret  string `json:"secret,omitempty"` // never shown by the API
	Pin     string `json:"pin"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (m MoveSource) backup() BackupSource {
	return BackupSource{Host: m.Host, Port: m.Port, Secret: m.Secret, Pin: m.Pin}
}

// MoveItem is one dataset (or iSCSI volume) of a task.
type MoveItem struct {
	Source   string            `json:"source"`          // the dataset on the source
	Target   string            `json:"target"`          // here
	Type     string            `json:"type"`            // filesystem, volume
	Share    string            `json:"share,omitempty"` // its share's name here
	LUN      string            `json:"lun,omitempty"`   // its LUN's name here
	Ours     bool              `json:"ours"`
	Snaps    []string          `json:"snaps"` // the picked ones, oldest first
	Classes  map[string]string `json:"classes,omitempty"`
	End      string            `json:"end,omitempty"` // the end snapshot on the source
	Done     []string          `json:"done"`          // the snapshots received so far
	Estimate int64             `json:"estimate"`
	Bytes    int64             `json:"bytes"`
	Made     bool              `json:"made"` // the dataset here was made by this task
	// Remap: the walk of this file system at finish (moveremap.go), nil = none (yet)
	Remap *mvItemRemap `json:"remap,omitempty"`
}

func (it MoveItem) steps() []string { return append(slices.Clone(it.Snaps), it.End) }

// MoveTask is one move from another keelNAS.
type MoveTask struct {
	ID       string     `json:"id"`
	Mode     string     `json:"mode,omitempty"`  // "" = mode 1 (whole datasets), pick = mode 2 (movepickdst.go)
	Pick     *MovePick  `json:"pick,omitempty"`  // mode 2
	State    string     `json:"state"`           // (pick: selecting,) running, failed, received (waiting for finish), done, cancelled
	Phase    string     `json:"phase,omitempty"` // snapshot, estimate, transfer, settings; remapping (finish with Remap)
	Error    string     `json:"error,omitempty"`
	Created  string     `json:"created"`
	Updated  string     `json:"updated"`
	Finished string     `json:"finished,omitempty"`
	Source   MoveSource `json:"source"`
	Pool     string     `json:"pool"`
	Items    []MoveItem `json:"items"`
	Users    []User     `json:"users"`  // local users made (the source's uid, or the remapped one)
	Groups   []mvGroup  `json:"groups"` // local groups made (likewise)
	// Remap: the source's numbers that are other ones here, applied at finish before the
	// shares go live (moveremap.go); nil = the numbers stay
	Remap     *MoveRemap `json:"remap,omitempty"`
	Retention Retention  `json:"retention"`
	Shares    []Share    `json:"shares"` // turned on at finish
	LUNs      []LUN      `json:"luns"`   // iSCSI targets: off until finish
	Estimate  int64      `json:"estimate"`
	// Bytes: how much of Estimate is here, the sum of the items' bytes (the running item's
	// live). Mode 1: the stream bytes of every step; mode 2: file contents, a broken item
	// counted again from what is whole here. Reruns are in Pick.RerunBytes, not here.
	Bytes           int64     `json:"bytes"`
	PasswordsNeeded []string  `json:"passwords_needed"` // "password must be set again"
	Notes           []moveMsg `json:"notes"`
	ErrorMsg        *moveMsg  `json:"error_msg,omitempty"` // Error with a code, when it has one
	Running         bool      `json:"running"`
	// SourceSnaps: what this task's keelmove- snapshots hold on the source (GET /v1/moves/{id}
	// asks, at most every mvSnapsTTL; not kept in the tasks file)
	SourceSnaps *mvSnapsSeen `json:"source_snaps,omitempty"`
}

// mvSnapsSeen: the answer of the source's GET /backup/v1/movesnaps, when it was read and why
// it could not be (the last good numbers stay).
type mvSnapsSeen struct {
	Used  int64  `json:"used"`
	Count int    `json:"count"`
	Time  string `json:"time,omitempty"` // of the last good answer
	Error string `json:"error,omitempty"`
}

// mvProg is a running task's live progress: the item being received (index + 1, 0 = none)
// and its bytes so far; in a rerun (mode 2) the rerun's bytes.
type mvProg struct {
	item      atomic.Int64
	itemBytes atomic.Int64
	rerun     atomic.Int64 // -1 = no rerun running
	// the file system being remapped (index + 1, 0 = none) and its entries so far
	remapItem, remapFiles atomic.Int64
}

func (p *mvProg) remapAt(i int, n int64) {
	if p != nil {
		p.remapFiles.Store(n)
		p.remapItem.Store(int64(i) + 1)
	}
}

func newProg() *mvProg {
	p := &mvProg{}
	p.rerun.Store(-1)
	return p
}

// at: item i (0-based) has n bytes now.
func (p *mvProg) at(i int, n int64) {
	if p == nil {
		return
	}
	p.itemBytes.Store(n)
	p.item.Store(int64(i) + 1)
}

func (p *mvProg) idle() {
	if p != nil {
		p.item.Store(0)
		p.rerun.Store(-1)
		p.remapItem.Store(0)
	}
}

// overlay puts the live numbers into a copy of the task.
func (p *mvProg) overlay(c *MoveTask) {
	if i := int(p.item.Load()) - 1; i >= 0 {
		n := p.itemBytes.Load()
		switch {
		case c.Mode == modePick && i < len(c.Pick.Items) && !c.Pick.Items[i].Done:
			c.Pick.Items[i].Bytes = min(n, c.Pick.Items[i].Size)
		case c.Mode != modePick && i < len(c.Items):
			c.Items[i].Bytes = n
		}
	}
	if r := p.rerun.Load(); r >= 0 && c.Pick != nil {
		c.Pick.RerunBytes = r
	}
	if i := int(p.remapItem.Load()) - 1; i >= 0 && i < len(c.Items) {
		if r := c.Items[i].Remap; r != nil && r.State == "walking" {
			r.Files = p.remapFiles.Load()
		}
	}
	c.sumBytes()
}

// sumBytes: the task's bytes are its items'.
func (t *MoveTask) sumBytes() {
	var n int64
	if t.Mode == modePick {
		if t.Pick != nil {
			for _, it := range t.Pick.Items {
				n += it.Bytes
			}
		}
	} else {
		for _, it := range t.Items {
			n += it.Bytes
		}
	}
	t.Bytes = n
}

func (t *MoveTask) clone() *MoveTask {
	b, _ := json.Marshal(t)
	var c MoveTask
	json.Unmarshal(b, &c)
	return &c
}

type mvRuntime struct {
	mu     sync.Mutex
	loaded bool
	tasks  []*MoveTask
	cancel map[string]context.CancelFunc
	done   map[string]chan struct{}
	prog   map[string]*mvProg
	snaps  map[string]mvSnapsCache // task id -> the source's move snapshots, last read
}

type mvSnapsCache struct {
	seen mvSnapsSeen
	at   time.Time // last asked (good or not)
}

func (s *Server) mvPath() string { return filepath.Join(filepath.Dir(s.StatePath), moveTasksFile) }

// mvLoad reads the tasks file once (under mv.mu).
func (s *Server) mvLoad() {
	if s.mv.loaded {
		return
	}
	s.mv.loaded, s.mv.cancel, s.mv.done, s.mv.prog, s.mv.snaps = true, map[string]context.CancelFunc{}, map[string]chan struct{}{}, map[string]*mvProg{}, map[string]mvSnapsCache{}
	if b, err := s.Sys.ReadFile(s.mvPath()); err == nil {
		json.Unmarshal(b, &s.mv.tasks)
	}
}

func (s *Server) mvSaveLocked() {
	b, _ := json.MarshalIndent(s.mv.tasks, "", "  ")
	if err := s.Sys.WriteFile(s.mvPath(), b, 0o600); err != nil {
		s.Log.Printf("move: %s: %v", s.mvPath(), err)
	}
}

// mvPut stores (a copy of) a task.
func (s *Server) mvPut(t *MoveTask) {
	t.Updated = s.now().Format(time.RFC3339)
	t.sumBytes()
	c := t.clone()
	c.Running, c.SourceSnaps = false, nil
	s.mv.mu.Lock()
	defer s.mv.mu.Unlock()
	s.mvLoad()
	for i, x := range s.mv.tasks {
		if x.ID == c.ID {
			s.mv.tasks[i] = c
			s.mvSaveLocked()
			return
		}
	}
	s.mv.tasks = append(s.mv.tasks, c)
	s.mvSaveLocked()
}

// mvGet is a copy of a task with its progress, nil = none.
func (s *Server) mvGet(id string) *MoveTask {
	s.mv.mu.Lock()
	defer s.mv.mu.Unlock()
	s.mvLoad()
	for _, x := range s.mv.tasks {
		if x.ID == id {
			c := x.clone()
			_, c.Running = s.mv.done[id]
			if p := s.mv.prog[id]; p != nil {
				p.overlay(c)
			}
			if sn, ok := s.mv.snaps[id]; ok {
				seen := sn.seen
				c.SourceSnaps = &seen
			}
			return c
		}
	}
	return nil
}

func (s *Server) mvList() []*MoveTask {
	s.mv.mu.Lock()
	s.mvLoad()
	var ids []string
	for _, x := range s.mv.tasks {
		ids = append(ids, x.ID)
	}
	s.mv.mu.Unlock()
	out := []*MoveTask{}
	for _, id := range ids {
		if t := s.mvGet(id); t != nil {
			out = append(out, t)
		}
	}
	return out
}

func moveView(t *MoveTask) *MoveTask {
	t.Source.Secret = ""
	return t
}

// moveJobs: the tasks as background jobs (GET /v1/jobs).
func (s *Server) moveJobs() []Job {
	var out []Job
	for _, t := range s.mvList() {
		errs := []string{}
		j := Job{ID: "move-" + t.ID, Kind: "move", Dataset: t.Source.Name, State: t.State, Phase: t.Phase,
			Bytes: t.Bytes, TotalB: t.Estimate, Error: t.Error, Errors: errs, Started: t.Created, Finished: t.Finished,
			Files: int64(len(t.Items))}
		if t.Phase == "remapping" { // files: the entries walked so far, total: about how many
			j.Files = 0
			for _, it := range t.Items {
				if it.Remap != nil {
					j.Files += it.Remap.Files
					j.Total += max(it.Remap.Total, it.Remap.Files)
				}
			}
		}
		out = append(out, j)
	}
	return append(out, s.sizesJobs()...)
}

// ---- talking to the source ----

func mvCall(ctx context.Context, src BackupSource, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	resp, err := bkRequest(ctx, src, method, path, rd)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(out); err != nil {
		return fmt.Errorf("%s %s: %v", method, path, err)
	}
	return nil
}

func mvGetInfo(ctx context.Context, src BackupSource) (*mvInfo, error) {
	var in mvInfo
	if err := mvCall(ctx, src, "GET", "/backup/v1/info", nil, &in); err != nil {
		return nil, err
	}
	if in.Kind != "keelnas" || in.Stream != "zfs" {
		return nil, fmt.Errorf("the token is not from a keelNAS (%s, %s)", in.Kind, in.Stream)
	}
	return &in, nil
}

// mvRecv runs zfs receive with the stream as its input (tests replace it).
var mvRecv = func(ctx context.Context, stream io.Reader, args ...string) error {
	cmd := exec.CommandContext(ctx, "zfs", append([]string{"receive"}, args...)...)
	cmd.Stdin = stream
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("zfs receive: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ---- the plan (pre-checks) ----

type moveItemReq struct {
	Dataset   string   `json:"dataset"`
	Snapshots string   `json:"snapshots"` // all (default), none, pick
	Pick      []string `json:"pick"`
	Rename    string   `json:"rename"` // a new last name (the share's or LUN's too)
}

type moveReq struct {
	Token string        `json:"token"`
	Pool  string        `json:"pool"`
	Items []moveItemReq `json:"items"` // none = every dataset with a share or a LUN
	// Snapshots: the choice for the default items (all, none)
	Snapshots string `json:"snapshots"`
	// Remap: uid/gid clashes are no problem: the owners are changed to the numbers here at
	// finish (moveremap.go)
	Remap bool `json:"remap"`
}

type moveProblem struct {
	Kind string   `json:"kind"` // dataset, share, iscsi, uid, gid, space, snapshot, item
	Item string   `json:"item"`
	Code string   `json:"code"` // moveMsgs
	Args []string `json:"args"`
	Text string   `json:"text"`
}

type movePlan struct {
	OK              bool          `json:"ok"`
	Source          MoveSource    `json:"source"`
	Pool            string        `json:"pool"`
	Free            int64         `json:"free"`
	Estimate        int64         `json:"estimate"`
	Need            int64         `json:"need"`
	Missing         int64         `json:"missing"`
	Items           []MoveItem    `json:"items"`
	Users           []User        `json:"users"`
	Groups          []mvGroup     `json:"groups"`
	Shares          []Share       `json:"shares"`
	LUNs            []LUN         `json:"luns"`
	Retention       Retention     `json:"retention"`
	PasswordsNeeded []string      `json:"passwords_needed"`
	Notes           []moveMsg     `json:"notes"`
	Problems        []moveProblem `json:"problems"`
	NotTaken        []string      `json:"not_taken"` // the source's other datasets
	// Remap: the map (only with the request's remap); RemapDatasets: the file systems it
	// walks; RemapPossible: remap would take away every uid/gid problem (or has work to do)
	Remap         *MoveRemap `json:"remap,omitempty"`
	RemapDatasets int        `json:"remap_datasets"`
	RemapPossible bool       `json:"remap_possible"`
}

func humanBytes(n int64) string {
	const k = 1024.0
	f := float64(n)
	for _, u := range []string{"B", "KiB", "MiB", "GiB", "TiB"} {
		if f < k || u == "TiB" {
			if u == "B" {
				return fmt.Sprintf("%d B", n)
			}
			return fmt.Sprintf("%.1f %s", f, u)
		}
		f /= k
	}
	return ""
}

// needFor: what must be free for this much to be sent (docs/09 §4.1 step 4: a tenth more).
func needFor(est int64) int64 { return est + est/10 }

func (s *Server) poolFree(pool string) int64 {
	out, err := s.Sys.Run("", "zfs", "get", "-H", "-p", "-o", "value", "available", pool)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	return n
}

func parentOf(ds string) string {
	if i := strings.LastIndexByte(ds, '/'); i > 0 {
		return ds[:i]
	}
	return ""
}

// movePlanFor checks a move without changing anything (the estimate is the dry one: before
// the end snapshot exists, "now" is counted as what was written after the last snapshot).
func (s *Server) movePlanFor(ctx context.Context, req moveReq) (*movePlan, error) {
	host, port, sec, pin, err := ParsePullToken(req.Token)
	if err != nil {
		return nil, bad("%v", err)
	}
	src := MoveSource{Host: host, Port: port, Secret: sec, Pin: pin}
	in, err := mvGetInfo(ctx, src.backup())
	if err != nil {
		return nil, &apiError{http.StatusBadGateway, "the source does not answer as it should: " + err.Error()}
	}
	src.Name, src.Version = in.Name, in.Version
	st := s.State()
	if req.Pool == "" && len(st.Pools) > 0 {
		req.Pool = st.Pools[0].Name
	}
	if st.Pool(req.Pool) == nil {
		return nil, bad("pool: no storage %q here", req.Pool)
	}
	p := &movePlan{Source: src, Pool: req.Pool, Items: []MoveItem{}, Users: []User{}, Groups: []mvGroup{}, Shares: []Share{}, LUNs: []LUN{},
		Retention: in.Retention, PasswordsNeeded: []string{}, Notes: []moveMsg{}, Problems: []moveProblem{}, NotTaken: []string{}}
	prob := func(kind, item, code string, a ...any) {
		p.Problems = append(p.Problems, mkProblem(kind, item, mvMsg(code, a...)))
	}
	byName := map[string]mvDS{}
	for _, d := range in.Datasets {
		byName[d.Name] = d
	}
	items := req.Items
	if items == nil {
		for _, d := range in.Datasets {
			if d.Share != "" || d.LUN != "" {
				items = append(items, moveItemReq{Dataset: d.Name, Snapshots: req.Snapshots})
			}
		}
	}
	taken := map[string]bool{}
	tds := s.datasets()
	seenT, seenS, seenL := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, ir := range items {
		d, ok := byName[ir.Dataset]
		if !ok {
			prob("item", ir.Dataset, "item.unknown", ir.Dataset)
			continue
		}
		if taken[d.Name] {
			prob("item", d.Name, "item.twice", d.Name)
			continue
		}
		taken[d.Name] = true
		rel := strings.TrimPrefix(d.Name, PoolOf(d.Name)+"/")
		target := req.Pool + "/" + rel
		if ir.Rename != "" {
			if !ValidName(ir.Rename) {
				prob("item", d.Name, "item.rename", strconv.Quote(ir.Rename))
				continue
			}
			target = parentOf(target) + "/" + ir.Rename
		}
		it := MoveItem{Source: d.Name, Target: target, Type: d.Type, Ours: d.Ours, Snaps: []string{}, Done: []string{}, Classes: map[string]string{}}
		if d.Share != "" {
			it.Share = d.Share
			if ir.Rename != "" {
				it.Share = ir.Rename
			}
		}
		if d.LUN != "" {
			it.LUN = d.LUN
			if ir.Rename != "" {
				it.LUN = ir.Rename
			}
		}
		have := map[string]bool{}
		for _, x := range d.Snapshots {
			have[x.Name] = true
			it.Classes[x.Name] = x.Class
		}
		switch ir.Snapshots {
		case "", "all":
			for _, x := range d.Snapshots {
				it.Snaps = append(it.Snaps, x.Name)
			}
		case "none":
		case "pick":
			for _, n := range ir.Pick {
				if !have[n] {
					prob("snapshot", d.Name, "snapshot.unknown", d.Name, n)
				}
			}
			for _, x := range d.Snapshots { // the source's order, oldest first
				if slices.Contains(ir.Pick, x.Name) {
					it.Snaps = append(it.Snaps, x.Name)
				}
			}
		default:
			prob("item", d.Name, "item.snapshots")
		}
		// name clashes: never overwrite what is here
		if _, ok := tds[target]; ok || seenT[target] {
			prob("dataset", d.Name, "dataset.exists", target)
		}
		seenT[target] = true
		if it.Share != "" {
			if st.Share(it.Share) != nil || seenS[strings.ToLower(it.Share)] {
				prob("share", d.Name, "share.exists", it.Share)
			}
			seenS[strings.ToLower(it.Share)] = true
			for _, sh := range in.Shares {
				if sh.Name == d.Share {
					sh.Name, sh.Dataset, sh.Pool, sh.Owner = it.Share, target, "", ""
					p.Shares = append(p.Shares, sh)
				}
			}
		}
		if it.LUN != "" {
			if st.LUN(it.LUN) != nil || seenL[it.LUN] {
				prob("iscsi", d.Name, "iscsi.exists", it.LUN, IQN(s.hostname(), it.LUN))
			}
			seenL[it.LUN] = true
			if d.Type == "volume" && target != LUNDataset(LUN{Name: it.LUN, Pool: req.Pool}) {
				prob("iscsi", d.Name, "iscsi.volume", target, LUNDataset(LUN{Name: it.LUN, Pool: req.Pool}))
			}
			for _, l := range in.LUNs {
				if l.Name == d.LUN {
					p.LUNs = append(p.LUNs, LUN{Name: it.LUN, Pool: req.Pool, SizeGiB: l.SizeGiB})
				}
			}
		}
		p.Items = append(p.Items, it)
	}
	for _, d := range in.Datasets {
		if !taken[d.Name] {
			p.NotTaken = append(p.NotTaken, d.Name)
		}
	}
	if len(p.Items) == 0 && len(p.Problems) == 0 {
		prob("item", "", "item.nothing")
	}
	s.movePeople(in, p, req.Remap, prob)
	if p.RemapDatasets = remapCount(p.Items, p.Remap); p.RemapDatasets > 0 {
		p.Notes = append(p.Notes, mvMsg("note.remap", p.RemapDatasets))
	}
	// space (docs/09 §4.1 step 4)
	for i := range p.Items {
		it := &p.Items[i]
		var e struct {
			Bytes int64 `json:"bytes"`
		}
		if err := mvCall(ctx, src.backup(), "POST", "/backup/v1/estimate", map[string]any{"ds": it.Source, "snaps": it.Snaps, "current": true}, &e); err != nil {
			return nil, &apiError{http.StatusBadGateway, "estimate " + it.Source + ": " + err.Error()}
		}
		it.Estimate = e.Bytes
		p.Estimate += e.Bytes
	}
	p.Free, p.Need = s.poolFree(req.Pool), needFor(p.Estimate)
	if p.Need > p.Free {
		p.Missing = p.Need - p.Free
		prob("space", req.Pool, "space.all", req.Pool, humanBytes(p.Estimate), humanBytes(p.Need), humanBytes(p.Free), humanBytes(p.Missing))
	}
	p.OK = len(p.Problems) == 0
	return p, nil
}

// ---- the task ----

// mvStart runs a task in the background (once at a time per task).
func (s *Server) mvStart(id string) error {
	s.mv.mu.Lock()
	s.mvLoad()
	var t *MoveTask
	for _, x := range s.mv.tasks {
		if x.ID == id {
			t = x
		}
	}
	switch {
	case t == nil:
		s.mv.mu.Unlock()
		return notFound("no move %s", id)
	case s.mv.done[id] != nil:
		s.mv.mu.Unlock()
		return conflict("move %s is running", id)
	case t.State != "running" && t.State != "failed":
		s.mv.mu.Unlock()
		return conflict("move %s is %s", id, t.State)
	}
	t.State, t.Error, t.ErrorMsg = "running", "", nil
	s.mvSaveLocked()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	prog := newProg()
	s.mv.cancel[id], s.mv.done[id], s.mv.prog[id] = cancel, done, prog
	tc := t.clone()
	s.mv.mu.Unlock()
	go func() {
		defer close(done)
		s.mvRun(ctx, tc, prog)
		s.mv.mu.Lock()
		delete(s.mv.cancel, id)
		delete(s.mv.done, id)
		delete(s.mv.prog, id)
		s.mv.mu.Unlock()
		cancel()
	}()
	if s.syncJobs {
		<-done
	}
	return nil
}

// MoveResume starts again the tasks that were running when keelnasd stopped.
func (s *Server) MoveResume() {
	for _, t := range s.mvList() {
		if t.State == "running" && !t.Running {
			s.Log.Printf("move %s: going on after a restart", t.ID)
			if err := s.mvStart(t.ID); err != nil {
				s.Log.Printf("move %s: %v", t.ID, err)
			}
		}
	}
}

// mvFailed marks a task failed (with the error's code when it has one).
func (s *Server) mvFailed(t *MoveTask, err error) {
	t.State, t.Error, t.ErrorMsg = "failed", err.Error(), nil
	var me *mvErr
	if errors.As(err, &me) {
		m := me.moveMsg
		t.ErrorMsg = &m
	}
	s.mvPut(t)
	s.Log.Printf("move %s: %v", t.ID, err)
}

func (s *Server) mvRun(ctx context.Context, t *MoveTask, prog *mvProg) {
	defer prog.idle()
	if t.Mode == modePick {
		s.pickRun(ctx, t, prog)
		return
	}
	if t.Phase == "remapping" { // finish with a map, begun or cut off
		s.mvRemapRun(ctx, t, prog)
		return
	}
	src := t.Source.backup()
	fail := func(err error) { s.mvFailed(t, err) }
	// 1. the end snapshot on the source ("现在的内容": always sent)
	t.Phase = "snapshot"
	for i := range t.Items {
		it := &t.Items[i]
		if it.End != "" {
			continue
		}
		var out struct {
			Snap string `json:"snap"`
		}
		if err := mvCall(ctx, src, "POST", "/backup/v1/snapshot", map[string]string{"ds": it.Source, "task": t.ID}, &out); err != nil {
			fail(fmt.Errorf("end snapshot of %s: %v", it.Source, err))
			return
		}
		it.End = out.Snap
		s.mvPut(t)
	}
	// 2. the exact estimate, against the space here
	if t.Estimate == 0 {
		t.Phase = "estimate"
		var total int64
		for i := range t.Items {
			it := &t.Items[i]
			var e struct {
				Bytes int64 `json:"bytes"`
			}
			if err := mvCall(ctx, src, "POST", "/backup/v1/estimate", map[string]any{"ds": it.Source, "snaps": it.steps()}, &e); err != nil {
				fail(fmt.Errorf("estimate %s: %v", it.Source, err))
				return
			}
			it.Estimate = e.Bytes
			total += e.Bytes
		}
		free := s.poolFree(t.Pool)
		if need := needFor(total); need > free {
			s.mvReleaseEnds(ctx, t)
			fail(mvErrf("space.all", t.Pool, humanBytes(total), humanBytes(need), humanBytes(free), humanBytes(need-free)))
			return
		}
		t.Estimate = total
		s.mvPut(t)
	}
	// 3. the streams
	t.Phase = "transfer"
	for i := range t.Items {
		if err := s.mvItem(ctx, t, i, prog); err != nil {
			fail(err)
			return
		}
	}
	// 4. users, groups, retention (shares and iSCSI targets wait for finish)
	t.Phase = "settings"
	if err := s.mvSettings(t); err != nil {
		fail(err)
		return
	}
	t.State, t.Phase = "received", ""
	s.mvPut(t)
	s.Log.Printf("move %s: received %d datasets, %d bytes; waiting for finish", t.ID, len(t.Items), t.Bytes)
}

// mvReleaseEnds lets the source drop the task's end snapshots (errors go into the notes).
func (s *Server) mvReleaseEnds(ctx context.Context, t *MoveTask) {
	for i := range t.Items {
		it := &t.Items[i]
		if it.End == "" {
			continue
		}
		q := url.Values{"ds": {it.Source}, "snap": {it.End}}
		if err := mvCall(ctx, t.Source.backup(), "DELETE", "/backup/v1/snapshot?"+q.Encode(), nil, nil); err != nil {
			t.Notes = append(t.Notes, mvMsg("note.srckept", it.Source, it.End, err))
		}
		it.End = ""
	}
}

func (s *Server) resumeToken(ds string) string {
	out, err := s.Sys.Run("", "zfs", "get", "-H", "-o", "value", "receive_resume_token", ds)
	v := strings.TrimSpace(out)
	if err != nil || v == "-" {
		return ""
	}
	return v
}

func (s *Server) snapsOf(ds string) map[string]bool {
	m := map[string]bool{}
	out, err := s.Sys.Run("", "zfs", "list", "-H", "-o", "name", "-t", "snapshot", "-d", "1", ds)
	if err != nil {
		return m
	}
	for _, line := range strings.Split(out, "\n") {
		if _, n, ok := strings.Cut(strings.TrimSpace(line), "@"); ok {
			m[n] = true
		}
	}
	return m
}

// progressReader counts what was read; fn (may be nil) gets the count so far.
type progressReader struct {
	r  io.Reader
	n  int64
	fn func(n int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	if p.fn != nil && n > 0 {
		p.fn(p.n)
	}
	return n, err
}

// mvItem receives one dataset: every step not here yet, a broken one resumed. Its bytes are
// the streams' (a broken step's last part before the resume point counts twice: zfs keeps
// what arrived, the resumed stream starts where receive stopped).
func (s *Server) mvItem(ctx context.Context, t *MoveTask, idx int, prog *mvProg) error {
	it := &t.Items[idx]
	src := t.Source.backup()
	if !it.Made && len(it.Done) == 0 {
		parent := parentOf(it.Target)
		ds := s.datasets()
		// made by someone between the plan and now: not ours, so never Made (cancel destroys
		// what is Made)
		if _, ok := ds[it.Target]; ok {
			return mvErrf("task.exists", it.Target)
		}
		if _, ok := ds[parent]; !ok {
			var err error
			if parent == t.Pool+"/shares" || parent == t.Pool+"/luns" {
				err = s.ensureParent(parent, ds)
			} else {
				_, err = s.run("", "zfs", "create", "-p", "-o", "canmount=off", parent)
			}
			if err != nil {
				return fmt.Errorf("make %s: %v", parent, err)
			}
		}
		it.Made = true
		s.mvPut(t)
	}
	steps := it.steps()
	for i, to := range steps {
		if slices.Contains(it.Done, to) {
			continue
		}
		if s.snapsOf(it.Target)[to] { // received before a restart, not written down yet
			it.Done = append(it.Done, to)
			s.mvPut(t)
			continue
		}
		var last error
		for try := 0; try <= mvRetries; try++ {
			if try > 0 {
				s.Log.Printf("move %s: %s@%s: %v; trying again", t.ID, it.Source, to, last)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(mvRetryWait):
				}
			}
			q := url.Values{"ds": {it.Source}}
			if tok := s.resumeToken(it.Target); tok != "" {
				q.Set("resume", tok)
			} else {
				q.Set("to", to)
				if i > 0 {
					q.Set("from", steps[i-1])
				}
			}
			resp, err := bkRequest(ctx, src, "GET", "/backup/v1/send?"+q.Encode(), nil)
			if err == nil {
				base := it.Bytes
				pr := &progressReader{r: resp.Body, fn: func(n int64) { prog.at(idx, base+n) }}
				err = mvRecv(ctx, pr, "-u", "-s", "-o", "readonly=on", it.Target)
				resp.Body.Close()
				it.Bytes += pr.n
			}
			last = err
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if last != nil {
			return fmt.Errorf("%s@%s → %s: %v", it.Source, to, it.Target, last)
		}
		it.Done = append(it.Done, to)
		s.mvPut(t)
		if c := it.Classes[to]; slices.Contains(scheduledClasses, c) {
			// the class is a property of the source's snapshot, not in a plain stream
			if _, err := s.run("", "zfs", "set", ClassProp+"="+c, it.Target+"@"+to); err != nil {
				s.Log.Printf("move %s: class of %s@%s: %v", t.ID, it.Target, to, err)
			}
		}
	}
	return nil
}

// mvSettings: the local users and groups with the source's ids; the source's retention where
// it keeps more than this keelNAS (so the first prune keeps what was brought).
func (s *Server) mvSettings(t *MoveTask) error {
	pg, _ := s.pwGroups()
	for _, g := range t.Groups {
		if _, ok := pg[g.Name]; ok {
			continue
		}
		if _, err := s.run("", "pw", "groupadd", "-n", g.Name, "-g", strconv.Itoa(g.GID)); err != nil {
			return fmt.Errorf("group %s: %v", g.Name, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ns := s.st.Clone()
	for _, u := range t.Users {
		if ns.User(u.Name) == nil {
			ns.Users = append(ns.Users, u)
		}
	}
	ns.Snapshots = Retention{max(ns.Snapshots.Hourly, t.Retention.Hourly), max(ns.Snapshots.Daily, t.Retention.Daily), max(ns.Snapshots.Weekly, t.Retention.Weekly)}
	if errs, err := s.commit(ns); err != nil {
		return err
	} else if len(errs) > 0 {
		s.Log.Printf("move %s: apply: %v", t.ID, errs)
	}
	return nil
}

// mvFinish ("结束"): the datasets read-write and mounted, the shares and iSCSI targets on, the
// end snapshots gone on both sides. With a map (Remap) it is a background phase "remapping"
// first (moveremap.go), which ends in the same steps; the answer is then the running task.
func (s *Server) mvFinish(ctx context.Context, id string) (*MoveTask, error) {
	t := s.mvGet(id)
	if t == nil {
		return nil, notFound("no move %s", id)
	}
	if t.Mode == modePick {
		return s.pickFinish(ctx, t)
	}
	if t.Running || t.State != "received" {
		return nil, conflict("move %s is %s: finish needs everything received", id, t.State)
	}
	if remapCount(t.Items, t.Remap) > 0 {
		t.State, t.Phase = "running", "remapping"
		s.mvPut(t)
		if err := s.mvStart(id); err != nil {
			return nil, err
		}
		return s.mvGet(id), nil
	}
	if err := s.mvFinishPrep(t); err != nil {
		return nil, err
	}
	return s.mvFinishTail(ctx, t)
}

// mvFinishPrep: the datasets read-write and mounted (again: idempotent); nothing is shared yet.
func (s *Server) mvFinishPrep(t *MoveTask) error {
	for _, it := range t.Items {
		if _, err := s.run("", "zfs", "inherit", "readonly", it.Target); err != nil {
			return err
		}
		if it.Type == "filesystem" {
			if parentOf(it.Target) == t.Pool+"/shares" {
				if _, err := s.run("", "zfs", "set", "mountpoint="+SharePath(it.Target[strings.LastIndexByte(it.Target, '/')+1:]), it.Target); err != nil {
					return err
				}
			}
			if out, err := s.run("", "zfs", "mount", it.Target); err != nil && !strings.Contains(out, "already mounted") {
				return err
			}
		}
	}
	return nil
}

// mvFinishTail: the end snapshots go, the shares and iSCSI targets go live, the task is done.
// The shares' lists are names: apply writes the share roots' ACLs with the numbers here, which
// after a remap are the ones the walk wrote into the files below.
func (s *Server) mvFinishTail(ctx context.Context, t *MoveTask) (*MoveTask, error) {
	for _, it := range t.Items {
		if it.End != "" && s.snapsOf(it.Target)[it.End] {
			if _, err := s.run("", "zfs", "destroy", it.Target+"@"+it.End); err != nil {
				t.Notes = append(t.Notes, mvMsg("note.snapstays", it.Target, it.End, err))
			}
		}
	}
	s.mu.Lock()
	ns := s.st.Clone()
	for _, it := range t.Items {
		if (it.Ours || parentOf(it.Target) == t.Pool+"/shares" || it.LUN != "") && !ns.Ours(it.Target) {
			ns.Datasets = append(ns.Datasets, it.Target)
		}
	}
	for _, sh := range t.Shares {
		if ns.Share(sh.Name) == nil {
			ns.Shares = append(ns.Shares, sh)
		}
	}
	for _, l := range t.LUNs {
		if ns.LUN(l.Name) == nil {
			ns.LUNs = append(ns.LUNs, l)
		}
	}
	errs, err := s.commit(ns)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if len(errs) > 0 {
		t.Notes = append(t.Notes, mvMsg("note.apply", strings.Join(errs, "; ")))
	}
	s.mvReleaseEnds(ctx, t)
	t.State, t.Phase, t.Finished = "done", "", s.now().Format(time.RFC3339)
	s.mvPut(t)
	s.Log.Printf("move %s: finished", t.ID)
	return t, nil
}

// mvCancel stops a task, lets the source drop its snapshots and destroys what it received.
func (s *Server) mvCancel(ctx context.Context, id string) (*MoveTask, error) {
	s.mv.mu.Lock()
	s.mvLoad()
	cancel, done := s.mv.cancel[id], s.mv.done[id]
	s.mv.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	t := s.mvGet(id)
	if t == nil {
		return nil, notFound("no move %s", id)
	}
	if t.State == "done" || t.State == "cancelled" {
		return nil, conflict("move %s is %s", id, t.State)
	}
	if t.Mode == modePick { // the files here stay (they may be in a share that was here before)
		s.pickRelease(ctx, t)
		t.State, t.Phase, t.Finished = "cancelled", "", s.now().Format(time.RFC3339)
		s.mvPut(t)
		return t, nil
	}
	s.mvReleaseEnds(ctx, t)
	for _, it := range t.Items {
		if !it.Made {
			continue
		}
		s.Sys.Run("", "zfs", "receive", "-A", it.Target)
		if _, err := s.Sys.Run("", "zfs", "list", "-H", "-o", "name", it.Target); err == nil {
			if _, err := s.run("", "zfs", "destroy", "-r", it.Target); err != nil {
				t.Notes = append(t.Notes, mvMsg("note.dsstays", it.Target, err))
			}
		}
	}
	t.State, t.Phase, t.Finished = "cancelled", "", s.now().Format(time.RFC3339)
	s.mvPut(t)
	return t, nil
}

// ---- API ----

// POST /v1/move/pair {"token"}: what the source has (nothing is kept).
func (s *Server) postMovePair(r *http.Request) (any, error) {
	var req struct {
		Token string `json:"token"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	host, port, sec, pin, err := ParsePullToken(req.Token)
	if err != nil {
		return nil, bad("%v", err)
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	in, err := mvGetInfo(ctx, BackupSource{Host: host, Port: port, Secret: sec, Pin: pin})
	if err != nil {
		return nil, &apiError{http.StatusBadGateway, "the source does not answer as it should: " + err.Error()}
	}
	def := []string{}
	for _, d := range in.Datasets {
		if d.Share != "" || d.LUN != "" {
			def = append(def, d.Name)
		}
	}
	return map[string]any{"source": MoveSource{Host: host, Port: port, Name: in.Name, Version: in.Version, Pin: pin}, "info": in, "default": def}, nil
}

// POST /v1/move/plan {"token", "pool", "items", "snapshots"}: the pre-checks, nothing changed.
func (s *Server) postMovePlan(r *http.Request) (any, error) {
	var req moveReq
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	p, err := s.movePlanFor(ctx, req)
	if err != nil {
		return nil, err
	}
	p.Source.Secret = ""
	return p, nil
}

// POST /v1/moves {as plan}: checks, then starts the task (409 with the list when it may not).
func (s *Server) postMove(r *http.Request) (any, error) {
	var req moveReq
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	for _, t := range s.mvList() {
		if t.State == "running" || t.Running {
			return nil, conflict("move %s is running: one at a time", t.ID)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	p, err := s.movePlanFor(ctx, req)
	if err != nil {
		return nil, err
	}
	if !p.OK {
		return nil, conflict("the move cannot start: %s", problemTexts(p.Problems))
	}
	b := make([]byte, 4)
	rand.Read(b)
	now := s.now().Format(time.RFC3339)
	t := &MoveTask{ID: hex.EncodeToString(b), State: "running", Created: now, Source: p.Source, Pool: p.Pool, Items: p.Items,
		Users: p.Users, Groups: p.Groups, Retention: p.Retention, Shares: p.Shares, LUNs: p.LUNs,
		PasswordsNeeded: p.PasswordsNeeded, Notes: p.Notes}
	if !p.Remap.empty() {
		t.Remap = p.Remap
	}
	for i := range t.Items {
		t.Items[i].Estimate = 0
	}
	s.mvPut(t)
	s.Log.Printf("move %s: from %s (%s:%d), %d datasets into %s", t.ID, p.Source.Name, p.Source.Host, p.Source.Port, len(t.Items), t.Pool)
	if err := s.mvStart(t.ID); err != nil {
		return nil, err
	}
	return moveView(s.mvGet(t.ID)), nil
}

func (s *Server) getMoves(r *http.Request) (any, error) {
	l := s.mvList()
	for _, t := range l {
		moveView(t)
	}
	return map[string]any{"moves": l}, nil
}

func (s *Server) getMove(r *http.Request) (any, error) {
	t := s.mvGet(r.PathValue("id"))
	if t == nil {
		return nil, notFound("no move %s", r.PathValue("id"))
	}
	if seen := s.mvSnapsRefresh(r.Context(), t); seen != nil {
		t.SourceSnaps = seen
	}
	return moveView(t), nil
}

// mvSnapsTTL: how long the source's answer about its move snapshots is used before asking again.
var mvSnapsTTL = 30 * time.Second

// mvSnapsRefresh asks the source what this task's keelmove- snapshots hold (§6.3: shown while
// the user decides), at most every mvSnapsTTL; a source that does not answer (in 5 seconds)
// leaves the last numbers with the error. nil = nothing to ask (no snapshots any more).
func (s *Server) mvSnapsRefresh(ctx context.Context, t *MoveTask) *mvSnapsSeen {
	switch t.State {
	case "done", "cancelled":
		return nil
	}
	s.mv.mu.Lock()
	c, ok := s.mv.snaps[t.ID]
	s.mv.mu.Unlock()
	if ok && s.now().Sub(c.at) < mvSnapsTTL {
		return &c.seen
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out struct {
		Used      int64 `json:"used"`
		Snapshots []struct {
			Task string `json:"task"`
		} `json:"snapshots"`
	}
	seen := c.seen
	if err := mvCall(ctx, t.Source.backup(), "GET", "/backup/v1/movesnaps?task="+url.QueryEscape(t.ID), nil, &out); err != nil {
		seen.Error = err.Error()
	} else {
		seen = mvSnapsSeen{Used: out.Used, Count: len(out.Snapshots), Time: s.now().Format(time.RFC3339)}
	}
	s.mv.mu.Lock()
	s.mv.snaps[t.ID] = mvSnapsCache{seen: seen, at: s.now()}
	s.mv.mu.Unlock()
	return &seen
}

// POST /v1/moves/{id}/start: go on after a failure; for a mode-2 task that is "selecting", the
// start with the selection ({"paths", "share", "pool", "owner"}).
func (s *Server) postMoveStart(r *http.Request) (any, error) {
	if t := s.mvGet(r.PathValue("id")); t != nil && t.Mode == modePick && t.State == "selecting" {
		if err := s.pickStart(r, t); err != nil {
			return nil, err
		}
	}
	if err := s.mvStart(r.PathValue("id")); err != nil {
		return nil, err
	}
	return moveView(s.mvGet(r.PathValue("id"))), nil
}

func (s *Server) postMoveFinish(r *http.Request) (any, error) {
	t, err := s.mvFinish(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return moveView(t), nil
}

func (s *Server) postMoveCancel(r *http.Request) (any, error) {
	t, err := s.mvCancel(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return moveView(t), nil
}

// DELETE /v1/moves/{id}: forget a finished or cancelled task.
func (s *Server) deleteMove(r *http.Request) (any, error) {
	id := r.PathValue("id")
	t := s.mvGet(id)
	if t == nil {
		return nil, notFound("no move %s", id)
	}
	if t.State != "done" && t.State != "cancelled" {
		return nil, conflict("move %s is %s: cancel it first", id, t.State)
	}
	s.mv.mu.Lock()
	s.mv.tasks = slices.DeleteFunc(s.mv.tasks, func(x *MoveTask) bool { return x.ID == id })
	delete(s.mv.snaps, id)
	s.mvSaveLocked()
	s.mv.mu.Unlock()
	return map[string]bool{"ok": true}, nil
}
