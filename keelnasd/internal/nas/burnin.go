package nas

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"keelnas/pkg/burnjob"
	"keelnas/pkg/disktest"
	"keelnas/pkg/smart"
)

// The burn-in (docs/04 section 15.4): zeros written over a whole disk and read back
// (pkg/disktest, run by pkg/burnjob the way keelOS's host runs its own disks'). DESTRUCTIVE.
// Only a disk with nothing keelNAS uses on it: not the system, not the seed disk, no pool (an
// imported one or another's label), not mounted, swap or held by another GEOM class; the
// request names its serial number. While it runs the disk is not free (Content "burn-in"), so
// no storage takes it. A run outlives keelnasd: saved next to the state, resumed when keelnasd
// starts. Results by disk (serial number), the newest burnKeep, curves only on the newest
// burnCurvesKeep, in burnins.json next to the state.

const (
	burnKeep       = 20
	burnCurvesKeep = 3
)

// variables for the tests
var (
	burnBlock       = 4 << 20 // the I/O size (disktest's default)
	burnInterval    = 10 * time.Second
	burnStateEvery  = 30 * time.Second
	burnResumeWait  = 2 * time.Minute
	burnResumeEvery = 10 * time.Second
	burnDev         = func(name string) string { return "/dev/" + name }
	burnHeadZero    = burnjob.HeadZero
	// burnFormat: FORMAT UNIT on the host's disks (camcontrol; pkg/scsifmt)
	burnFormat = burnjob.FormatHost()
	// burnRun: disktest.BurnIn in a process of its own (keelnasd _burnin, one map lock per disk)
	burnRun = func(ctx context.Context, path string, size int64, o disktest.BurnOptions, h disktest.BurnHooks) (disktest.BurnResult, error) {
		exe, err := os.Executable()
		if err != nil {
			return disktest.BurnIn(ctx, path, size, o, h)
		}
		return disktest.BurnInProc(ctx, exe, path, size, o, h)
	}
)

// BurnRequest is POST /v1/hardware/disks/{name}/burnin.
type BurnRequest struct {
	Confirm string `json:"confirm"`           // the disk's serial number exactly (its name without one)
	Streams int    `json:"streams,omitempty"` // parallel streams, default 8
	// Format: FORMAT UNIT first (a SAS disk only: GET …/burnin says format_ok)
	Format bool `json:"format,omitempty"`
}

// BurnCheck is one result: GET /v1/hardware/disks/{name}/checks lists them, newest first (the
// fields of keelOS's disk checks, so that keel's dialog shows them).
type BurnCheck struct {
	Disk     string           `json:"disk"`
	Model    string           `json:"model,omitempty"`
	Serial   string           `json:"serial,omitempty"`
	Started  time.Time        `json:"started"`
	Finished time.Time        `json:"finished,omitzero"`
	Verdict  disktest.Verdict `json:"verdict"`
	BurnIn   *burnjob.Result  `json:"burn_in"`
}

// BurnBadge is a running burn-in on the hardware page.
type BurnBadge struct {
	Queued  bool    `json:"queued,omitempty"`
	Percent float64 `json:"percent"`
	Phase   string  `json:"phase,omitempty"` // format, write, read
}

type burnRT struct {
	mu    sync.Mutex
	live  map[string]*burnjob.Live      // disk name -> its run
	stop  map[string]context.CancelFunc // disk name -> stops it
	was   map[string]string             // a name before a format -> the one the disk came back with
	store *burnjob.Store                // the running ones, saved
	hist  map[string][]BurnCheck        // key -> results, newest first; nil: not read yet
}

func (s *Server) burnDir() string { return filepath.Dir(s.StatePath) }

func (s *Server) burnResultsPath() string { return filepath.Join(s.burnDir(), "burnins.json") }

// burnInit (s.burn.mu held)
func (s *Server) burnInit() {
	b := &s.burn
	if b.live == nil {
		b.live, b.stop = map[string]*burnjob.Live{}, map[string]context.CancelFunc{}
	}
	if b.store == nil {
		b.store = &burnjob.Store{Path: func() string { return filepath.Join(s.burnDir(), "burnins-running.json") }}
	}
	if b.hist == nil {
		b.hist = map[string][]BurnCheck{}
		if data, err := s.Sys.ReadFile(s.burnResultsPath()); err == nil {
			if err := json.Unmarshal(data, &b.hist); err != nil {
				s.Log.Printf("burn-in: %s: %v", s.burnResultsPath(), err)
				b.hist = map[string][]BurnCheck{}
			}
		}
	}
}

