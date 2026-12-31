package nas

import (
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"keelnas/internal/lanname"
	"keelnas/internal/sys"
)

// Server holds the state and does everything with it. One change at a time (mu).
type Server struct {
	Sys       sys.Sys
	StatePath string
	Version   string
	Log       *log.Logger
	// Heads reads the first bytes of disks (seed disk); nil = no seed lookup.
	Heads sys.HeadReader

	mu        sync.Mutex
	st        *State
	lastTime  time.Time
	lastErrs  []string
	lastMu    sync.Mutex
	startTime time.Time

	// Now is the clock (UTC); nil = time.Now. Tests set it.
	Now func() time.Time

	serial        int64  // of the last copy written to the pools
	pendingPasswd []byte // restored Samba passwords not imported yet

	jobs     jobs         // background jobs (jobs.go)
	bk       bkRuntime    // backup fetching (backuppull.go)
	mvl      moveListener // the port other keelNAS take data from (movesrc.go)
	view     viewRT       // the photo service for keelView (view.go)
	mv       mvRuntime    // moves from another keelNAS (movedst.go)
	sy       syRuntime    // keeping in sync from another keelNAS (syncdst.go)
	sv       svRuntime    // who keeps itself in sync from this one (syncsrc.go)
	mvsz     mvSizesRT    // the sizes of the snapshots moves read files from (movepicksrc.go)
	syncJobs bool         // tests: a job is finished when its POST answers
	noApply  bool         // real-ZFS tests: commit saves the state and applies nothing
	// guests: per share, the names that are only in a folder's list (folders.go), as the last
	// apply found them; under mu
	guests map[string][]string

	hwMu sync.Mutex // the hardware page's cached read (hardware.go)
	hw   *Hardware
	hwAt time.Time
	sdev smartDevs // smartctl's device for each disk (nvme.go)

	scrubs ScrubWatch         // the checks as they run and the past ones (scrubperf.go)
	names  *lanname.Responder // the names answered on the LAN (lannames.go)
	burn   burnRT             // the burn-ins (burnin.go)

	auditSeen map[string]time.Time // audit.go: the last minute's records, against repeats (the tick's)
	// audit.go, auditShape (the tick's): paths seen as folders, and whose permissions were changed
	auditFolders, auditACLs map[string]time.Time
	auditOwn                map[string]string // auditOwnChanged
	auditWas                map[string]string // audit.go: a renamed share's old name (lower case) -> its name now; under hmu

	hmu          sync.Mutex // the fields below
	restoredFrom string
	smart        map[string]SmartInfo
	lastSmart    time.Time
	snapFails    map[string]string
	alertSince   map[string]time.Time
	seed         *Seed                // the seed found at the start, nil = none
	seedDisk     string               // its disk, hidden from the API
	reg          *Registrar           // registration with keel, nil = no seed
	replaced     []replacedDisk       // disks being replaced: their labels go when ZFS lets them go (mirror.go)
	accessSeen   map[string]time.Time // access.go: who looked at whose access, for folding the records
	mixedSeen    map[string]mixedHit  // access.go: "different below" of a folder, for accessMixedTTL
}

// NewServer loads (or creates) state.json.
func NewServer(s sys.Sys, statePath, version string, lg *log.Logger) (*Server, error) {
	if lg == nil {
		lg = log.New(os.Stderr, "", log.LstdFlags)
	}
	st, created, err := LoadState(s, statePath)
	if err != nil {
		return nil, err
	}
	srv := &Server{Sys: s, StatePath: statePath, Version: version, Log: lg, st: st, startTime: time.Now(),
		smart: map[string]SmartInfo{}, snapFails: map[string]string{}, alertSince: map[string]time.Time{}}
	srv.scrubs.s = srv
	srv.names = lanname.New(lg, srv.lanIface)
	srv.names.SetNames(st.Names)
	if hr, ok := s.(sys.HeadReader); ok {
		srv.Heads = hr
	}
	if created {
		_, rerr := s.ReadFile(statePath)
		if err := SaveState(s, statePath, st); err != nil {
			return nil, err
		}
		if rerr == nil {
			lg.Printf("rewrote %s (older form, or it had no key)", statePath)
		} else {
			lg.Printf("created %s with a new key", statePath)
		}
	}
	return srv, nil
}

// State is a copy of the current state.
func (s *Server) State() *State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Clone()
}

