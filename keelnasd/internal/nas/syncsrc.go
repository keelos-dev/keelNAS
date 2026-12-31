package nas

// Keeping two keelNAS in sync (docs/18, docs/09 §4.2), the source side. The other keelNAS (the
// target) does everything with its token on the move port: each run it makes a keelmove-<job>-
// snapshot here (held: it is what the next run builds on), takes `-I` from the last one, and
// deletes the last one. What is here for it only:
//   GET  /backup/v1/snaps?ds=D     every snapshot of D with its guid (to find a common one)
//   GET  /backup/v1/behind?task=J  how far the target is behind, per dataset
//   POST /backup/v1/done           "I fetched": this keelNAS remembers who fetches and when,
//                                  and says so when that stops (alert sync_not_fetched)

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const syncServedFile = "sync-served.json" // next to state.json, system disk only

type svRuntime struct {
	mu     sync.Mutex
	loaded bool
	list   []syncServed
}

// syncSnap is one snapshot as both sides list it (oldest first).
type syncSnap struct {
	Name  string `json:"name"`
	GUID  string `json:"guid"`
	Time  int64  `json:"time"`
	Class string `json:"class,omitempty"`
}

// syncSnaps lists a dataset's snapshots, oldest first (nil = no such dataset).
func (s *Server) syncSnaps(ds string) []syncSnap {
	out, err := s.Sys.Run("", "zfs", "list", "-H", "-p", "-t", "snapshot", "-o", "name,guid,creation,"+ClassProp, "-d", "1", ds)
	if err != nil {
		return nil
	}
	l := []syncSnap{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 4 {
			continue
		}
		_, n, ok := strings.Cut(f[0], "@")
		if !ok {
			continue
		}
		c, _ := strconv.ParseInt(f[2], 10, 64)
		x := syncSnap{Name: n, GUID: f[1], Time: c}
		if f[3] != "-" {
			x.Class = f[3]
		}
		l = append(l, x)
	}
	sort.SliceStable(l, func(i, j int) bool { return l[i].Time < l[j].Time })
	return l
}

// GET /backup/v1/snaps?ds=D → {snapshots: [{name, guid, time, class}]}, oldest first, the
// keelmove- ones included.
func (s *Server) srcSnaps(r *http.Request, _ MoveToken) (any, error) {
	d, err := s.srcDataset(r.URL.Query().Get("ds"))
	if err != nil {
		return nil, err
	}
	l := s.syncSnaps(d.Name)
	if l == nil {
		l = []syncSnap{}
	}
	return map[string]any{"snapshots": l}, nil
}

// syncBehind is how far a target is behind on one dataset: the scheduled and manual snapshots
// made after its sync point, and what was written since.
type syncBehind struct {
	Dataset   string `json:"dataset"`
	Snap      string `json:"snap"`
	Snapshots int    `json:"snapshots"`
	Written   int64  `json:"written"`
}

// GET /backup/v1/behind?task=J → {datasets: [...]}: for every dataset with a keelmove-J-
// snapshot of this token (the newest one counts).
func (s *Server) srcBehind(r *http.Request, tok MoveToken) (any, error) {
	task := r.URL.Query().Get("task")
	if !taskIDRE.MatchString(task) {
		return nil, bad("task: 1 to 16 of a-z, 0-9")
	}
	ds, err := s.srcDatasets(s.State())
	if err != nil {
		return nil, err
	}
	res := []syncBehind{}
	for _, d := range ds {
		l := s.syncSnaps(d.Name)
		at := -1
		for i, x := range l {
			if strings.HasPrefix(x.Name, MovePrefix+task+"-") {
				at = i
			}
		}
		if at < 0 {
			continue
		}
		b := syncBehind{Dataset: d.Name, Snap: l[at].Name}
		for _, x := range l[at+1:] {
			if !strings.HasPrefix(x.Name, MovePrefix) {
				b.Snapshots++
			}
		}
		if out, err := s.Sys.Run("", "zfs", "get", "-H", "-p", "-o", "value", "written@"+b.Snap, d.Name); err == nil {
			b.Written, _ = strconv.ParseInt(strings.TrimSpace(out), 10, 64)
		}
		res = append(res, b)
	}
	return map[string]any{"datasets": res}, nil
}

// syncServed: one keelNAS that keeps itself in sync from this one (by the token it uses).
type syncServed struct {
	Token string `json:"token"`
	Task  string `json:"task"`
	Name  string `json:"name"` // what the target calls itself
	At    string `json:"at"`   // its last "done"
	// Datasets it took at that time, Missing: the ones with a share or LUN here it does not take
	Datasets int      `json:"datasets"`
	Missing  []string `json:"missing,omitempty"`
}

