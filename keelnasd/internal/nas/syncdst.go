package nas

// Keeping in sync from another keelNAS (docs/18, docs/09 §4.2), the target side: this keelNAS
// is the other one's backup. A job (state.json: it must survive a new system disk) names the
// source (its token line) and the datasets. Each run, per dataset: a new keelmove-<job>-
// snapshot on the source (the sync point, held there), `zfs send -I <common> <point>` received
// read-only, then the older points go on both sides. The common snapshot is found by guid every
// time, so a job can also start on a dataset that is here already (a finished move): "adopt"
// rolls it back to the newest snapshot both sides have. Nothing is shared while a job runs;
// "promote" (转为主) turns the datasets into this keelNAS's own shares with the settings the
// last run brought.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const syncStatFile = "sync-status.json" // next to state.json, system disk only

// syCutOff is a job's error from the start of a run to its end: what is left when keelnasd
// stops in the middle.
const syCutOff = "the last run was cut off before its end"

// SyncKeep: what stays of a kept-in-sync dataset's snapshots here (docs/18 §3.3): the newest
// Hourly hourly ones; daily and weekly ones for Days days, and the first of each of the last
// Months months. Manual ones stay. It is this keelNAS's rule: no run changes it.
type SyncKeep struct {
	Hourly int `json:"hourly"`
	Days   int `json:"days"`
	Months int `json:"months"`
}

var DefaultSyncKeep = SyncKeep{Hourly: 48, Days: 30, Months: 12}

// SyncItem is one dataset of a job.
type SyncItem struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Type   string `json:"type"`
	Share  string `json:"share,omitempty"` // its share on the source
	LUN    string `json:"lun,omitempty"`   // its LUN on the source
	Ours   bool   `json:"ours,omitempty"`
	Made   bool   `json:"made,omitempty"`  // the dataset here was made by this job
	Adopt  bool   `json:"adopt,omitempty"` // the next run may roll it back to the common snapshot
	Gone   bool   `json:"gone,omitempty"`  // the source no longer has it (it stays here)
}

// SyncSettings: the source's settings as of the last run (docs/18 §3.5), what promote uses.
type SyncSettings struct {
	Shares        []Share   `json:"shares"`
	LUNs          []mvLUN   `json:"luns"`
	Users         []mvUser  `json:"users"`
	Groups        []mvGroup `json:"groups"`
	Retention     Retention `json:"retention"`
	Names         []string  `json:"names,omitempty"`
	AuditKeepDays *int      `json:"audit_keep_days,omitempty"`
}

// SyncJob keeps datasets of another keelNAS in sync here.
type SyncJob struct {
	ID      string     `json:"id"`
	Source  MoveSource `json:"source"`
	Pool    string     `json:"pool"`
	Every   int        `json:"every"` // hours between runs; 0 = once a day at Hour
	Hour    int        `json:"hour"`  // UTC
	Paused  bool       `json:"paused,omitempty"`
	Follow  bool       `json:"follow"`         // new shares and LUNs of the source join by themselves
	Keep    *SyncKeep  `json:"keep,omitempty"` // nil = DefaultSyncKeep
	Skip    []string   `json:"skip,omitempty"` // datasets of the source left out on purpose
	Items   []SyncItem `json:"items"`
	Created string     `json:"created"`
	// Settings and when they were read
	Settings   *SyncSettings `json:"settings,omitempty"`
	SettingsAt string        `json:"settings_at,omitempty"`
}

func (j *SyncJob) keep() SyncKeep {
	if j.Keep == nil {
		return DefaultSyncKeep
	}
	return *j.Keep
}

func cloneSyncs(l []SyncJob) []SyncJob {
	if l == nil {
		return nil
	}
	b, _ := json.Marshal(l)
	var c []SyncJob
	json.Unmarshal(b, &c)
	return c
}

func (st *State) syncJob(id string) *SyncJob {
	for i := range st.Syncs {
		if st.Syncs[i].ID == id {
			return &st.Syncs[i]
		}
	}
	return nil
}

// syncOf: the job and item a dataset here belongs to.
func (st *State) syncOf(dataset string) (*SyncJob, *SyncItem) {
	for i := range st.Syncs {
		for k := range st.Syncs[i].Items {
			if st.Syncs[i].Items[k].Target == dataset {
				return &st.Syncs[i], &st.Syncs[i].Items[k]
			}
		}
	}
	return nil, nil
}

// syItemStatus is what the last run did with one dataset.
type syItemStatus struct {
	Snap    string `json:"snap,omitempty"` // the sync point here
	At      string `json:"at,omitempty"`   // when it was received
	Bytes   int64  `json:"bytes,omitempty"`
	Error   string `json:"error,omitempty"`
	Code    string `json:"code,omitempty"`    // no_common, diverged, exists
	Pending string `json:"pending,omitempty"` // the point a broken receive was heading for
}

// syStatus is what the last run of a job did (system disk, not in state.json).
type syStatus struct {
	LastAt    string                   `json:"last_at,omitempty"` // the last run with every dataset received
	TriedAt   string                   `json:"tried_at,omitempty"`
	Error     string                   `json:"error,omitempty"`
	Bytes     int64                    `json:"bytes,omitempty"`
	Untracked []string                 `json:"untracked,omitempty"` // shares/LUNs of the source not in the job
	Items     map[string]*syItemStatus `json:"items,omitempty"`     // by source dataset
}

type syBehindCache struct {
	at  time.Time
	l   []syncBehind
	err string
}

type syRuntime struct {
	mu      sync.Mutex
	loaded  bool
	status  map[string]*syStatus
	running map[string]context.CancelFunc
	done    map[string]chan struct{}
	moved   map[string]*atomic.Int64
	behind  map[string]syBehindCache
}

func (s *Server) syLoad() {
	if s.sy.loaded {
		return
	}
	s.sy.loaded, s.sy.status, s.sy.running, s.sy.done = true, map[string]*syStatus{}, map[string]context.CancelFunc{}, map[string]chan struct{}{}
	s.sy.moved, s.sy.behind = map[string]*atomic.Int64{}, map[string]syBehindCache{}
	if b, err := s.Sys.ReadFile(filepath.Join(filepath.Dir(s.StatePath), syncStatFile)); err == nil {
		json.Unmarshal(b, &s.sy.status)
	}
}

// sySet changes a job's status and writes the file.
func (s *Server) sySet(id string, f func(*syStatus)) {
	s.sy.mu.Lock()
	defer s.sy.mu.Unlock()
	s.syLoad()
	b := s.sy.status[id]
	if b == nil {
		b = &syStatus{}
		s.sy.status[id] = b
	}
	if b.Items == nil {
		b.Items = map[string]*syItemStatus{}
	}
	if f != nil {
		f(b)
	}
	out, _ := json.MarshalIndent(s.sy.status, "", "  ")
	s.Sys.WriteFile(filepath.Join(filepath.Dir(s.StatePath), syncStatFile), out, 0o600)
}

func (s *Server) syItemSet(id, source string, f func(*syItemStatus)) {
	s.sySet(id, func(b *syStatus) {
		it := b.Items[source]
		if it == nil {
			it = &syItemStatus{}
			b.Items[source] = it
		}
		f(it)
	})
}