func (s *Server) run(stdin, name string, args ...string) (string, error) {
	out, err := s.Sys.Run(stdin, name, args...)
	if err != nil {
		s.Log.Printf("command failed: %v", err)
	}
	return out, err
}

func (s *Server) hostname() string {
	out, err := s.Sys.Run("", "sysctl", "-n", "kern.hostname")
	if err != nil || strings.TrimSpace(out) == "" {
		return "keelnas"
	}
	h := strings.TrimSpace(out)
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	return strings.ToLower(h)
}

// Apply turns the current state into the system. Errors are logged, collected and returned;
// every step goes on after a failure.
func (s *Server) Apply() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyLocked()
}

func (s *Server) applyLocked() []string {
	st := s.st
	var errs []string
	fail := func(format string, a ...any) {
		m := fmt.Sprintf(format, a...)
		s.Log.Printf("apply: %s", m)
		errs = append(errs, m)
	}

	// 1. Pools: import by guid what is not imported yet.
	imported := s.importedPools()
	for _, p := range st.Pools {
		if _, ok := imported[p.GUID]; ok {
			continue
		}
		if err := s.importPool(p); err != nil {
			fail("pool %s: %v", p.Name, err)
		} else {
			s.Log.Printf("imported pool %s (guid %s)", p.Name, p.GUID)
		}
	}
	imported = s.importedPools()
	poolUp := map[string]bool{}
	for _, name := range imported {
		poolUp[name] = true
	}

	// 2. Group and users.
	if _, err := s.Sys.Run("", "pw", "groupshow", Group); err != nil {
		if _, err := s.run("", "pw", "groupadd", "-n", Group, "-g", strconv.Itoa(GroupID)); err != nil {
			fail("group %s: %v", Group, err)
		}
	}
	pw, err := s.pwUsers()
	if err != nil {
		fail("users: %v", err)
	} else {
		want := map[string]bool{}
		for _, u := range st.Users {
			want[u.Name] = true
			if err := s.ensureUser(u, "", pw); err != nil {
				fail("user %s: %v", u.Name, err)
			}
		}
		if st.Directory != nil {
			for _, u := range st.Directory.Users {
				if u.Problem == "" {
					want[u.Name] = true
				}
			}
		}
		// keelAuth's users and groups (directory.go)
		s.applyDirectory(st, pw, fail)
		// A keelNAS user (our group, our uid range) that is no longer in the state goes.
		for _, u := range pw {
			if u.GID == GroupID && u.UID >= FirstUID && !want[u.Name] {
				if _, err := s.run("", "pw", "userdel", "-n", u.Name); err != nil {
					fail("remove user %s: %v", u.Name, err)
				}
			}
		}
	}

	// 3. Datasets and zvols; where each share is.
	ds, dsErr := s.listDatasets()
	if dsErr != nil {
		fail("datasets: %v", dsErr)
	}
	places := map[string]string{}
	for _, sh := range st.Shares {
		if pool := PoolOf(sh.Dataset); !poolUp[pool] {
			fail("share %s: pool %s is not imported", sh.Name, pool)
			continue
		}
		path, err := s.ensureShare(st, sh, ds)
		if err != nil {
			fail("share %s: %v", sh.Name, err)
			continue
		}
		places[sh.Name] = path
	}
	guests := s.guests
	for _, l := range st.LUNs {
		if !poolUp[l.Pool] {
			fail("lun %s: pool %s is not imported", l.Name, l.Pool)
			continue
		}
		if err := s.ensureLUN(l, ds); err != nil {
			fail("lun %s: %v", l.Name, err)
		}
	}
	for _, v := range st.KeelVols {
		if !poolUp[v.Pool] {
			fail("keel volume %s: pool %s is not imported", v.Name, v.Pool)
			continue
		}
		if err := s.ensureKeelVol(st, v, ds); err != nil {
			fail("keel volume %s: %v", v.Name, err)
		}
	}

	// 4. Configuration files.
	if _, err := s.Sys.Run("", "install", "-d", "-m", "0700", SambaDir); err != nil {
		fail("%s: %v", SambaDir, err)
	}
	smbChanged := false
	if dsErr == nil { // without the datasets every share would look unmounted: keep the old file
		// syslogd first, so that a share's first access records have somewhere to go
		if err := s.ensureAuditSyslog(st); err != nil {
			fail("access records: %v", err)
		}
		if smbChanged, err = s.writeIfChanged(SmbConf, SmbConfig(st, places, guests), 0o644); err != nil {
			fail("%s: %v", SmbConf, err)
		}
	}
	ctlChanged, err := s.writeIfChanged(CtlConf, CtlConfig(st, s.hostname())+ctlKeel(st, st.KeelVols, s.dataAddr()), 0o600)
	if err != nil {
		fail("%s: %v", CtlConf, err)
	}
	s.applyGroupMap(st, fail) // needs smb4.conf (where Samba's databases are)
	// Restored passwords go in once the users and smb4.conf exist.
	if err := s.importPasswords(); err != nil {
		fail("restore the Samba passwords: %v", err)
	}
	s.sambaFullNames(st)

	// 5. Services: start what is not running, reload what has a new configuration.
	s.names.SetNames(st.Names) // a restored or handed-over state may bring other names (lannames.go)
	if err := s.samba(smbChanged); err != nil {
		fail("smbd: %v", err)
	}
	if err := s.ctld(ctlChanged); err != nil {
		fail("ctld: %v", err)
	}

	// 6. The copy of the state in every data pool.
	s.copyToPools(poolUp)

	s.lastMu.Lock()
	s.lastTime = time.Now().UTC()
	s.lastErrs = append([]string{}, errs...)
	s.lastMu.Unlock()
	if errs == nil {
		errs = []string{}
	}
	return errs
}