func (s *Server) servedPath() string {
	return filepath.Join(filepath.Dir(s.StatePath), syncServedFile)
}

// servedLoad reads the file once (under sv.mu).
func (s *Server) servedLoad() {
	if s.sv.loaded {
		return
	}
	s.sv.loaded = true
	if b, err := s.Sys.ReadFile(s.servedPath()); err == nil {
		json.Unmarshal(b, &s.sv.list)
	}
}

func (s *Server) servedSaveLocked() {
	b, _ := json.MarshalIndent(s.sv.list, "", "  ")
	if err := s.Sys.WriteFile(s.servedPath(), b, 0o600); err != nil {
		s.Log.Printf("sync: %s: %v", s.servedPath(), err)
	}
}

func (s *Server) servedList() []syncServed {
	s.sv.mu.Lock()
	defer s.sv.mu.Unlock()
	s.servedLoad()
	return append([]syncServed{}, s.sv.list...)
}

// servedDrop forgets the target of a token (the token was deleted).
func (s *Server) servedDrop(token string) {
	s.sv.mu.Lock()
	defer s.sv.mu.Unlock()
	s.servedLoad()
	n := len(s.sv.list)
	for i := 0; i < len(s.sv.list); i++ {
		if s.sv.list[i].Token == token {
			s.sv.list = append(s.sv.list[:i], s.sv.list[i+1:]...)
			i--
		}
	}
	if len(s.sv.list) != n {
		s.servedSaveLocked()
	}
}

// POST /backup/v1/done {"task", "name", "datasets", "missing"}: the target finished a run
// with every dataset received. {"task", "stop": true}: it no longer keeps in sync (the job
// was deleted or turned into the main one).
func (s *Server) srcDone(r *http.Request, tok MoveToken) (any, error) {
	var req struct {
		Task     string   `json:"task"`
		Name     string   `json:"name"`
		Datasets int      `json:"datasets"`
		Missing  []string `json:"missing"`
		Stop     bool     `json:"stop"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if !taskIDRE.MatchString(req.Task) {
		return nil, bad("task: 1 to 16 of a-z, 0-9")
	}
	if len(req.Name) > 64 || len(req.Missing) > 1000 {
		return nil, bad("name or missing: too long")
	}
	s.sv.mu.Lock()
	defer s.sv.mu.Unlock()
	s.servedLoad()
	at := -1
	for i, x := range s.sv.list {
		if x.Token == tok.ID && x.Task == req.Task {
			at = i
		}
	}
	if req.Stop {
		if at >= 0 {
			s.sv.list = append(s.sv.list[:at], s.sv.list[at+1:]...)
			s.servedSaveLocked()
		}
		return map[string]bool{"ok": true}, nil
	}
	e := syncServed{Token: tok.ID, Task: req.Task, Name: req.Name, At: s.now().Format(time.RFC3339), Datasets: req.Datasets, Missing: req.Missing}
	if at >= 0 {
		s.sv.list[at] = e
	} else {
		s.sv.list = append(s.sv.list, e)
	}
	s.servedSaveLocked()
	return map[string]bool{"ok": true}, nil
}

// servedAlerts: a keelNAS that kept itself in sync from this one has not fetched for two days
// (docs/18 §3.6: the backup machine is one nobody looks at, so the main one says it too).
func (s *Server) servedAlerts() []Alert {
	var out []Alert
	now := s.now()
	for _, x := range s.servedList() {
		at, err := time.Parse(time.RFC3339, x.At)
		who := x.Name
		if who == "" {
			who = "token " + x.Token
		}
		if err == nil && now.Sub(at) > backupStale {
			out = append(out, Alert{Level: "error", Code: "sync_not_fetched", Object: who,
				Text: fmt.Sprintf("The backup keelNAS %s has not fetched from this one since %s.", who, x.At)})
		} else if len(x.Missing) > 0 {
			out = append(out, Alert{Level: "warning", Code: "sync_not_covered", Object: who,
				Text: fmt.Sprintf("The backup keelNAS %s does not take %d datasets of this one: %s", who, len(x.Missing), strings.Join(x.Missing, ", "))})
		}
	}
	return out
}

// GET /v1/sync/served: who keeps itself in sync from this keelNAS.
func (s *Server) getSyncServed(r *http.Request) (any, error) {
	return map[string]any{"served": s.servedList()}, nil
}