// syGet is a copy of a job's status, whether it runs and the running run's bytes.
func (s *Server) syGet(id string) (syStatus, bool, int64) {
	s.sy.mu.Lock()
	defer s.sy.mu.Unlock()
	s.syLoad()
	var c syStatus
	if b := s.sy.status[id]; b != nil {
		raw, _ := json.Marshal(b)
		json.Unmarshal(raw, &c)
	}
	if c.Items == nil {
		c.Items = map[string]*syItemStatus{}
	}
	var n int64
	if m := s.sy.moved[id]; m != nil {
		n = m.Load()
	}
	return c, s.sy.done[id] != nil, n
}

// syJobUpdate changes a job in the state (f returns false = nothing to write).
func (s *Server) syJobUpdate(id string, f func(*State, *SyncJob) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ns := s.st.Clone()
	j := ns.syncJob(id)
	if j == nil {
		return notFound("no sync %s", id)
	}
	if !f(ns, j) {
		return nil
	}
	_, err := s.commit(ns)
	return err
}

// ---- pruning ----

// SyncPrunePlan: what to destroy of a kept-in-sync dataset's snapshots (oldest first). The
// newest stays whatever it is; of the sync points only `point`.
func SyncPrunePlan(l []syncSnap, k SyncKeep, now time.Time, point string) []string {
	if len(l) == 0 {
		return nil
	}
	keep := map[string]bool{l[len(l)-1].Name: true, point: true}
	hourly := 0
	months := map[string]bool{}
	for i := len(l) - 1; i >= 0; i-- {
		x := l[i]
		switch {
		case strings.HasPrefix(x.Name, MovePrefix):
		case x.Class == "hourly":
			if hourly++; hourly <= k.Hourly {
				keep[x.Name] = true
			}
		case x.Class == "daily" || x.Class == "weekly":
			if now.Sub(time.Unix(x.Time, 0)) <= time.Duration(k.Days)*24*time.Hour {
				keep[x.Name] = true
			}
		default: // manual, or not keelNAS's: never pruned
			keep[x.Name] = true
		}
	}
	// the first daily or weekly one of each of the last k.Months months
	first := now.UTC().AddDate(0, -(k.Months - 1), 0)
	oldest := first.Format("2006-01")
	if k.Months <= 0 {
		oldest = "9999"
	}
	for _, x := range l {
		if x.Class != "daily" && x.Class != "weekly" {
			continue
		}
		m := time.Unix(x.Time, 0).UTC().Format("2006-01")
		if !months[m] {
			months[m] = true
			if m >= oldest {
				keep[x.Name] = true
			}
		}
	}
	var out []string
	for _, x := range l {
		if !keep[x.Name] {
			out = append(out, x.Name)
		}
	}
	return out
}

// ---- a run ----

type syErr struct {
	code string
	text string
}

func (e *syErr) Error() string { return e.text }

// syRecv receives one stream into target: from "" = full, else -I from → to; a stream that
// broke is taken up with the resume token (also one left by an earlier run).
func (s *Server) syRecv(ctx context.Context, src BackupSource, source, target, from, to string, moved *atomic.Int64) error {
	var last error
	for try := 0; try <= mvRetries; try++ {
		if try > 0 {
			s.Log.Printf("sync: %s@%s: %v; trying again", source, to, last)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(mvRetryWait):
			}
		}
		q := url.Values{"ds": {source}}
		if tok := s.resumeToken(target); tok != "" {
			q.Set("resume", tok)
		} else {
			q.Set("to", to)
			if from != "" {
				q.Set("from", from)
				q.Set("all", "1")
			}
		}
		resp, err := bkRequest(ctx, src, "GET", "/backup/v1/send?"+q.Encode(), nil)
		if err == nil {
			pr := &progressReader{r: resp.Body, fn: func(n int64) {}}
			base := moved.Load()
			pr.fn = func(n int64) { moved.Store(base + n) }
			err = mvRecv(ctx, pr, "-u", "-s", "-o", "readonly=on", target)
			resp.Body.Close()
		}
		if last = err; err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return last
}

func hasSnap(l []syncSnap, name string) bool {
	return slices.ContainsFunc(l, func(x syncSnap) bool { return x.Name == name })
}

// commonSnap: the newest snapshot here that the source has too (same name and guid), -1 = none.
func commonSnap(here, there []syncSnap) int {
	g := map[string]string{}
	for _, x := range there {
		g[x.GUID] = x.Name
	}
	for i := len(here) - 1; i >= 0; i-- {
		if n, ok := g[here[i].GUID]; ok && n == here[i].Name {
			return i
		}
	}
	return -1
}

func (s *Server) sySrcSnaps(ctx context.Context, src BackupSource, ds string) ([]syncSnap, error) {
	var out struct {
		Snapshots []syncSnap `json:"snapshots"`
	}
	err := mvCall(ctx, src, "GET", "/backup/v1/snaps?ds="+url.QueryEscape(ds), nil, &out)
	return out.Snapshots, err
}

func (s *Server) sySrcDelete(ctx context.Context, src BackupSource, ds, snap string) error {
	q := url.Values{"ds": {ds}, "snap": {snap}}
	return mvCall(ctx, src, "DELETE", "/backup/v1/snapshot?"+q.Encode(), nil, nil)
}