func (s *Server) burnStore() *burnjob.Store {
	s.burn.mu.Lock()
	defer s.burn.mu.Unlock()
	s.burnInit()
	return s.burn.store
}

// burnKey: a disk's results go by its serial number (its name without one)
func burnKey(name, serial string) string {
	if serial != "" {
		return serial
	}
	return "name:" + name
}

// burnAdd keeps c in the disk's results.
func (s *Server) burnAdd(c BurnCheck) {
	b := &s.burn
	b.mu.Lock()
	defer b.mu.Unlock()
	s.burnInit()
	k := burnKey(c.Disk, c.Serial)
	l := append([]BurnCheck{c}, b.hist[k]...)
	if len(l) > burnKeep {
		l = l[:burnKeep]
	}
	for i := burnCurvesKeep; i < len(l); i++ { // older ones: the numbers only
		if r := l[i].BurnIn; r != nil {
			cp := *r
			cp.Phases = slices.Clone(r.Phases)
			for j := range cp.Phases {
				cp.Phases[j].Samples, cp.Phases[j].Map = nil, nil
			}
			l[i].BurnIn = &cp
		}
	}
	b.hist[k] = l
	data, _ := json.Marshal(b.hist)
	if err := s.Sys.WriteFile(s.burnResultsPath(), data, 0o600); err != nil {
		s.Log.Printf("burn-in: saving the results: %v", err)
	}
}

// burning: a burn-in runs (or waits in the queue) on disk name.
func (s *Server) burning(name string) bool {
	s.burn.mu.Lock()
	defer s.burn.mu.Unlock()
	return s.burn.live[name] != nil
}

// burnBadges: the running burn-ins by disk name.
func (s *Server) burnBadges() map[string]BurnBadge {
	s.burn.mu.Lock()
	lives := maps.Clone(s.burn.live)
	s.burn.mu.Unlock()
	m := map[string]BurnBadge{}
	for n, l := range lives {
		st := l.Status(s.now())
		m[n] = BurnBadge{Queued: st.Queued, Percent: st.Percent, Phase: st.Phase}
	}
	return m
}

// burnSmart: the disk's error counters (smartctl -j -x), nil when smartctl does not see it.
func (s *Server) burnSmart(name string) *disktest.SmartCounts {
	disks, err := s.disks()
	if err != nil {
		return nil
	}
	args, ok := smartArgs(name, s.smartDevices(disks))
	if !ok {
		return nil
	}
	out, _ := s.Sys.Run("", "smartctl", append([]string{"-j", "-x"}, args...)...) // -x: a SAS disk's phy error counters too
	d, ok := smart.Parse([]byte(out))
	if !ok || d.Serial == "" {
		return nil
	}
	c := d.Counts()
	return &c
}

// burnRefusal: why disk d (of disks) cannot be zeroed now, nil when it can.
func (s *Server) burnRefusal(d Disk, disks []Disk) error {
	if s.burning(d.Name) {
		return conflict("a burn-in runs on %s", d.Name)
	}
	t := disktest.BurnTarget{Name: d.Name}
	if d.System {
		t.Boot = []string{"the keelNAS system"}
	}
	switch {
	case d.Pool != "" && (d.PoolState == "imported" || d.PoolState == ""):
		t.Pools = []string{d.Pool}
	case d.Pool != "":
		t.Foreign = "ZFS pool " + d.Pool + " (" + d.PoolState + ")"
	}
	names := make([]string, 0, len(disks))
	for _, x := range disks {
		names = append(names, x.Name)
	}
	if sd := s.SeedDisk(); sd != "" {
		names = append(names, sd)
	}
	burnjob.Gather(func(name string, args ...string) (string, error) { return s.Sys.Run("", name, args...) }, &t, names)
	if err := disktest.BurnRefusal(t, true); err != nil {
		return bad("%v", err)
	}
	return nil
}

// burnFind: the disk called name (the seed disk is not one) and all disks, with what is on
// them (checkedDisks: another pool's label shows there only).
func (s *Server) burnFind(name string) (Disk, []Disk, error) {
	disks, err := s.checkedDisks()
	if err != nil {
		return Disk{}, nil, err
	}
	for _, d := range disks {
		if d.Name == name {
			return d, disks, nil
		}
	}
	return Disk{}, nil, notFound("no disk %s", name)
}