// importedPools: guid -> name.
func (s *Server) importedPools() map[string]string {
	m := map[string]string{}
	out, err := s.Sys.Run("", "zpool", "list", "-H", "-p", "-o", "guid,name")
	if err != nil {
		return m
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 {
			m[f[0]] = f[1]
		}
	}
	return m
}

func (s *Server) importPool(p Pool) error {
	// Quietly first: after a new boot environment or a restore the pool was last used by
	// another host id, the import fails, and that is expected; then take it anyway.
	args := []string{p.GUID, p.Name}
	if p.Altroot != "" {
		// a pool that was imported from the disks (foreign.go): its datasets below its altroot
		args = append([]string{"-R", p.Altroot}, args...)
	}
	if _, err := s.Sys.Run("", "zpool", append([]string{"import"}, args...)...); err == nil {
		return nil
	}
	_, err := s.run("", "zpool", append([]string{"import", "-f"}, args...)...)
	if err == nil {
		s.Log.Printf("pool %s was last used by another host id: imported with -f", p.Name)
	}
	return err
}

func (s *Server) pwUsers() (map[string]PwUser, error) {
	out, err := s.Sys.Run("", "pw", "usershow", "-a")
	if err != nil {
		return nil, err
	}
	return ParsePwUsers(out), nil
}

// ensureUser makes the system account of a user, or puts its group and its full name (docs/14)
// right; full "" = the account name.
func (s *Server) ensureUser(u User, full string, pw map[string]PwUser) error {
	if full == "" {
		full = u.Name
	}
	have, ok := pw[u.Name]
	if !ok {
		_, err := s.run("", "pw", "useradd", "-n", u.Name, "-u", strconv.Itoa(u.UID), "-g", Group,
			"-c", full, "-d", "/nonexistent", "-s", "/usr/sbin/nologin", "-w", "no")
		return err
	}
	if have.UID != u.UID {
		return fmt.Errorf("the system has %s with uid %d, the state says %d", u.Name, have.UID, u.UID)
	}
	if have.GID != GroupID {
		if _, err := s.run("", "pw", "usermod", "-n", u.Name, "-g", Group); err != nil {
			return err
		}
	}
	if have.Gecos != full {
		// a name pw does not take must not stop the rest: the account keeps its old full name
		if _, err := s.run("", "pw", "usermod", "-n", u.Name, "-c", full); err != nil {
			s.Log.Printf("full name of %s: %v", u.Name, err)
		}
	}
	return nil
}

func (s *Server) datasets() map[string]Dataset {
	ds, _ := s.listDatasets()
	return ds
}

func (s *Server) listDatasets() (map[string]Dataset, error) {
	out, err := s.Sys.Run("", "zfs", "list", "-H", "-p", "-t", "filesystem,volume", "-o", "name,type,used,mountpoint")
	if err != nil {
		return map[string]Dataset{}, err
	}
	return ParseDatasets(out), nil
}