// syItem brings one dataset up to a new sync point. It returns the point.
func (s *Server) syItem(ctx context.Context, job *SyncJob, it *SyncItem, st syItemStatus, moved *atomic.Int64) (point string, err error) {
	src := job.Source.backup()
	_, exists := s.datasets()[it.Target]
	to, made := st.Pending, false
	if exists && to == "" && s.resumeToken(it.Target) != "" {
		// a half-received stream whose end this keelNAS no longer knows (a new system disk)
		s.run("", "zfs", "receive", "-A", it.Target)
		_, exists = s.datasets()[it.Target]
	}
	if to != "" && (!exists || s.resumeToken(it.Target) == "") {
		s.sySrcDelete(ctx, src, it.Source, to) // nothing left to resume: a fresh point
		to = ""
	}
	if to == "" {
		var out struct {
			Snap string `json:"snap"`
		}
		if err := mvCall(ctx, src, "POST", "/backup/v1/snapshot", map[string]string{"ds": it.Source, "task": job.ID}, &out); err != nil {
			return "", fmt.Errorf("sync point on %s: %v", it.Source, err)
		}
		to, made = out.Snap, true
		// written down before the first byte: a keelnasd that stops in the middle of a long
		// stream takes it up again with the resume token
		s.syItemSet(job.ID, it.Source, func(x *syItemStatus) { x.Pending = to })
	}
	defer func() {
		if err == nil {
			return
		}
		if s.resumeToken(it.Target) != "" {
			s.syItemSet(job.ID, it.Source, func(x *syItemStatus) { x.Pending = to })
		} else {
			if made || st.Pending != "" {
				c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				s.sySrcDelete(c, src, it.Source, to)
				cancel()
			}
			s.syItemSet(job.ID, it.Source, func(x *syItemStatus) { x.Pending = "" })
		}
	}()
	there, err := s.sySrcSnaps(ctx, src, it.Source)
	if err != nil {
		return "", fmt.Errorf("snapshots of %s: %v", it.Source, err)
	}
	// the source's snapshots up to the point, without other tasks' keelmove- ones
	var line []syncSnap
	for _, x := range there {
		if x.Name == to || !strings.HasPrefix(x.Name, MovePrefix) {
			line = append(line, x)
		}
		if x.Name == to {
			break
		}
	}
	if len(line) == 0 || line[len(line)-1].Name != to {
		return "", fmt.Errorf("%s@%s is not on the source", it.Source, to)
	}
	created := false
	for round := 0; ; round++ {
		here := s.syncSnaps(it.Target)
		if hasSnap(here, to) {
			break
		}
		if round > 3 {
			return "", fmt.Errorf("%s: %s did not arrive", it.Target, to)
		}
		_, exists = s.datasets()[it.Target]
		if exists && s.resumeToken(it.Target) != "" { // the rest of a broken stream first
			if err := s.syRecv(ctx, src, it.Source, it.Target, "", to, moved); err != nil {
				return "", fmt.Errorf("%s → %s: %v", it.Source, it.Target, err)
			}
			continue
		}
		if !exists {
			parent := parentOf(it.Target)
			ds := s.datasets()
			if _, ok := ds[parent]; !ok {
				var err error
				if parent == job.Pool+"/shares" || parent == job.Pool+"/luns" {
					err = s.ensureParent(parent, ds)
				} else {
					_, err = s.run("", "zfs", "create", "-p", "-o", "canmount=off", parent)
				}
				if err != nil {
					return "", fmt.Errorf("make %s: %v", parent, err)
				}
			}
			if !it.Made {
				it.Made = true
				src := it.Source
				if err := s.syJobUpdate(job.ID, func(_ *State, j *SyncJob) bool {
					for i := range j.Items {
						if j.Items[i].Source == src {
							j.Items[i].Made = true
						}
					}
					return true
				}); err != nil {
					return "", err
				}
			}
			created = true
			if err := s.syRecv(ctx, src, it.Source, it.Target, "", line[0].Name, moved); err != nil {
				return "", fmt.Errorf("%s@%s → %s: %v", it.Source, line[0].Name, it.Target, err)
			}
			continue
		}
		c := commonSnap(here, there)
		if c < 0 {
			if !it.Made && !it.Adopt {
				return "", &syErr{"exists", fmt.Sprintf("%s is here already and is not a copy of %s", it.Target, it.Source)}
			}
			return "", &syErr{"no_common", fmt.Sprintf("%s and %s have no snapshot in common any more: the copy here cannot be continued", it.Source, it.Target)}
		}
		if c != len(here)-1 || it.Adopt {
			if !it.Adopt {
				return "", &syErr{"diverged", fmt.Sprintf("%s has snapshots newer than %s, the last one the source still has: going on would destroy them here, so nothing is done (to start this dataset again: leave it out with its copy destroyed, then add it)", it.Target, here[c].Name)}
			}
			if _, err := s.run("", "zfs", "set", "readonly=on", it.Target); err != nil {
				return "", err
			}
			if _, err := s.run("", "zfs", "rollback", "-r", it.Target+"@"+here[c].Name); err != nil {
				return "", err
			}
			s.Log.Printf("sync %s: %s rolled back to %s", job.ID, it.Target, here[c].Name)
		}
		if err := s.syRecv(ctx, src, it.Source, it.Target, here[c].Name, to, moved); err != nil {
			return "", fmt.Errorf("%s@%s → %s: %v", it.Source, to, it.Target, err)
		}
	}
	// received: classes, where it is mounted, the older points
	class := map[string]string{}
	for _, x := range there {
		class[x.GUID] = x.Class
	}
	here := s.syncSnaps(it.Target)
	for _, x := range here {
		if c := class[x.GUID]; x.Class == "" && slices.Contains(scheduledClasses, c) {
			if _, err := s.run("", "zfs", "set", ClassProp+"="+c, it.Target+"@"+x.Name); err != nil {
				s.Log.Printf("sync %s: class of %s@%s: %v", job.ID, it.Target, x.Name, err)
			}
		}
	}
	if created && it.Type == "filesystem" { // readable on the page (the dataset's file list), never shared
		if _, err := s.run("", "zfs", "set", "mountpoint=/sync/"+it.Target, it.Target); err != nil {
			s.Log.Printf("sync %s: mount %s: %v", job.ID, it.Target, err)
		}
	}
	for _, x := range here {
		if x.Name != to && strings.HasPrefix(x.Name, MovePrefix) {
			if _, err := s.run("", "zfs", "destroy", it.Target+"@"+x.Name); err != nil {
				s.Log.Printf("sync %s: %v", job.ID, err)
			}
		}
	}
	mine := MovePrefix + job.ID + "-"
	for _, x := range there {
		if x.Name != to && (strings.HasPrefix(x.Name, mine) || hasSnap(here, x.Name) && strings.HasPrefix(x.Name, MovePrefix)) {
			if err := s.sySrcDelete(ctx, src, it.Source, x.Name); err != nil {
				s.Log.Printf("sync %s: the source keeps %s@%s: %v", job.ID, it.Source, x.Name, err)
			}
		}
	}
	return to, nil
}

// syPrune applies the job's keep rule to one dataset here.
func (s *Server) syPrune(job *SyncJob, it *SyncItem, point string) {
	l := s.syncSnaps(it.Target)
	if point == "" {
		for _, x := range l {
			if strings.HasPrefix(x.Name, MovePrefix) {
				point = x.Name
			}
		}
	}
	for _, n := range SyncPrunePlan(l, job.keep(), s.now(), point) {
		if _, err := s.run("", "zfs", "destroy", it.Target+"@"+n); err != nil {
			s.Log.Printf("sync %s: prune %s@%s: %v", job.ID, it.Target, n, err)
		}
	}
}

func settingsOf(in *mvInfo) *SyncSettings {
	return &SyncSettings{Shares: in.Shares, LUNs: in.LUNs, Users: in.Users, Groups: in.Groups, Retention: in.Retention,
		Names: in.Names, AuditKeepDays: in.AuditKeepDays}
}