func (s *Server) postBurnIn(r *http.Request) (any, error) {
	var q BurnRequest
	if err := decode(r, &q); err != nil {
		return nil, err
	}
	d, disks, err := s.burnFind(r.PathValue("name"))
	if err != nil {
		return nil, err
	}
	if err := disktest.BurnConfirm(d.Name, d.Serial, q.Confirm); err != nil {
		return nil, bad("%v", err)
	}
	if err := s.burnRefusal(d, disks); err != nil {
		return nil, err
	}
	streams := q.Streams
	if streams <= 0 {
		streams = disktest.DefaultBurnStreams(d.SSD)
	}
	if streams > 64 {
		return nil, bad("streams: at most 64")
	}
	sv := burnjob.NewSaved(burnKey(d.Name, d.Serial), d.Name, d.Serial, d.Model, d.Size, streams, burnBlock, false, s.now())
	if q.Format {
		if d.Serial == "" {
			return nil, bad("%s has no serial number: FORMAT UNIT follows a disk by it", d.Name)
		}
		st, err := burnFormat.Prepare(r.Context(), d.Name, d.Serial)
		if err != nil {
			return nil, bad("%v", err)
		}
		sv.Format = &st
	}
	if err := s.startBurn(d, sv); err != nil {
		return nil, err
	}
	if st := s.burnStatus(d.Name); st != nil {
		return st, nil
	}
	return burnjob.State{Disk: d.Name, Serial: d.Serial}, nil // ended already
}

// startBurn runs sv on disk d in the background.
func (s *Server) startBurn(d Disk, sv *burnjob.Saved) error {
	b := &s.burn
	b.mu.Lock()
	s.burnInit()
	if b.live[d.Name] != nil {
		b.mu.Unlock()
		return conflict("a burn-in runs on %s", d.Name)
	}
	l := burnjob.NewLive(d.Name, sv, s.now())
	ctx, cancel := context.WithCancel(context.Background())
	b.live[d.Name], b.stop[d.Name] = l, cancel
	store := b.store
	b.mu.Unlock()
	go func() {
		defer cancel()
		name := d.Name // the disk's name now: it comes back with another one after a format
		c := BurnCheck{Disk: d.Name, Model: d.Model, Serial: d.Serial, Started: sv.Started}
		res, err := burnjob.Run(ctx, burnjob.Env{Now: s.now, Smart: s.burnSmart, Burn: burnRun, Dev: burnDev, Save: store.Save,
			Interval: burnInterval, StateEvery: burnStateEvery, Format: burnFormat, Serial: s.burnSerial,
			Renamed: func(n string) {
				b.mu.Lock()
				if b.live[name] == l {
					delete(b.live, name)
					b.live[n], b.stop[n] = l, b.stop[name]
					delete(b.stop, name)
				}
				if b.was == nil {
					b.was = map[string]string{}
				}
				b.was[name] = n
				name = n
				b.mu.Unlock()
				s.hwForget()
			}}, d.Name, sv, l)
		if err != nil && ctx.Err() == nil {
			s.Log.Printf("burn-in: %s: %v", d.Name, err)
		}
		b.mu.Lock()
		c.Disk = name
		b.mu.Unlock()
		c.BurnIn, c.Finished = &res, s.now()
		c.Verdict = burnjob.Judge(res)
		store.Drop(sv.Key)
		// kept when it wrote anything: stopped or not, the disk's data is gone and what it showed counts
		if res.Wrote() {
			s.burnAdd(c)
		}
		b.mu.Lock()
		if b.live[name] == l {
			delete(b.live, name)
			delete(b.stop, name)
		}
		for k, v := range b.was {
			if v == name {
				delete(b.was, k)
			}
		}
		b.mu.Unlock()
		s.hwForget()
		s.Log.Printf("burn-in: %s (%s) ended: %s", d.Name, d.Serial, c.Verdict.Level)
	}()
	s.hwForget()
	return nil
}