// ensureParent makes <pool>/shares or <pool>/luns: not mounted, only a parent.
func (s *Server) ensureParent(name string, ds map[string]Dataset) error {
	if _, ok := ds[name]; ok {
		return nil
	}
	_, err := s.run("", "zfs", "create", "-o", "canmount=off", "-o", "mountpoint=none", name)
	if err == nil {
		ds[name] = Dataset{Name: name, Type: "filesystem"}
	}
	return err
}

// ensureShare checks a share's dataset and returns where it is mounted. A dataset of ours is
// made again if it is <pool>/shares/<x> and missing; the root directory of every share gets
// the share's owner and ACL (shareRoot): below it a dataset keelNAS did not make is never changed.
func (s *Server) ensureShare(st *State, sh Share, ds map[string]Dataset) (string, error) {
	name := sh.Dataset
	d, ok := ds[name]
	if !st.Ours(name) {
		switch {
		case !ok:
			return "", fmt.Errorf("dataset %s is missing", name)
		case !strings.HasPrefix(d.Mountpoint, "/"):
			return "", fmt.Errorf("dataset %s is not mounted (mountpoint %s)", name, d.Mountpoint)
		}
		return d.Mountpoint, s.shareRoot(st, sh, name, d.Mountpoint, false)
	}
	path := d.Mountpoint
	if !ok {
		pool := PoolOf(name)
		parent, last := name[:strings.LastIndexByte(name, '/')], name[strings.LastIndexByte(name, '/')+1:]
		if parent != pool+"/shares" {
			return "", fmt.Errorf("dataset %s is missing", name)
		}
		if err := s.ensureParent(parent, ds); err != nil {
			return "", err
		}
		// zfs takes the mountpoint without the pool's altroot and lists it with it
		path = SharePath(last)
		if p := st.Pool(pool); p != nil && p.Altroot != "" {
			path = p.Altroot + path
		}
		if _, err := s.run("", "zfs", "create", "-o", "mountpoint="+SharePath(last), name); err != nil {
			return "", err
		}
		ds[name] = Dataset{Name: name, Type: "filesystem", Mountpoint: path}
	}
	if !strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("dataset %s is not mounted (mountpoint %s)", name, path)
	}
	return path, s.shareRoot(st, sh, name, path, true)
}

// shareRoot keeps a share's root directory as it must be: owned by root (or a user) in our group
// (ours only: a dataset keelNAS did not make got its owner from the owner change, jobs.go), the
// dataset passing ACLs through (chmod keeps them, new files inherit them) and the ACL of
// ShareACL on it. Only what differs is changed: a chown or setfacl changes the directory's ctime,
// and that is a write that would make every hourly snapshot look necessary.
func (s *Server) shareRoot(st *State, sh Share, name, path string, ours bool) error {
	out, _ := s.Sys.Run("", "stat", "-f", "%Su:%Sg", path)
	if ours && !strings.HasSuffix(strings.TrimSpace(out), ":"+Group) {
		if _, err := s.run("", "chown", "root:"+Group, path); err != nil {
			return err
		}
	}
	out, _ = s.Sys.Run("", "zfs", "get", "-H", "-o", "value", "aclmode,aclinherit", name)
	if !slices.Equal(strings.Fields(out), []string{"passthrough", "passthrough"}) {
		if _, err := s.run("", "zfs", "set", "aclmode=passthrough", "aclinherit=passthrough", name); err != nil {
			return err
		}
	}
	// who is only in the list of a folder of the share passes the root too
	guests := s.folderGuests(st, sh, path)
	if s.guests == nil {
		s.guests = map[string][]string{}
	}
	s.guests[sh.Name] = guests
	want := ShareACL(st, sh, guests)
	out, _ = s.Sys.Run("", "getfacl", "-q", path)
	have := strings.Fields(out)
	if slices.Equal(have, want) {
		return nil
	}
	return s.setACL([]string{path}, len(have), want)
}

func (s *Server) ensureLUN(l LUN, ds map[string]Dataset) error {
	if err := s.ensureParent(l.Pool+"/luns", ds); err != nil {
		return err
	}
	name := LUNDataset(l)
	if _, ok := ds[name]; !ok {
		if _, err := s.run("", "zfs", "create", "-V", strconv.Itoa(l.SizeGiB)+"G", "-o", "volmode=dev", name); err != nil {
			return err
		}
		ds[name] = Dataset{Name: name, Type: "volume"}
	}
	return s.ensureZvolNode(name)
}

