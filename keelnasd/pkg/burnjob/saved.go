package burnjob

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"keelnas/pkg/disktest"
	"keelnas/pkg/scsifmt"
)

// Saving a running burn-in so that it goes on after the service restarts or the system reboots:
// written when a phase starts or ends and every Env.StateEvery while it runs; the places in it
// count only I/O that finished (a write phase's after a flush of the disk's cache), so going on
// from them redoes at most Env.StateEvery of work. Gone when the run ends (done, stopped, the
// disk dropped).

// stateSamples: samples per phase a saved state keeps
const stateSamples = 1000

// Saved is one running burn-in as saved.
type Saved struct {
	Key      string                `json:"key"`
	Disk     string                `json:"disk"` // its name then (it may have another after a reboot)
	Serial   string                `json:"serial,omitempty"`
	Model    string                `json:"model,omitempty"`
	Size     int64                 `json:"size"`
	Streams  int                   `json:"streams"`
	Block    int                   `json:"block"`
	AllowUSB bool                  `json:"allow_usb,omitempty"`
	Started  time.Time             `json:"started"`
	Saved    time.Time             `json:"saved"`
	Before   *disktest.SmartCounts `json:"smart_before,omitempty"`
	// Done: the phases that ended; Cur: the running one's places (nil: none runs, the next one
	// starts from the beginning), CurSamples its samples
	Done       []disktest.BurnPhase  `json:"done,omitempty"`
	Cur        *disktest.BurnState   `json:"cur,omitempty"`
	CurSamples []disktest.BurnSample `json:"cur_samples,omitempty"`
	Resumes    []disktest.BurnResume `json:"resumes,omitempty"`
	QueueS     float64               `json:"queue_s,omitempty"` // seconds in the queue so far
	// Format: the run starts with FORMAT UNIT (pkg/scsifmt; nil: it does not), where it is
	Format *scsifmt.State `json:"format,omitempty"`
	// BeforeFormat: the error counters before the format (for information)
	BeforeFormat *disktest.SmartCounts `json:"smart_before_format,omitempty"`
}

// Store is the file of the running burn-ins, by Saved.Key. Path is asked every time (the
// tests move it).
type Store struct {
	Path func() string
	mu   sync.Mutex
	m    map[string]Saved // nil: not read yet
}

func (s *Store) load() {
	if s.m != nil {
		return
	}
	s.m = map[string]Saved{}
	if b, err := os.ReadFile(s.Path()); err == nil {
		if err := json.Unmarshal(b, &s.m); err != nil {
			log.Printf("burn-in: %s: %v", s.Path(), err)
			s.m = map[string]Saved{}
		}
	}
}

func (s *Store) write() {
	f := s.Path()
	if len(s.m) == 0 {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			log.Printf("burn-in: %v", err)
		}
		return
	}
	b, _ := json.Marshal(s.m)
	err := os.MkdirAll(filepath.Dir(f), 0o700)
	if err == nil {
		if err = os.WriteFile(f+".new", b, 0o644); err == nil {
			err = os.Rename(f+".new", f)
		}
	}
	if err != nil {
		log.Printf("burn-in: saving the running state: %v", err)
	}
}

// All: the saved runs.
func (s *Store) All() []Saved {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	l := make([]Saved, 0, len(s.m))
	for _, sv := range s.m {
		l = append(l, sv)
	}
	return l
}

// Save keeps sv (saved now) in the file, its running phase's samples thinned.
func (s *Store) Save(sv Saved, now time.Time) {
	sv.Saved = now
	sv.CurSamples = disktest.ThinSamples(sv.CurSamples, stateSamples)
	s.Put(sv)
}

// Put keeps sv as it is.
func (s *Store) Put(sv Saved) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.m[sv.Key] = sv
	s.write()
}

// Drop takes key out of the file.
func (s *Store) Drop(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	if _, ok := s.m[key]; ok {
		delete(s.m, key)
		s.write()
	}
}

// Forget drops what was read: the next call reads the file again (a new process does).
func (s *Store) Forget() {
	s.mu.Lock()
	s.m = nil
	s.mu.Unlock()
}