// burnSerial: the serial number disk name says it has now ("" cannot tell)
func (s *Server) burnSerial(name string) string {
	out, err := s.Sys.Run("", "diskinfo", "-s", "/dev/"+name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// burnIdle is GET …/burnin when none runs: what the start dialog shows.
type burnIdle struct {
	Running bool   `json:"running"`
	Disk    string `json:"disk"`
	Serial  string `json:"serial,omitempty"`
	Size    int64  `json:"size"`
	// FormatOK: FORMAT UNIT can come first (a SAS disk); Resuming: a run of this disk was
	// saved before the service restarted and goes on in a moment
	FormatOK bool       `json:"format_ok,omitempty"`
	Resuming bool       `json:"resuming,omitempty"`
	Refused  string     `json:"refused,omitempty"`
	Contents string     `json:"contents,omitempty"`
	Parts    []struct{} `json:"parts"`
}

// burnStatus: the running burn-in of disk name, or nil.
// The name a disk had before its format finds its run too (getBurnIn checks that no other disk
// has that name now).
func (s *Server) burnStatus(name string) *burnjob.State {
	s.burn.mu.Lock()
	l := s.burn.live[name]
	if l == nil && s.burn.was[name] != "" {
		l = s.burn.live[s.burn.was[name]]
	}
	s.burn.mu.Unlock()
	if l == nil {
		return nil
	}
	st := l.Status(s.now())
	return &st
}

// burnPending: a saved run of the disk (by serial number, else name) waits to go on after a
// restart (BurnResume has not started it yet)
func (s *Server) burnPending(serial, name string) bool {
	for _, sv := range s.burnStore().All() {
		if (serial != "" && sv.Serial == serial) || (serial == "" && sv.Disk == name) {
			return true
		}
	}
	return false
}

// burnFormatting: the runs whose disk is formatting now (it has no daN): the hardware page shows
// them in place of the disk
func (s *Server) burnFormatting() []burnjob.State {
	s.burn.mu.Lock()
	lives := maps.Clone(s.burn.live)
	s.burn.mu.Unlock()
	var out []burnjob.State
	for _, l := range lives {
		if st := l.Status(s.now()); st.Phase == "format" {
			out = append(out, st)
		}
	}
	return out
}

func (s *Server) getBurnIn(r *http.Request) (any, error) {
	name := r.PathValue("name")
	st := s.burnStatus(name)
	if st != nil && st.Disk == name {
		return st, nil
	}
	d, disks, err := s.burnFind(name)
	// found by the name it had before its format: unless another disk has that name now
	if st != nil && (err != nil || d.Serial == "" || st.Serial == "" || d.Serial == st.Serial) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	out := burnIdle{Disk: d.Name, Serial: d.Serial, Size: d.Size, Contents: d.Content, Parts: []struct{}{}}
	if s.burnPending(d.Serial, d.Name) {
		out.Resuming = true // not "in use": the old run's own doing until it goes on
		return out, nil
	}
	if err := s.burnRefusal(d, disks); err != nil {
		out.Refused = err.Error()
	}
	if _, _, err := burnFormat.Check(r.Context(), d.Name); err == nil && d.Serial != "" {
		out.FormatOK = true
	}
	return out, nil
}

func (s *Server) deleteBurnIn(r *http.Request) (any, error) {
	name := r.PathValue("name")
	s.burn.mu.Lock()
	stop := s.burn.stop[name]
	s.burn.mu.Unlock()
	if stop == nil {
		return nil, notFound("no burn-in runs on %s", name)
	}
	stop()
	return map[string]string{"stopped": name}, nil
}

// getBurnChecks: the disk's results, newest first ([] none).
func (s *Server) getBurnChecks(r *http.Request) (any, error) {
	d, _, err := s.burnFind(r.PathValue("name"))
	if err != nil {
		return nil, err
	}
	s.burn.mu.Lock()
	defer s.burn.mu.Unlock()
	s.burnInit()
	l := slices.Clone(s.burn.hist[burnKey(d.Name, d.Serial)])
	if l == nil {
		l = []BurnCheck{}
	}
	return l, nil
}

// getBurnIns: every disk's newest burn-in, present or not, newest first (burnjob.Summary: the
// same list as keelOS's host gives, so that keel's comparison page shows both): the running ones
// live, Older the disk's earlier results.
func (s *Server) getBurnIns(r *http.Request) (any, error) {
	now := s.now()
	names, models := map[string]string{}, map[string]string{} // serial -> the disk's name now, its model
	if disks, err := s.disks(); err == nil {
		for _, d := range disks {
			if d.Serial != "" {
				names[d.Serial], models[d.Serial] = d.Name, d.Model
			}
		}
	}
	s.burn.mu.Lock()
	lives := maps.Clone(s.burn.live)
	s.burn.mu.Unlock()
	out := []burnjob.Summary{}
	running := map[string]int{} // key -> its index in out
	for _, l := range lives {
		st := l.Status(now)
		running[burnKey(st.Disk, st.Serial)] = len(out)
		out = append(out, burnjob.SummaryOfRunning(st, models[st.Serial], now))
	}
	s.burn.mu.Lock()
	defer s.burn.mu.Unlock()
	s.burnInit()
	for key, l := range s.burn.hist {
		if len(l) == 0 || l[0].BurnIn == nil {
			continue
		}
		if i, ok := running[key]; ok { // the running one is shown; all kept are older
			out[i].Older = len(l)
			if out[i].Model == "" {
				out[i].Model = l[0].Model
			}
			continue
		}
		c := l[0]
		x := burnjob.SummaryOf(c.Serial, c.Model, c.Disk, c.Started, c.Finished, c.Verdict, c.BurnIn)
		x.Disk, x.Older = names[c.Serial], len(l)-1
		if c.Serial == "" {
			x.Disk = c.Disk
		}
		out = append(out, x)
	}
	slices.SortStableFunc(out, func(a, b burnjob.Summary) int { return b.Started.Compare(a.Started) })
	return out, nil
}

// getBurnInsOf: the results of the disk with serial number {serial}, there or not, newest
// first ([] none).
func (s *Server) getBurnInsOf(r *http.Request) (any, error) {
	s.burn.mu.Lock()
	defer s.burn.mu.Unlock()
	s.burnInit()
	l := slices.Clone(s.burn.hist[r.PathValue("serial")])
	if l == nil {
		l = []BurnCheck{}
	}
	return l, nil
}

// BurnResume goes on with the burn-ins saved before keelnasd stopped: a run whose disk (by
// serial number, the same size) is there and may still be zeroed goes on where it was; one whose
// disk did not appear within burnResumeWait or is in use now is kept as a result, interrupted.
func (s *Server) BurnResume() {
	store := s.burnStore()
	l := store.All()
	deadline := time.Now().Add(burnResumeWait)
	for len(l) > 0 {
		disks, err := s.checkedDisks()
		if err != nil {
			s.Log.Printf("burn-in: resuming: %v", err)
		}
		var wait []burnjob.Saved
		for _, sv := range l {
			// formatting (FORMAT UNIT sent): the disk has no daN until it is done; the run waits for it
			if f := sv.Format; f != nil && !f.Done && !f.Issued.IsZero() {
				sv := sv
				d := Disk{Name: sv.Disk, Serial: sv.Serial, Model: sv.Model, Size: sv.Size}
				if err := s.startBurn(d, &sv); err == nil {
					s.Log.Printf("burn-in: %s (%s) goes on formatting after the restart", sv.Disk, sv.Serial)
					continue
				}
			}
			var d *Disk
			for i := range disks {
				if (sv.Serial != "" && disks[i].Serial == sv.Serial) || (sv.Serial == "" && disks[i].Name == sv.Disk) {
					d = &disks[i]
				}
			}
			if d == nil && time.Now().Before(deadline) {
				wait = append(wait, sv)
				continue
			}
			why := ""
			switch {
			case d == nil:
				why = "the disk is not there"
			case d.Size != sv.Size:
				why = fmt.Sprintf("the disk with that serial number is %d bytes now, was %d", d.Size, sv.Size)
			default:
				// resumed without asking: only a disk nobody wrote to since (burnjob.HeadWritten)
				if err := s.burnRefusal(*d, disks); err != nil {
					why = err.Error()
				} else if burnjob.HeadWritten(sv) {
					if err := burnHeadZero(burnDev(d.Name)); err != nil {
						why = err.Error()
					}
				}
			}
			if why == "" {
				sv := sv
				if err := s.startBurn(*d, &sv); err != nil {
					why = err.Error()
				} else {
					s.Log.Printf("burn-in: %s (%s) goes on after the restart (was %s)", d.Name, sv.Serial, sv.Disk)
					continue
				}
			}
			s.Log.Printf("burn-in: %s (%s) cannot go on after the restart: %s", sv.Disk, sv.Serial, why)
			r := burnjob.Interrupted(sv, why, burnInterval)
			s.burnAdd(BurnCheck{Disk: sv.Disk, Model: sv.Model, Serial: sv.Serial, Started: sv.Started, Finished: sv.Saved,
				Verdict: burnjob.Judge(r), BurnIn: &r})
			store.Drop(sv.Key)
		}
		l = wait
		if len(l) > 0 {
			time.Sleep(burnResumeEvery)
		}
	}
}