// ZvolDefaultDev makes "dev" the kernel's default volmode (vfs.zfs.vol.mode=2; FreeBSD's is
// geom). keelNAS only ever hands zvols to CTL, which wants the plain device. With the geom
// default a zvol made with -o volmode=dev first gets its GEOM node (the property lands a
// transaction group after the create), and the switch to dev then fails without a word:
// the GEOM node's /dev entry is removed later, so the new one meets its own name
// (.240, 2026-11-25: 0 of 6 zvols got a node; with the default at dev 6 of 6. keelOS
// docs/09 "zvol 没有 /dev/zvol 节点"). Called before any pool is imported.
func (s *Server) ZvolDefaultDev() {
	if _, err := s.Sys.Run("", "sysctl", "vfs.zfs.vol.mode=2"); err != nil {
		s.Log.Printf("zvol default mode: %v", err)
	}
}

// ensureZvolNode: the zvol has its /dev/zvol node, else volmode=dev is set once more, which
// makes it (the repair for a zvol caught by the switch described at ZvolDefaultDev).
func (s *Server) ensureZvolNode(name string) error {
	node := "/dev/zvol/" + name
	if _, err := s.Sys.Run("", "test", "-c", node); err == nil {
		return nil
	}
	s.Log.Printf("%s is missing: setting volmode=dev again", node)
	if _, err := s.run("", "zfs", "set", "volmode=dev", name); err != nil {
		return err
	}
	var err error
	for i := 0; i < 20; i++ { // the node is made by a kernel task after the command returns
		if _, err = s.Sys.Run("", "test", "-c", node); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("%s: no device node for the zvol", node)
}

// writeIfChanged writes a generated file and reports whether its content changed.
func (s *Server) writeIfChanged(path, content string, perm os.FileMode) (bool, error) {
	old, err := s.Sys.ReadFile(path)
	if err == nil && string(old) == content {
		return false, nil
	}
	if err := s.Sys.WriteFile(path, []byte(content), perm); err != nil {
		return false, err
	}
	s.Log.Printf("wrote %s", path)
	return true, nil
}

func (s *Server) running(proc string) bool {
	_, err := s.Sys.Run("", "pgrep", "-x", proc)
	return err == nil
}

// samba runs smbd directly: the port's rc script started with onestart also starts nmbd and
// winbindd, which a standalone server with NetBIOS off does not need.
func (s *Server) samba(changed bool) error {
	if s.running("smbd") {
		if changed {
			_, err := s.run("", "smbcontrol", "smbd", "reload-config")
			return err
		}
		return nil
	}
	// What the port's rc script prepares: the pid directory and fdescfs under it.
	if _, err := s.run("", "install", "-d", "-m", "0755", "/var/run/samba4/fd"); err != nil {
		return err
	}
	if out, _ := s.Sys.Run("", "mount", "-p", "-t", "fdescfs"); !strings.Contains(out, "/var/run/samba4/fd") {
		if _, err := s.run("", "mount", "-t", "fdescfs", "-o", "nodup", "fdesc", "/var/run/samba4/fd"); err != nil {
			return err
		}
	}
	_, err := s.run("", "/usr/local/sbin/smbd", "--daemon", "--configfile="+SmbConf)
	if err == nil {
		s.Log.Printf("started smbd")
	}
	return err
}

func (s *Server) ctld(changed bool) error {
	if s.running("ctld") {
		if changed {
			_, err := s.run("", "service", "ctld", "onereload")
			return err
		}
		return nil
	}
	_, err := s.run("", "service", "ctld", "onestart")
	if err == nil {
		s.Log.Printf("started ctld")
	}
	return err
}

// commit saves a new state and applies it. Called with mu held.
func (s *Server) commit(st *State) ([]string, error) {
	if err := SaveState(s.Sys, s.StatePath, st); err != nil {
		return nil, err
	}
	s.st = st
	if s.noApply {
		return nil, nil
	}
	return s.applyLocked(), nil
}

// LastApply is the time and errors of the last apply.
func (s *Server) LastApply() (time.Time, []string) {
	s.lastMu.Lock()
	defer s.lastMu.Unlock()
	return s.lastTime, append([]string{}, s.lastErrs...)
}

var errNotFound = errors.New("not found")