func jsonEq(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// syRun is one run of a job.
func (s *Server) syRun(ctx context.Context, id string, moved *atomic.Int64) error {
	st := s.State()
	jp := st.syncJob(id)
	if jp == nil {
		return notFound("no sync %s", id)
	}
	job := cloneSyncs([]SyncJob{*jp})[0]
	src := job.Source.backup()
	in, err := mvGetInfo(ctx, src)
	if err != nil {
		return fmt.Errorf("the source does not answer as it should: %v", err)
	}
	if in.Sync < 1 {
		return fmt.Errorf("the source's keelNAS (%s) is too old to be kept in sync from: upgrade it", in.Version)
	}
	// the datasets: gone ones marked, new shares and LUNs joined (or counted)
	byName := map[string]mvDS{}
	for _, d := range in.Datasets {
		byName[d.Name] = d
	}
	have := map[string]bool{}
	for i := range job.Items {
		it := &job.Items[i]
		have[it.Source] = true
		d, ok := byName[it.Source]
		it.Gone = !ok
		if ok {
			it.Share, it.LUN, it.Ours, it.Type = d.Share, d.LUN, d.Ours, d.Type
		}
	}
	untracked := []string{}
	for _, d := range in.Datasets {
		if (d.Share == "" && d.LUN == "") || have[d.Name] || slices.Contains(job.Skip, d.Name) {
			continue
		}
		if !job.Follow {
			untracked = append(untracked, d.Name)
			continue
		}
		job.Items = append(job.Items, SyncItem{Source: d.Name, Target: job.Pool + "/" + strings.TrimPrefix(d.Name, PoolOf(d.Name)+"/"),
			Type: d.Type, Share: d.Share, LUN: d.LUN, Ours: d.Ours})
		s.Log.Printf("sync %s: %s is new on the source: it joins", id, d.Name)
	}
	job.Source.Name, job.Source.Version = in.Name, in.Version
	set := settingsOf(in)
	if err := s.syJobUpdate(id, func(_ *State, j *SyncJob) bool {
		if jsonEq(j.Items, job.Items) && jsonEq(j.Settings, set) && j.Source.Name == in.Name && j.Source.Version == in.Version {
			return false
		}
		j.Items, j.Settings, j.SettingsAt, j.Source = job.Items, set, s.now().Format(time.RFC3339), job.Source
		return true
	}); err != nil {
		return err
	}
	s.sySet(id, func(b *syStatus) { b.Untracked = untracked })
	stat, _, _ := s.syGet(id)
	var failed []string
	n := 0
	for i := range job.Items {
		it := &job.Items[i]
		if it.Gone {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ist syItemStatus
		if x := stat.Items[it.Source]; x != nil {
			ist = *x
		}
		before := moved.Load()
		point, err := s.syItem(ctx, &job, it, ist, moved)
		if err != nil {
			code := ""
			if se, ok := err.(*syErr); ok {
				code = se.code
			}
			s.syItemSet(id, it.Source, func(x *syItemStatus) { x.Error, x.Code = err.Error(), code })
			s.Log.Printf("sync %s: %v", id, err)
			failed = append(failed, it.Source)
			continue
		}
		n++
		s.syItemSet(id, it.Source, func(x *syItemStatus) {
			*x = syItemStatus{Snap: point, At: s.now().Format(time.RFC3339), Bytes: moved.Load() - before}
		})
		if it.Adopt {
			srcName := it.Source
			s.syJobUpdate(id, func(_ *State, j *SyncJob) bool {
				for k := range j.Items {
					if j.Items[k].Source == srcName {
						j.Items[k].Adopt = false
					}
				}
				return true
			})
		}
		s.syPrune(&job, it, point)
	}
	if len(failed) > 0 {
		x, _, _ := s.syGet(id)
		return fmt.Errorf("%d of %d datasets not received; %s: %s", len(failed), len(failed)+n, failed[0], x.Items[failed[0]].Error)
	}
	// tell the source (docs/18 §3.6: it warns when this stops)
	if err := mvCall(ctx, src, "POST", "/backup/v1/done", map[string]any{"task": id, "name": s.hostname(), "datasets": n, "missing": untracked}, nil); err != nil {
		s.Log.Printf("sync %s: done: %v", id, err)
	}
	return nil
}

// syStart runs a job in the background (once at a time per job).
func (s *Server) syStart(id string, wait bool) error {
	if s.State().syncJob(id) == nil {
		return notFound("no sync %s", id)
	}
	s.sy.mu.Lock()
	s.syLoad()
	if s.sy.done[id] != nil {
		s.sy.mu.Unlock()
		return conflict("sync %s is running", id)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	moved := &atomic.Int64{}
	s.sy.running[id], s.sy.done[id], s.sy.moved[id] = cancel, done, moved
	delete(s.sy.behind, id)
	s.sy.mu.Unlock()
	run := func() {
		start := s.now()
		// until the run's end says otherwise: cut off (so the next hour tries again)
		s.sySet(id, func(b *syStatus) { b.TriedAt, b.Error = start.Format(time.RFC3339), syCutOff })
		err := s.syRun(ctx, id, moved)
		cancel()
		s.sySet(id, func(b *syStatus) {
			b.TriedAt, b.Bytes = start.Format(time.RFC3339), moved.Load()
			if err != nil {
				b.Error = err.Error()
				return
			}
			b.Error, b.LastAt = "", s.now().Format(time.RFC3339)
		})
		s.sy.mu.Lock()
		delete(s.sy.running, id)
		delete(s.sy.done, id)
		delete(s.sy.moved, id)
		delete(s.sy.behind, id)
		s.sy.mu.Unlock()
		close(done)
		if err != nil {
			s.Log.Printf("sync %s: %v", id, err)
		} else {
			s.Log.Printf("sync %s: in sync (%d bytes)", id, moved.Load())
		}
	}
	if wait {
		run()
	} else {
		go run()
	}
	return nil
}

// syStop stops a running run and waits for it.
func (s *Server) syStop(id string) {
	s.sy.mu.Lock()
	s.syLoad()
	cancel, done := s.sy.running[id], s.sy.done[id]
	s.sy.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// syncDue: the job runs at t (five past the hour: the source's hourly snapshot is there then).
func syncDue(j SyncJob, t time.Time) bool {
	if t.Minute() != 5 {
		return false
	}
	if j.Every > 0 {
		return t.Hour()%j.Every == 0
	}
	return t.Hour() == j.Hour
}

// syncTick (every minute from Tick): the jobs that are due; one whose last run failed is tried
// again every hour.
func (s *Server) syncTick(t time.Time) {
	if t.Minute() != 5 {
		return
	}
	for _, j := range s.State().Syncs {
		if j.Paused {
			continue
		}
		b, running, _ := s.syGet(j.ID)
		if (syncDue(j, t) || b.Error != "") && !running {
			s.syStart(j.ID, s.syncJobs)
		}
	}
}

// syncAlerts (docs/18 §2.5, §3.2): no common snapshot (error), nothing received for two days
// (error), the last run failed (warning), shares of the source that are not in the job (warning).
func (s *Server) syncAlerts() []Alert {
	var out []Alert
	now := s.now()
	for _, j := range s.State().Syncs {
		if j.Paused {
			continue
		}
		b, running, _ := s.syGet(j.ID)
		if running && b.Error == syCutOff {
			b.Error = ""
		}
		who := j.Source.Name
		if who == "" {
			who = j.Source.Host
		}
		for _, it := range j.Items {
			if x := b.Items[it.Source]; x != nil && (x.Code == "no_common" || x.Code == "diverged") {
				out = append(out, Alert{Level: "error", Code: "sync_no_common", Object: it.Target, Text: "Keeping in sync from " + who + ": " + x.Error})
			}
		}
		since := b.LastAt
		if since == "" {
			since = j.Created
		}
		last, err := time.Parse(time.RFC3339, since)
		switch {
		case err == nil && now.Sub(last) > backupStale:
			out = append(out, Alert{Level: "error", Code: "sync_stale", Object: who,
				Text: fmt.Sprintf("Keeping in sync from %s: nothing complete since %s%s", who, since, errSuffix(b.Error))})
		case b.Error != "":
			out = append(out, Alert{Level: "warning", Code: "sync_failed", Object: who,
				Text: fmt.Sprintf("Keeping in sync from %s: the last run failed: %s", who, b.Error)})
		}
		if len(b.Untracked) > 0 {
			out = append(out, Alert{Level: "warning", Code: "sync_untracked", Object: who,
				Text: fmt.Sprintf("Keeping in sync from %s: %d datasets with a share there are not taken: %s", who, len(b.Untracked), strings.Join(b.Untracked, ", "))})
		}
	}
	return out
}

// syBehind asks the source how far this job is behind (at most once a minute).
func (s *Server) syBehind(ctx context.Context, j SyncJob, fresh bool) ([]syncBehind, string) {
	s.sy.mu.Lock()
	s.syLoad()
	c, ok := s.sy.behind[j.ID]
	s.sy.mu.Unlock()
	if ok && !fresh && s.now().Sub(c.at) < time.Minute {
		return c.l, c.err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var out struct {
		Datasets []syncBehind `json:"datasets"`
	}
	c = syBehindCache{at: s.now()}
	if err := mvCall(ctx, j.Source.backup(), "GET", "/backup/v1/behind?task="+j.ID, nil, &out); err != nil {
		c.err = err.Error()
	} else {
		c.l = out.Datasets
	}
	s.sy.mu.Lock()
	s.sy.behind[j.ID] = c
	s.sy.mu.Unlock()
	return c.l, c.err
}

// ---- plan and API ----

type syncReq struct {
	Token  string    `json:"token"`
	Pool   string    `json:"pool"`
	Items  []string  `json:"items"` // the source's datasets; none = every one with a share or a LUN
	Adopt  bool      `json:"adopt"` // datasets that are here already may be rolled back to the common snapshot
	Every  int       `json:"every"`
	Hour   *int      `json:"hour"`
	Follow *bool     `json:"follow"`
	Keep   *SyncKeep `json:"keep"`
}

type syncPlanItem struct {
	SyncItem
	Mode     string `json:"mode"`             // new, adopt
	Common   string `json:"common,omitempty"` // adopt: the snapshot it continues from
	Drop     int    `json:"drop,omitempty"`   // adopt: snapshots here that are newer and go
	ShareOff string `json:"share_off,omitempty"`
	Estimate int64  `json:"estimate"`
}

type syncPlan struct {
	OK              bool           `json:"ok"`
	Source          MoveSource     `json:"source"`
	Pool            string         `json:"pool"`
	Free            int64          `json:"free"`
	Estimate        int64          `json:"estimate"`
	Need            int64          `json:"need"`
	Items           []syncPlanItem `json:"items"`
	Problems        []moveProblem  `json:"problems"`
	Notes           []moveMsg      `json:"notes"`
	PasswordsNeeded []string       `json:"passwords_needed"`
	NotTaken        []string       `json:"not_taken"`
	users           []User
	groups          []mvGroup
	info            *mvInfo
}

func validKeep(k *SyncKeep) error {
	if k != nil && (k.Hourly < 0 || k.Hourly > 10000 || k.Days < 1 || k.Days > 36500 || k.Months < 0 || k.Months > 1200) {
		return bad("keep: hourly 0 and up, days 1 and up, months 0 and up")
	}
	return nil
}

func validSchedule(every, hour int) error {
	if every < 0 || every > 24 || (every > 0 && 24%every != 0) {
		return bad("every: 0 (once a day) or 1, 2, 3, 4, 6, 8, 12 hours")
	}
	if hour < 0 || hour > 23 {
		return bad("hour: 0 to 23 (UTC)")
	}
	return nil
}

func (s *Server) syncPlanFor(ctx context.Context, req syncReq) (*syncPlan, error) {
	host, port, sec, pin, err := ParsePullToken(req.Token)
	if err != nil {
		return nil, bad("%v", err)
	}
	src := MoveSource{Host: host, Port: port, Secret: sec, Pin: pin}
	in, err := mvGetInfo(ctx, src.backup())
	if err != nil {
		return nil, &apiError{http.StatusBadGateway, "the source does not answer as it should: " + err.Error()}
	}
	if in.Sync < 1 {
		return nil, conflict("the source's keelNAS (%s) is too old to be kept in sync from: upgrade it first", in.Version)
	}
	src.Name, src.Version = in.Name, in.Version
	st := s.State()
	if req.Pool == "" && len(st.Pools) > 0 {
		req.Pool = st.Pools[0].Name
	}
	if st.Pool(req.Pool) == nil {
		return nil, bad("pool: no storage %q here", req.Pool)
	}
	p := &syncPlan{Source: src, Pool: req.Pool, Items: []syncPlanItem{}, Problems: []moveProblem{}, Notes: []moveMsg{}, PasswordsNeeded: []string{}, NotTaken: []string{}, info: in}
	prob := func(kind, item, code string, a ...any) {
		p.Problems = append(p.Problems, mkProblem(kind, item, mvMsg(code, a...)))
	}
	for _, j := range st.Syncs {
		if j.Source.Host == host && j.Source.Port == port && j.Pool == req.Pool {
			prob("item", "", "sync.twice", j.ID)
		}
	}
	byName := map[string]mvDS{}
	for _, d := range in.Datasets {
		byName[d.Name] = d
	}
	want := req.Items
	if want == nil {
		for _, d := range in.Datasets {
			if d.Share != "" || d.LUN != "" {
				want = append(want, d.Name)
			}
		}
	}
	tds := s.datasets()
	taken := map[string]bool{}
	for _, name := range want {
		d, ok := byName[name]
		if !ok {
			prob("item", name, "item.unknown", name)
			continue
		}
		if taken[name] {
			continue
		}
		taken[name] = true
		it := syncPlanItem{SyncItem: SyncItem{Source: d.Name, Target: req.Pool + "/" + strings.TrimPrefix(d.Name, PoolOf(d.Name)+"/"),
			Type: d.Type, Share: d.Share, LUN: d.LUN, Ours: d.Ours}, Mode: "new"}
		if j, _ := st.syncOf(it.Target); j != nil {
			prob("dataset", d.Name, "sync.taken", it.Target, j.ID)
			continue
		}
		if _, here := tds[it.Target]; here {
			// here already: it can go on from the newest snapshot both have (a finished move)
			there, err := s.sySrcSnaps(ctx, src.backup(), d.Name)
			if err != nil {
				return nil, &apiError{http.StatusBadGateway, "snapshots of " + d.Name + ": " + err.Error()}
			}
			mine := s.syncSnaps(it.Target)
			c := commonSnap(mine, there)
			switch {
			case c < 0:
				prob("dataset", d.Name, "sync.nocommon", it.Target)
			case slices.ContainsFunc(st.LUNs, func(l LUN) bool { return LUNDataset(l) == it.Target }):
				prob("iscsi", d.Name, "sync.lun", it.Target)
			default:
				it.Mode, it.Adopt, it.Common, it.Drop = "adopt", true, mine[c].Name, len(mine)-1-c
				if sh := st.ShareOf(it.Target); sh != nil {
					it.ShareOff = sh.Name
				}
				if !req.Adopt {
					prob("dataset", d.Name, "sync.adopt", it.Target, it.Common, it.Drop)
				}
			}
		} else {
			names := []string{}
			for _, x := range d.Snapshots {
				names = append(names, x.Name)
			}
			var e struct {
				Bytes int64 `json:"bytes"`
			}
			if err := mvCall(ctx, src.backup(), "POST", "/backup/v1/estimate", map[string]any{"ds": d.Name, "snaps": names, "current": true}, &e); err != nil {
				return nil, &apiError{http.StatusBadGateway, "estimate " + d.Name + ": " + err.Error()}
			}
			it.Estimate = e.Bytes
			p.Estimate += e.Bytes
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
	// the people: the numbers in the files must mean the same person here, or promote gives
	// the files to somebody else
	mp := &movePlan{Users: []User{}, Groups: []mvGroup{}, PasswordsNeeded: []string{}, Notes: []moveMsg{}}
	s.movePeople(in, mp, false, prob)
	p.users, p.groups, p.PasswordsNeeded, p.Notes = mp.Users, mp.Groups, mp.PasswordsNeeded, mp.Notes
	p.Free, p.Need = s.poolFree(req.Pool), needFor(p.Estimate)
	if p.Need > p.Free {
		prob("space", req.Pool, "space.all", req.Pool, humanBytes(p.Estimate), humanBytes(p.Need), humanBytes(p.Free), humanBytes(p.Need-p.Free))
	}
	p.OK = len(p.Problems) == 0
	return p, nil
}

// POST /v1/sync/plan: the checks, nothing changed.
func (s *Server) postSyncPlan(r *http.Request) (any, error) {
	var req syncReq
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	p, err := s.syncPlanFor(ctx, req)
	if err != nil {
		return nil, err
	}
	p.Source.Secret = ""
	return p, nil
}

func newID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// syncAdd puts a new job into the state; shares here on adopted datasets go (the datasets
// become read-only copies).
func (s *Server) syncAdd(job SyncJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ns := s.st.Clone()
	for _, it := range job.Items {
		if !it.Adopt {
			continue
		}
		ns.Shares = slices.DeleteFunc(ns.Shares, func(sh Share) bool { return sh.Dataset == it.Target })
		delete(ns.AutoSnap, it.Target)
	}
	ns.Syncs = append(ns.Syncs, job)
	_, err := s.commit(ns)
	return err
}

// POST /v1/syncs {as plan, "every", "hour", "follow", "keep"}: checks, makes the job and
// starts its first run.
func (s *Server) postSync(r *http.Request) (any, error) {
	var req syncReq
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	hour := DefaultBackupHour
	if req.Hour != nil {
		hour = *req.Hour
	}
	if err := validSchedule(req.Every, hour); err != nil {
		return nil, err
	}
	if err := validKeep(req.Keep); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	p, err := s.syncPlanFor(ctx, req)
	if err != nil {
		return nil, err
	}
	if !p.OK {
		return nil, conflict("keeping in sync cannot start: %s", problemTexts(p.Problems))
	}
	job := SyncJob{ID: newID(), Source: p.Source, Pool: p.Pool, Every: req.Every, Hour: hour, Follow: req.Follow == nil || *req.Follow,
		Keep: req.Keep, Created: s.now().Format(time.RFC3339), Settings: settingsOf(p.info), SettingsAt: s.now().Format(time.RFC3339)}
	for _, it := range p.Items {
		job.Items = append(job.Items, it.SyncItem)
	}
	if req.Items != nil { // a chosen list: the others with a share are left out on purpose
		for _, d := range p.info.Datasets {
			if (d.Share != "" || d.LUN != "") && !slices.Contains(req.Items, d.Name) {
				job.Skip = append(job.Skip, d.Name)
			}
		}
	}
	if err := s.syncAdd(job); err != nil {
		return nil, err
	}
	s.Log.Printf("sync %s: from %s (%s:%d), %d datasets into %s", job.ID, p.Source.Name, p.Source.Host, p.Source.Port, len(job.Items), job.Pool)
	if err := s.syStart(job.ID, s.syncJobs); err != nil {
		return nil, err
	}
	return s.syncView(r.Context(), *s.State().syncJob(job.ID), false), nil
}

// POST /v1/moves/{id}/keep {"every", "hour", "follow", "keep"}: a move that has received
// everything goes on as a job (docs/09 §4.2) instead of being finished.
func (s *Server) postMoveKeep(r *http.Request) (any, error) {
	var req syncReq
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	hour := DefaultBackupHour
	if req.Hour != nil {
		hour = *req.Hour
	}
	if err := validSchedule(req.Every, hour); err != nil {
		return nil, err
	}
	if err := validKeep(req.Keep); err != nil {
		return nil, err
	}
	t := s.mvGet(r.PathValue("id"))
	switch {
	case t == nil:
		return nil, notFound("no move %s", r.PathValue("id"))
	case t.Mode == modePick:
		return nil, conflict("only a move of whole datasets can be kept in sync")
	case t.Running || t.State != "received":
		return nil, conflict("move %s is %s: keeping in sync needs everything received", t.ID, t.State)
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	in, err := mvGetInfo(ctx, t.Source.backup())
	if err != nil {
		return nil, &apiError{http.StatusBadGateway, "the source does not answer as it should: " + err.Error()}
	}
	if in.Sync < 1 {
		return nil, conflict("the source's keelNAS (%s) is too old to be kept in sync from: upgrade it first", in.Version)
	}
	byName := map[string]mvDS{}
	for _, d := range in.Datasets {
		byName[d.Name] = d
	}
	job := SyncJob{ID: newID(), Source: t.Source, Pool: t.Pool, Every: req.Every, Hour: hour, Follow: req.Follow == nil || *req.Follow,
		Keep: req.Keep, Created: s.now().Format(time.RFC3339), Settings: settingsOf(in), SettingsAt: s.now().Format(time.RFC3339)}
	for _, it := range t.Items {
		d := byName[it.Source]
		if it.Target != t.Pool+"/"+strings.TrimPrefix(it.Source, PoolOf(it.Source)+"/") {
			return nil, conflict("%s was renamed to %s in this move: a renamed dataset cannot be kept in sync", it.Source, it.Target)
		}
		job.Items = append(job.Items, SyncItem{Source: it.Source, Target: it.Target, Type: it.Type, Share: d.Share, LUN: d.LUN, Ours: it.Ours, Made: it.Made})
	}
	for _, d := range in.Datasets {
		if (d.Share != "" || d.LUN != "") && !slices.ContainsFunc(job.Items, func(x SyncItem) bool { return x.Source == d.Name }) {
			job.Skip = append(job.Skip, d.Name)
		}
	}
	if err := s.syncAdd(job); err != nil {
		return nil, err
	}
	// the move's end snapshots are the first common ones: the first run replaces them
	t.State, t.Phase, t.Finished = "done", "", s.now().Format(time.RFC3339)
	t.Notes = append(t.Notes, mvMsg("note.kept", job.ID))
	s.mvPut(t)
	s.Log.Printf("sync %s: goes on from move %s", job.ID, t.ID)
	if err := s.syStart(job.ID, s.syncJobs); err != nil {
		return nil, err
	}
	return s.syncView(r.Context(), *s.State().syncJob(job.ID), false), nil
}

type syncItemView struct {
	SyncItem
	syItemStatus
	Behind *syncBehind `json:"behind,omitempty"`
}

type syncJobView struct {
	SyncJob
	Keep        SyncKeep       `json:"keep"`
	Items       []syncItemView `json:"items"`
	Status      syStatus       `json:"status"`
	Running     bool           `json:"running"`
	Moved       int64          `json:"moved"`
	BehindError string         `json:"behind_error,omitempty"`
	SourceNames []string       `json:"source_names"` // the source's LAN names (promote can take them)
}

func (s *Server) syncView(ctx context.Context, j SyncJob, behind bool) syncJobView {
	b, running, moved := s.syGet(j.ID)
	v := syncJobView{SyncJob: j, Keep: j.keep(), Items: []syncItemView{}, Running: running, Moved: moved}
	v.SourceNames = []string{}
	if j.Settings != nil && j.Settings.Names != nil {
		v.SourceNames = j.Settings.Names
	}
	v.Source.Secret, v.Settings = "", nil
	bh := map[string]syncBehind{}
	if behind && !running {
		l, e := s.syBehind(ctx, j, false)
		v.BehindError = e
		for _, x := range l {
			bh[x.Dataset] = x
		}
	}
	for _, it := range j.Items {
		iv := syncItemView{SyncItem: it}
		if x := b.Items[it.Source]; x != nil {
			iv.syItemStatus = *x
		}
		if x, ok := bh[it.Source]; ok {
			iv.Behind = &x
		}
		v.Items = append(v.Items, iv)
	}
	b.Items = nil
	if running && b.Error == syCutOff {
		b.Error = ""
	}
	v.Status = b
	return v
}

// GET /v1/syncs[?behind=1]
func (s *Server) getSyncs(r *http.Request) (any, error) {
	out := []syncJobView{}
	for _, j := range s.State().Syncs {
		out = append(out, s.syncView(r.Context(), j, r.URL.Query().Get("behind") == "1"))
	}
	return map[string]any{"syncs": out, "default_keep": DefaultSyncKeep}, nil
}

// PUT /v1/syncs/{id} {"every", "hour", "paused", "follow", "keep", "skip"}: only what is given.
func (s *Server) putSync(r *http.Request) (any, error) {
	var req struct {
		Every  *int      `json:"every"`
		Hour   *int      `json:"hour"`
		Paused *bool     `json:"paused"`
		Follow *bool     `json:"follow"`
		Keep   *SyncKeep `json:"keep"`
		Skip   *[]string `json:"skip"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if err := validKeep(req.Keep); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	var verr error
	err := s.syJobUpdate(id, func(_ *State, j *SyncJob) bool {
		every, hour := j.Every, j.Hour
		if req.Every != nil {
			every = *req.Every
		}
		if req.Hour != nil {
			hour = *req.Hour
		}
		if verr = validSchedule(every, hour); verr != nil {
			return false
		}
		j.Every, j.Hour = every, hour
		if req.Paused != nil {
			j.Paused = *req.Paused
		}
		if req.Follow != nil {
			j.Follow = *req.Follow
		}
		if req.Keep != nil {
			j.Keep = req.Keep
		}
		if req.Skip != nil {
			j.Skip = *req.Skip
		}
		return true
	})
	if err == nil {
		err = verr
	}
	if err != nil {
		return nil, err
	}
	return s.syncView(r.Context(), *s.State().syncJob(id), false), nil
}

// POST /v1/syncs/{id}/run: now.
func (s *Server) postSyncRun(r *http.Request) (any, error) {
	return map[string]any{}, s.syStart(r.PathValue("id"), s.syncJobs)
}

// POST /v1/syncs/{id}/items {"source"}: a dataset of the source joins (and leaves Skip).
func (s *Server) postSyncItem(r *http.Request) (any, error) {
	var req struct {
		Source string `json:"source"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	j := s.State().syncJob(id)
	if j == nil {
		return nil, notFound("no sync %s", id)
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	in, err := mvGetInfo(ctx, j.Source.backup())
	if err != nil {
		return nil, &apiError{http.StatusBadGateway, "the source does not answer as it should: " + err.Error()}
	}
	i := slices.IndexFunc(in.Datasets, func(d mvDS) bool { return d.Name == req.Source })
	if i < 0 {
		return nil, notFound("the source has no dataset %q to take", req.Source)
	}
	d := in.Datasets[i]
	target := j.Pool + "/" + strings.TrimPrefix(d.Name, PoolOf(d.Name)+"/")
	if _, here := s.datasets()[target]; here {
		return nil, conflict("%s is here already", target)
	}
	err = s.syJobUpdate(id, func(_ *State, j *SyncJob) bool {
		j.Skip = slices.DeleteFunc(j.Skip, func(x string) bool { return x == d.Name })
		if !slices.ContainsFunc(j.Items, func(x SyncItem) bool { return x.Source == d.Name }) {
			j.Items = append(j.Items, SyncItem{Source: d.Name, Target: target, Type: d.Type, Share: d.Share, LUN: d.LUN, Ours: d.Ours})
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return s.syncView(r.Context(), *s.State().syncJob(id), false), nil
}

// syDestroy destroys a dataset this job made (never another one).
func (s *Server) syDestroy(it SyncItem) error {
	if !it.Made {
		return nil
	}
	s.Sys.Run("", "zfs", "receive", "-A", it.Target)
	if _, ok := s.datasets()[it.Target]; !ok {
		return nil
	}
	_, err := s.run("", "zfs", "destroy", "-r", it.Target)
	return err
}

// DELETE /v1/syncs/{id}/items?source=D[&destroy=1]: the dataset leaves the job (and is not
// taken again by itself); its copy here stays, read-only, unless destroy=1.
func (s *Server) deleteSyncItem(r *http.Request) (any, error) {
	id, source := r.PathValue("id"), r.URL.Query().Get("source")
	j := s.State().syncJob(id)
	if j == nil {
		return nil, notFound("no sync %s", id)
	}
	i := slices.IndexFunc(j.Items, func(x SyncItem) bool { return x.Source == source })
	if i < 0 {
		return nil, notFound("sync %s has no dataset %q", id, source)
	}
	if _, running, _ := s.syGet(id); running {
		return nil, conflict("sync %s is running", id)
	}
	it := j.Items[i]
	b, _, _ := s.syGet(id)
	if x := b.Items[source]; x != nil && !it.Gone {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		for _, n := range []string{x.Snap, x.Pending} {
			if n != "" {
				s.sySrcDelete(ctx, j.Source.backup(), source, n)
			}
		}
		cancel()
	}
	if r.URL.Query().Get("destroy") == "1" {
		if err := s.syDestroy(it); err != nil {
			return nil, err
		}
	}
	if err := s.syJobUpdate(id, func(_ *State, j *SyncJob) bool {
		j.Items = slices.DeleteFunc(j.Items, func(x SyncItem) bool { return x.Source == source })
		if !it.Gone && !slices.Contains(j.Skip, source) {
			j.Skip = append(j.Skip, source)
		}
		return true
	}); err != nil {
		return nil, err
	}
	s.sySet(id, func(b *syStatus) { delete(b.Items, source) })
	return s.syncView(r.Context(), *s.State().syncJob(id), false), nil
}

// syForget takes a job out of the state and tells the source (as far as it answers).
func (s *Server) syForget(ctx context.Context, j SyncJob) error {
	s.mu.Lock()
	ns := s.st.Clone()
	ns.Syncs = slices.DeleteFunc(ns.Syncs, func(x SyncJob) bool { return x.ID == j.ID })
	_, err := s.commit(ns)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	b, _, _ := s.syGet(j.ID)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	src := j.Source.backup()
	for _, it := range j.Items {
		if x := b.Items[it.Source]; x != nil && !it.Gone {
			for _, n := range []string{x.Snap, x.Pending} {
				if n != "" && ctx.Err() == nil {
					s.sySrcDelete(ctx, src, it.Source, n)
				}
			}
		}
	}
	mvCall(ctx, src, "POST", "/backup/v1/done", map[string]any{"task": j.ID, "stop": true}, nil)
	s.sy.mu.Lock()
	delete(s.sy.status, j.ID)
	delete(s.sy.behind, j.ID)
	s.sy.mu.Unlock()
	s.sySet("", nil)
	return nil
}

// DELETE /v1/syncs/{id}[?destroy=1]: stop keeping in sync. The copies stay (read-only, with
// their snapshots) unless destroy=1, which destroys the datasets this job made.
func (s *Server) deleteSync(r *http.Request) (any, error) {
	id := r.PathValue("id")
	jp := s.State().syncJob(id)
	if jp == nil {
		return nil, notFound("no sync %s", id)
	}
	j := *jp
	s.syStop(id)
	notes := []string{}
	if r.URL.Query().Get("destroy") == "1" {
		for _, it := range j.Items {
			if err := s.syDestroy(it); err != nil {
				notes = append(notes, err.Error())
			}
		}
	}
	if err := s.syForget(r.Context(), j); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "notes": notes}, nil
}

// POST /v1/syncs/{id}/promote {"force", "names"} ("转为主", docs/09 §4.2): the copies become
// this keelNAS's own datasets, read-write, shared as the source shared them when it was last
// read; the job ends. Without force it refuses when the source says this keelNAS is behind,
// does not answer, or a user's number means somebody else here. names: the source's LAN names
// are answered here from now on (only when the source is gone or renamed).
func (s *Server) postSyncPromote(r *http.Request) (any, error) {
	var req struct {
		Force bool `json:"force"`
		Names bool `json:"names"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	jp := s.State().syncJob(id)
	if jp == nil {
		return nil, notFound("no sync %s", id)
	}
	j := cloneSyncs([]SyncJob{*jp})[0]
	if _, running, _ := s.syGet(id); running {
		return nil, conflict("sync %s is running: wait for it or stop it first", id)
	}
	if j.Settings == nil {
		return nil, conflict("sync %s never read the source's settings", id)
	}
	b, _, _ := s.syGet(id)
	if !req.Force {
		l, e := s.syBehind(r.Context(), j, true)
		if e != "" {
			return nil, conflict("the source does not answer (%s): whether this copy is complete is unknown; with force it is taken as it is", e)
		}
		for _, x := range l {
			if x.Written > 0 || x.Snapshots > 0 {
				return nil, conflict("the copy of %s is behind (%s written there since the last run): disconnect the users there, run the sync once more, then promote; or use force", x.Dataset, humanBytes(x.Written))
			}
		}
	}
	set := j.Settings
	in := &mvInfo{Users: set.Users, Groups: set.Groups}
	mp := &movePlan{Users: []User{}, Groups: []mvGroup{}, PasswordsNeeded: []string{}, Notes: []moveMsg{}}
	var probs []moveProblem
	s.movePeople(in, mp, false, func(kind, item, code string, a ...any) {
		probs = append(probs, mkProblem(kind, item, mvMsg(code, a...)))
	})
	notes := []string{}
	if len(probs) > 0 {
		if !req.Force {
			return nil, conflict("users or groups of the source are somebody else here: %s", problemTexts(probs))
		}
		for _, p := range probs {
			notes = append(notes, p.Text)
		}
	}
	// the datasets that have a copy
	t := &MoveTask{ID: id, Pool: j.Pool, Users: mp.Users, Groups: mp.Groups, Retention: set.Retention}
	var items []SyncItem
	for _, it := range j.Items {
		if len(s.syncSnaps(it.Target)) == 0 {
			notes = append(notes, fmt.Sprintf("%s was never received: left out", it.Source))
			continue
		}
		if tok := s.resumeToken(it.Target); tok != "" {
			s.run("", "zfs", "receive", "-A", it.Target)
		}
		items = append(items, it)
		t.Items = append(t.Items, MoveItem{Source: it.Source, Target: it.Target, Type: it.Type})
	}
	if len(items) == 0 {
		return nil, conflict("sync %s has received nothing yet", id)
	}
	if err := s.mvFinishPrep(t); err != nil {
		return nil, err
	}
	for _, it := range items {
		if it.Type == "filesystem" && it.Made && parentOf(it.Target) != j.Pool+"/shares" {
			if _, err := s.run("", "zfs", "set", "mountpoint=/"+it.Target, it.Target); err != nil {
				notes = append(notes, err.Error())
			}
		}
		for _, x := range s.syncSnaps(it.Target) {
			if strings.HasPrefix(x.Name, MovePrefix) {
				s.run("", "zfs", "destroy", it.Target+"@"+x.Name)
			}
		}
	}
	if err := s.mvSettings(t); err != nil {
		return nil, err
	}
	s.mu.Lock()
	ns := s.st.Clone()
	for _, it := range items {
		if (it.Ours || it.Made) && !ns.Ours(it.Target) {
			ns.Datasets = append(ns.Datasets, it.Target)
		}
		if it.Share != "" {
			for _, sh := range set.Shares {
				if sh.Name != it.Share {
					continue
				}
				if ns.Share(sh.Name) != nil {
					notes = append(notes, fmt.Sprintf("a share %s is here already: %s is not shared", sh.Name, it.Target))
					continue
				}
				sh.Dataset, sh.Pool, sh.Owner = it.Target, "", ""
				ns.Shares = append(ns.Shares, sh)
			}
		}
		if it.LUN != "" {
			for _, l := range set.LUNs {
				if l.Name != it.LUN {
					continue
				}
				if ns.LUN(l.Name) != nil {
					notes = append(notes, fmt.Sprintf("an iSCSI target %s is here already: %s is not offered", l.Name, it.Target))
					continue
				}
				ns.LUNs = append(ns.LUNs, LUN{Name: l.Name, Pool: j.Pool, SizeGiB: l.SizeGiB})
			}
		}
	}
	if req.Names {
		for _, n := range set.Names {
			if !slices.Contains(ns.Names, n) {
				ns.Names = append(ns.Names, n)
			}
		}
	}
	if ns.AuditKeepDays == nil && set.AuditKeepDays != nil {
		d := *set.AuditKeepDays
		ns.AuditKeepDays = &d
	}
	ns.Syncs = slices.DeleteFunc(ns.Syncs, func(x SyncJob) bool { return x.ID == id })
	errs, err := s.commit(ns)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	notes = append(notes, errs...)
	// the source, if it is still there: its sync points go, it stops expecting this keelNAS
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	for _, it := range items {
		if x := b.Items[it.Source]; x != nil && x.Snap != "" && ctx.Err() == nil {
			s.sySrcDelete(ctx, j.Source.backup(), it.Source, x.Snap)
		}
	}
	mvCall(ctx, j.Source.backup(), "POST", "/backup/v1/done", map[string]any{"task": id, "stop": true}, nil)
	s.sy.mu.Lock()
	delete(s.sy.status, id)
	delete(s.sy.behind, id)
	s.sy.mu.Unlock()
	s.sySet("", nil)
	s.Log.Printf("sync %s: promoted: %d datasets are this keelNAS's own now", id, len(items))
	return map[string]any{"ok": true, "datasets": len(items), "notes": notes, "passwords_needed": mp.PasswordsNeeded}, nil
}
