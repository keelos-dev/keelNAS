package nas

// Moving data between two keelNAS (docs/09), the source side: tokens "让另一台 keelNAS 来取"
// and the HTTPS port for them (default 8443, on the LAN). It listens only while there is a
// token; a request needs "Authorization: Bearer <token>", and the only calls are the ones in
// srcRoutes. Everything but making and deleting the token's own keelmove- snapshots is
// read-only. The streams are plain `zfs send` (-c for compressed datasets): no extra
// compression on the LAN.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	MovePrefix      = "keelmove-"    // the snapshots a move makes on its source
	moveHoldTag     = "keelmove"     // zfs hold tag on them
	MoveOwnerProp   = "keelnas:move" // on each of them: the id of the token that made it
	DefaultMovePort = 8443
	moveCertFile    = "move-tls.pem" // next to state.json, system disk only
)

// MoveToken is one token another keelNAS uses to take this one's data. Only the sha256 of
// the secret is kept; the whole line is shown once, when it is made.
type MoveToken struct {
	ID      string `json:"id"`
	Hash    string `json:"hash"`
	Host    string `json:"host"`            // what the line says (where the other keelNAS connects)
	Allow   string `json:"allow,omitempty"` // the only client address let in; "" = any
	Created string `json:"created"`
}

func (st *State) movePort() int {
	if st.MovePort > 0 {
		return st.MovePort
	}
	return DefaultMovePort
}

// ---- the certificate ----

// moveCert is the port's self-signed certificate (made the first time) and its sha256, the pin
// in the token line.
func (s *Server) moveCert() (tls.Certificate, string, error) {
	p := filepath.Join(filepath.Dir(s.StatePath), moveCertFile)
	b, err := s.Sys.ReadFile(p)
	if err != nil {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return tls.Certificate{}, "", err
		}
		now := time.Now()
		tmpl := x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: backupSNI},
			DNSNames: []string{backupSNI}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(30, 0, 0),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
		if err != nil {
			return tls.Certificate{}, "", err
		}
		kb, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return tls.Certificate{}, "", err
		}
		b = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})...)
		if err := s.Sys.WriteFile(p, b, 0o600); err != nil {
			return tls.Certificate{}, "", err
		}
		s.Log.Printf("move: made the port's certificate %s", p)
	}
	c, err := tls.X509KeyPair(b, b)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("%s: %v", p, err)
	}
	sum := sha256.Sum256(c.Certificate[0])
	return c, hex.EncodeToString(sum[:]), nil
}

// ---- the listener: only while there is a token ----

type moveListener struct {
	mu   sync.Mutex
	ln   net.Listener
	srv  *http.Server
	addr string // tests: where to listen instead of :<port>
}

// moveListen starts or stops the port as the tokens say (after every change, at the start,
// and every minute from Tick, so a failed listen is tried again).
func (s *Server) moveListen() {
	st := s.State()
	want := len(st.MoveTokens) > 0
	s.mvl.mu.Lock()
	defer s.mvl.mu.Unlock()
	if want == (s.mvl.ln != nil) {
		return
	}
	if !want {
		s.mvl.srv.Close()
		s.mvl.ln, s.mvl.srv = nil, nil
		s.Log.Printf("move: no token left, the port is closed")
		return
	}
	cert, _, err := s.moveCert()
	if err != nil {
		s.Log.Printf("move: certificate: %v", err)
		return
	}
	addr := s.mvl.addr
	if addr == "" {
		addr = ":" + strconv.Itoa(st.movePort())
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.Log.Printf("move: listen %s: %v", addr, err)
		return
	}
	srv := &http.Server{Handler: s.moveSourceHandler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: s.Log}
	go srv.Serve(tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}))
	s.mvl.ln, s.mvl.srv = ln, srv
	s.Log.Printf("move: listening on %s (token required)", ln.Addr())
}

// moveListening is the port's address, "" = not listening.
func (s *Server) moveListening() string {
	s.mvl.mu.Lock()
	defer s.mvl.mu.Unlock()
	if s.mvl.ln == nil {
		return ""
	}
	return s.mvl.ln.Addr().String()
}

// ---- the calls ----

// srcRoute is one call of the port: json answers with a value, stream writes the body itself.
type srcRoute struct {
	pattern string
	json    func(r *http.Request, tok MoveToken) (any, error)
	stream  func(w http.ResponseWriter, r *http.Request, tok MoveToken) error
}

// srcRoutes: mode 1 and mode 2 (docs/09 §3.3; mode 2 in movepicksrc.go).
func (s *Server) srcRoutes() []srcRoute {
	return []srcRoute{
		{pattern: "GET /backup/v1/info", json: s.srcInfo},
		{pattern: "POST /backup/v1/snapshot", json: s.srcSnapshot},
		{pattern: "DELETE /backup/v1/snapshot", json: s.srcDeleteSnapshot},
		{pattern: "POST /backup/v1/estimate", json: s.srcEstimate},
		{pattern: "GET /backup/v1/send", stream: s.srcSend},
		{pattern: "GET /backup/v1/tree", json: s.srcTree},
		{pattern: "GET /backup/v1/list", stream: s.srcList},
		{pattern: "GET /backup/v1/tar", stream: s.srcTar},
		{pattern: "POST /backup/v1/tar", stream: s.srcTar},
		{pattern: "GET /backup/v1/changes", json: s.srcChanges},
		{pattern: "POST /backup/v1/changes", json: s.srcChanges},
		{pattern: "GET /backup/v1/movesnaps", json: s.srcMoveSnaps},
		{pattern: "GET /backup/v1/snaps", json: s.srcSnaps},   // keeping in sync (syncsrc.go, docs/18)
		{pattern: "GET /backup/v1/behind", json: s.srcBehind}, // the same
		{pattern: "POST /backup/v1/done", json: s.srcDone},    // the same
	}
}

// GET /backup/v1/movesnaps[?task=T] → {used, snapshots:[{dataset, snap, task, used}]}: the
// keelmove- snapshots this token made (of task T), and what they hold here (docs/09 §6.3).
// used is the sum of each snapshot's own used: blocks two of them share (during a rerun) are
// in neither.
func (s *Server) srcMoveSnaps(r *http.Request, tok MoveToken) (any, error) {
	task := r.URL.Query().Get("task")
	if task != "" && !taskIDRE.MatchString(task) {
		return nil, bad("task: 1 to 16 of a-z, 0-9")
	}
	out, err := s.Sys.Run("", "zfs", "list", "-H", "-p", "-t", "snapshot", "-o", "name,used,"+MoveOwnerProp)
	if err != nil {
		return nil, err
	}
	type snap struct {
		Dataset string `json:"dataset"`
		Snap    string `json:"snap"`
		Task    string `json:"task"`
		Used    int64  `json:"used"`
	}
	res := struct {
		Used      int64  `json:"used"`
		Snapshots []snap `json:"snapshots"`
	}{Snapshots: []snap{}}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 3 || f[2] != tok.ID {
			continue
		}
		ds, name, ok := strings.Cut(f[0], "@")
		rest, isMove := strings.CutPrefix(name, MovePrefix)
		if !ok || !isMove {
			continue
		}
		tk, _, _ := strings.Cut(rest, "-")
		if task != "" && tk != task {
			continue
		}
		u, _ := strconv.ParseInt(f[1], 10, 64)
		res.Snapshots = append(res.Snapshots, snap{ds, name, tk, u})
		res.Used += u
	}
	return res, nil
}

func (s *Server) moveSourceHandler() http.Handler {
	m := http.NewServeMux()
	unauth := func(w http.ResponseWriter) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "a valid token is required"})
	}
	for _, rt := range s.srcRoutes() {
		m.HandleFunc(rt.pattern, func(w http.ResponseWriter, r *http.Request) {
			tok, ok := s.srcAuth(r)
			if !ok {
				unauth(w)
				return
			}
			if rt.stream != nil {
				if err := rt.stream(w, r, tok); err != nil {
					s.Log.Printf("move %s: %v", r.URL.RequestURI(), err)
					writeErr(w, err)
				}
				return
			}
			v, err := rt.json(r, tok)
			if err != nil {
				if r.Method != http.MethodGet {
					s.Log.Printf("move %s %s: %v", r.Method, r.URL.Path, err)
				}
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, v)
		})
	}
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.srcAuth(r); !ok {
			unauth(w)
			return
		}
		writeErr(w, notFound("no such call: %s %s", r.Method, r.URL.Path))
	})
	return m
}

func tokenHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// srcAuth finds the request's token (and checks its address).
func (s *Server) srcAuth(r *http.Request) (MoveToken, bool) {
	sec, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || sec == "" {
		return MoveToken{}, false
	}
	h := []byte(tokenHash(sec))
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	for _, t := range s.State().MoveTokens {
		if subtle.ConstantTimeCompare(h, []byte(t.Hash)) == 1 {
			if t.Allow != "" && !net.ParseIP(t.Allow).Equal(net.ParseIP(ip)) {
				return MoveToken{}, false
			}
			return t, true
		}
	}
	return MoveToken{}, false
}

// mvInfo is GET /backup/v1/info: what the target needs to plan a move (docs/09 §4.1).
type mvInfo struct {
	Kind      string    `json:"kind"` // keelnas
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	Stream    string    `json:"stream"` // zfs
	Pools     []mvPool  `json:"pools"`
	Datasets  []mvDS    `json:"datasets"`
	Shares    []Share   `json:"shares"`
	LUNs      []mvLUN   `json:"luns"`
	Users     []mvUser  `json:"users"`
	Groups    []mvGroup `json:"groups"`
	Retention Retention `json:"retention"`
	// Sync: this keelNAS can be kept in sync from (send -I, snaps, behind, done: syncsrc.go);
	// Names, AuditKeepDays: more of its settings, for the copy a sync keeps (docs/18 §3.5)
	Sync          int      `json:"sync,omitempty"`
	Names         []string `json:"names,omitempty"`
	AuditKeepDays *int     `json:"audit_keep_days,omitempty"`
}

type mvPool struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Free int64  `json:"free"`
}

type mvDS struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"` // filesystem, volume
	Used       int64    `json:"used"`
	Compressed bool     `json:"compressed"` // sent with -c
	Ours       bool     `json:"ours"`
	Share      string   `json:"share,omitempty"` // its share's name
	LUN        string   `json:"lun,omitempty"`   // its iSCSI LUN's name
	Snapshots  []mvSnap `json:"snapshots"`       // oldest first; keelmove- ones are left out
}

type mvSnap struct {
	Name  string `json:"name"`
	Time  string `json:"time"`
	Class string `json:"class"` // hourly, daily, weekly, manual (keelnas:class; "manual" when unset)
	Used  int64  `json:"used"`
}

type mvLUN struct {
	LUN
	IQN     string `json:"iqn"`
	Dataset string `json:"dataset"`
}

type mvUser struct {
	Name string `json:"name"`
	UID  int    `json:"uid"`
	Kind string `json:"kind"` // local, keelauth
}

type mvGroup struct {
	Name string `json:"name"`
	GID  int    `json:"gid"`
	Kind string `json:"kind"` // local, keelauth
}

// moveable: not a pool's root (keelNAS's own files), not a container (<pool>/shares, /luns,
// /keel), not the encrypted backup copies.
func moveable(pool, name string) bool {
	if name == pool || !strings.HasPrefix(name, pool+"/") {
		return false
	}
	switch strings.TrimPrefix(name, pool+"/") {
	case "shares", "luns", "keel":
		return false
	}
	return name != pool+"/"+BackupDS && !strings.HasPrefix(name, pool+"/"+BackupDS+"/")
}

// srcDatasets lists the datasets another keelNAS may take, with their snapshots.
func (s *Server) srcDatasets(st *State) ([]mvDS, error) {
	out, err := s.Sys.Run("", "zfs", "list", "-H", "-p", "-t", "filesystem,volume", "-o", "name,type,used,compression")
	if err != nil {
		return nil, err
	}
	luns := map[string]string{}
	for _, l := range st.LUNs {
		luns[LUNDataset(l)] = l.Name
	}
	res := []mvDS{}
	idx := map[string]int{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 4 || st.Pool(PoolOf(f[0])) == nil || !moveable(PoolOf(f[0]), f[0]) {
			continue
		}
		used, _ := strconv.ParseInt(f[2], 10, 64)
		d := mvDS{Name: f[0], Type: f[1], Used: used, Compressed: f[3] != "off" && f[3] != "-", Ours: st.Ours(f[0]), LUN: luns[f[0]], Snapshots: []mvSnap{}}
		if sh := st.ShareOf(f[0]); sh != nil {
			d.Share = sh.Name
		}
		idx[d.Name] = len(res)
		res = append(res, d)
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Name < res[j].Name })
	for i := range res {
		idx[res[i].Name] = i
	}
	so, err := s.Sys.Run("", "zfs", "list", "-H", "-p", "-t", "snapshot", "-o", "name,creation,used,"+ClassProp)
	if err != nil {
		return nil, err
	}
	type ts struct {
		s mvSnap
		t int64
	}
	snaps := map[string][]ts{}
	for _, line := range strings.Split(so, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 4 {
			continue
		}
		ds, name, ok := strings.Cut(f[0], "@")
		if _, known := idx[ds]; !ok || !known || strings.HasPrefix(name, MovePrefix) {
			continue
		}
		c, _ := strconv.ParseInt(f[1], 10, 64)
		u, _ := strconv.ParseInt(f[2], 10, 64)
		class := f[3]
		if class == "-" || class == "" {
			class = "manual"
		}
		snaps[ds] = append(snaps[ds], ts{mvSnap{name, time.Unix(c, 0).UTC().Format(time.RFC3339), class, u}, c})
	}
	for ds, l := range snaps {
		sort.SliceStable(l, func(i, j int) bool { return l[i].t < l[j].t })
		for _, x := range l {
			res[idx[ds]].Snapshots = append(res[idx[ds]].Snapshots, x.s)
		}
	}
	return res, nil
}

func (s *Server) srcInfo(r *http.Request, _ MoveToken) (any, error) {
	st := s.State()
	ds, err := s.srcDatasets(st)
	if err != nil {
		return nil, err
	}
	h := s.hostname()
	in := mvInfo{Kind: "keelnas", Name: h, Version: s.Version, Stream: "zfs", Datasets: ds,
		Sync: 1, Names: st.Names, AuditKeepDays: st.AuditKeepDays,
		Shares: st.Shares, LUNs: []mvLUN{}, Pools: []mvPool{}, Retention: st.Snapshots,
		Groups: []mvGroup{{Name: Group, GID: GroupID, Kind: "local"}}, Users: []mvUser{}}
	if out, err := s.Sys.Run("", "zpool", "list", "-H", "-p", "-o", "name,size,free"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) == 3 && st.Pool(f[0]) != nil {
				a, _ := strconv.ParseInt(f[1], 10, 64)
				b, _ := strconv.ParseInt(f[2], 10, 64)
				in.Pools = append(in.Pools, mvPool{f[0], a, b})
			}
		}
	}
	for _, l := range st.LUNs {
		in.LUNs = append(in.LUNs, mvLUN{LUN: l, IQN: IQN(h, l.Name), Dataset: LUNDataset(l)})
	}
	for _, u := range st.Users {
		in.Users = append(in.Users, mvUser{u.Name, u.UID, "local"})
	}
	if st.Directory != nil {
		for _, u := range st.Directory.Users {
			if u.Problem == "" {
				in.Users = append(in.Users, mvUser{u.Name, u.UID, "keelauth"})
			}
		}
		for _, g := range st.Directory.Groups {
			if g.Problem == "" {
				in.Groups = append(in.Groups, mvGroup{g.Name, g.GID, "keelauth"})
			}
		}
	}
	return in, nil
}

var (
	snapNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,200}$`)
	taskIDRE   = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	resumeRE   = regexp.MustCompile(`^[0-9A-Za-z-]+$`)
)

// srcDataset: ds is one this keelNAS lets be taken.
func (s *Server) srcDataset(name string) (mvDS, error) {
	ds, err := s.srcDatasets(s.State())
	if err != nil {
		return mvDS{}, err
	}
	for _, d := range ds {
		if d.Name == name {
			return d, nil
		}
	}
	return mvDS{}, notFound("no dataset %q to take here", name)
}

// POST /backup/v1/snapshot {"ds", "task"} → {"snap"}: keelmove-<task>-<time>, held.
func (s *Server) srcSnapshot(r *http.Request, tok MoveToken) (any, error) {
	var req struct {
		DS   string `json:"ds"`
		Task string `json:"task"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if !taskIDRE.MatchString(req.Task) {
		return nil, bad("task: 1 to 16 of a-z, 0-9")
	}
	if _, err := s.srcDataset(req.DS); err != nil {
		return nil, err
	}
	name := MovePrefix + req.Task + "-" + s.now().Format(snapLayout)
	have := s.snapsOf(req.DS)
	for i := 2; have[name]; i++ { // a second one within the same second (a quick rerun)
		name = MovePrefix + req.Task + "-" + s.now().Format(snapLayout) + "-" + strconv.Itoa(i)
	}
	full := req.DS + "@" + name
	if _, err := s.run("", "zfs", "snapshot", "-o", MoveOwnerProp+"="+tok.ID, full); err != nil {
		return nil, err
	}
	if _, err := s.run("", "zfs", "hold", moveHoldTag, full); err != nil {
		s.run("", "zfs", "destroy", full)
		return nil, err
	}
	s.Log.Printf("move: token %s made %s", tok.ID, full)
	return map[string]string{"snap": name}, nil
}

// DELETE /backup/v1/snapshot?ds=D&snap=S: only a keelmove- snapshot this token made.
func (s *Server) srcDeleteSnapshot(r *http.Request, tok MoveToken) (any, error) {
	q := r.URL.Query()
	ds, snap := q.Get("ds"), q.Get("snap")
	if !strings.HasPrefix(snap, MovePrefix) || !snapNameRE.MatchString(snap) {
		return nil, forbidden("only keelmove- snapshots can be deleted")
	}
	if _, err := s.srcDataset(ds); err != nil {
		return nil, err
	}
	full := ds + "@" + snap
	owner, err := s.Sys.Run("", "zfs", "get", "-H", "-o", "value", MoveOwnerProp, full)
	if err != nil {
		return nil, notFound("no snapshot %s", full)
	}
	if strings.TrimSpace(owner) != tok.ID {
		return nil, forbidden("%s was not made with this token", full)
	}
	s.Sys.Run("", "zfs", "release", moveHoldTag, full)
	if _, err := s.run("", "zfs", "destroy", full); err != nil {
		return nil, err
	}
	s.sizesDrop(full)
	s.Log.Printf("move: token %s deleted %s", tok.ID, full)
	return map[string]bool{"ok": true}, nil
}

// sendArgs: `zfs send` for a full stream (from "") or -i from → to; -c for a compressed dataset.
func sendArgs(ds, from, to string, compressed bool) []string {
	// -L always: without it records over 128K (media shares at 1M) arrive cut into 128K ones
	a := []string{"-L"}
	if compressed {
		a = append(a, "-c")
	}
	if from != "" {
		a = append(a, "-i", ds+"@"+from)
	}
	return append(a, ds+"@"+to)
}

// parseSendSize reads the "size" line of `zfs send -n -P`.
func parseSendSize(out string) (int64, bool) {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "size" {
			n, err := strconv.ParseInt(f[1], 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// POST /backup/v1/estimate {"ds", "snaps": [oldest first], "current"} → {"bytes", "steps"}: the
// first one full, then -i between neighbours, with the same flags as the real send. current
// (the dry plan, before the end snapshot exists) adds what was written after the last one
// (all of it when snaps is empty).
func (s *Server) srcEstimate(r *http.Request, _ MoveToken) (any, error) {
	var req struct {
		DS      string   `json:"ds"`
		Snaps   []string `json:"snaps"`
		Current bool     `json:"current"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	d, err := s.srcDataset(req.DS)
	if err != nil {
		return nil, err
	}
	type step struct {
		From  string `json:"from,omitempty"`
		To    string `json:"to"`
		Bytes int64  `json:"bytes"`
	}
	steps := []step{}
	var total int64
	for i, sn := range req.Snaps {
		if !snapNameRE.MatchString(sn) {
			return nil, bad("bad snapshot name %q", sn)
		}
		from := ""
		if i > 0 {
			from = req.Snaps[i-1]
		}
		out, err := s.run("", "zfs", append([]string{"send", "-n", "-P"}, sendArgs(req.DS, from, sn, d.Compressed)...)...)
		if err != nil {
			return nil, err
		}
		n, ok := parseSendSize(out)
		if !ok {
			return nil, fmt.Errorf("zfs send -n -P %s@%s: no size in %q", req.DS, sn, out)
		}
		steps = append(steps, step{from, sn, n})
		total += n
	}
	if req.Current {
		prop := "referenced"
		if len(req.Snaps) > 0 {
			prop = "written@" + req.Snaps[len(req.Snaps)-1]
		}
		out, err := s.run("", "zfs", "get", "-H", "-p", "-o", "value", prop, req.DS)
		if err != nil {
			return nil, err
		}
		n, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
		steps = append(steps, step{To: "(now)", Bytes: n})
		total += n
	}
	return map[string]any{"bytes": total, "steps": steps}, nil
}

// mvSend starts `zfs send ARGS`; Close waits for it and returns its error (tests replace it).
var mvSend = func(ctx context.Context, args ...string) (io.ReadCloser, error) {
	cmd := exec.CommandContext(ctx, "zfs", append([]string{"send"}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &cmdReader{out, cmd, &stderr}, nil
}

type cmdReader struct {
	io.ReadCloser
	cmd    *exec.Cmd
	stderr *strings.Builder
}

func (c *cmdReader) Close() error {
	c.ReadCloser.Close()
	if err := c.cmd.Wait(); err != nil {
		return fmt.Errorf("zfs send: %v: %s", err, strings.TrimSpace(c.stderr.String()))
	}
	return nil
}

// GET /backup/v1/send?ds=D&to=S | &from=A&to=B | &resume=TOKEN: the stream. A send that fails
// after the first bytes breaks the connection, so the receiver never takes it as complete.
func (s *Server) srcSend(w http.ResponseWriter, r *http.Request, tok MoveToken) error {
	q := r.URL.Query()
	d, err := s.srcDataset(q.Get("ds"))
	if err != nil {
		return err
	}
	var args []string
	if rt := q.Get("resume"); rt != "" {
		if len(rt) > 8192 || !resumeRE.MatchString(rt) {
			return bad("bad resume token")
		}
		// the token must be for this dataset
		out, err := s.Sys.Run("", "zfs", "send", "-n", "-v", "-t", rt)
		if err != nil {
			return bad("the resume token is not taken: %v", err)
		}
		to := ""
		for _, line := range strings.Split(out, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "toname = "); ok {
				to = strings.TrimSpace(v)
			}
		}
		if dsn, _, _ := strings.Cut(to, "@"); dsn != d.Name {
			return forbidden("the resume token is for %q, not %s", to, d.Name)
		}
		args = []string{"-t", rt}
	} else {
		from, to := q.Get("from"), q.Get("to")
		if !snapNameRE.MatchString(to) || (from != "" && !snapNameRE.MatchString(from)) {
			return bad("to (and from) must be snapshot names")
		}
		args = sendArgs(d.Name, from, to, d.Compressed)
		if from != "" && q.Get("all") == "1" { // -I: the snapshots between come too (keeping in sync)
			args[slices.Index(args, "-i")] = "-I"
		}
	}
	rc, err := mvSend(r.Context(), args...)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	n, cerr := io.Copy(w, rc)
	if err := rc.Close(); err != nil || cerr != nil {
		s.Log.Printf("move: token %s: send %v broke after %d bytes: %v %v", tok.ID, args, n, err, cerr)
		panic(http.ErrAbortHandler)
	}
	s.Log.Printf("move: token %s: sent %v, %d bytes", tok.ID, args, n)
	return nil
}

// ---- the management API for the tokens ----

// lanAddress is the LAN interface's first IPv4 address, "" = none.
func (s *Server) lanAddress() string {
	if l := lan(s.ifaces()); l != nil && len(l.Address) > 0 {
		a, _, _ := strings.Cut(l.Address[0], "/")
		return a
	}
	return ""
}

// GET /v1/move/tokens
func (s *Server) getMoveTokens(r *http.Request) (any, error) {
	st := s.State()
	type out struct {
		ID      string `json:"id"`
		Host    string `json:"host"`
		Allow   string `json:"allow"`
		Created string `json:"created"`
	}
	l := []out{}
	for _, t := range st.MoveTokens {
		l = append(l, out{t.ID, t.Host, t.Allow, t.Created})
	}
	return map[string]any{"tokens": l, "port": st.movePort(), "listening": s.moveListening()}, nil
}

// POST /v1/move/tokens {"host", "allow"} → {"id", "token"}: the line is shown only now.
func (s *Server) postMoveToken(r *http.Request) (any, error) {
	var req struct {
		Host  string `json:"host"`
		Allow string `json:"allow"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Host == "" {
		req.Host = s.lanAddress()
	}
	if req.Host == "" || strings.ContainsAny(req.Host, " /@") {
		return nil, bad("host: the address the other keelNAS connects to (this one has no LAN address to offer)")
	}
	if req.Allow != "" && net.ParseIP(req.Allow) == nil {
		return nil, bad("allow: one IP address")
	}
	_, pin, err := s.moveCert()
	if err != nil {
		return nil, err
	}
	sb := make([]byte, 32)
	ib := make([]byte, 4)
	rand.Read(sb)
	rand.Read(ib)
	secret, id := base64.RawURLEncoding.EncodeToString(sb), hex.EncodeToString(ib)
	s.mu.Lock()
	ns := s.st.Clone()
	ns.MoveTokens = append(ns.MoveTokens, MoveToken{ID: id, Hash: tokenHash(secret), Host: req.Host, Allow: req.Allow, Created: s.now().Format(time.RFC3339)})
	port := ns.movePort()
	_, err = s.commit(ns)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.moveListen()
	if _, p, err := net.SplitHostPort(s.moveListening()); err == nil { // the port it really has
		port, _ = strconv.Atoi(p)
	}
	line := "kbk1." + net.JoinHostPort(req.Host, strconv.Itoa(port)) + "." + secret + "." + pin
	return map[string]any{"id": id, "token": line, "allow": req.Allow}, nil
}

// DELETE /v1/move/tokens/{id}: the token stops working at once; with the last one the port closes.
func (s *Server) deleteMoveToken(r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.mu.Lock()
	ns := s.st.Clone()
	n := len(ns.MoveTokens)
	ns.MoveTokens = slices.DeleteFunc(ns.MoveTokens, func(t MoveToken) bool { return t.ID == id })
	if len(ns.MoveTokens) == n {
		s.mu.Unlock()
		return nil, notFound("no token %s", id)
	}
	_, err := s.commit(ns)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.moveListen()
	s.servedDrop(id) // syncsrc.go: nobody fetches with it any more
	return map[string]bool{"ok": true}, nil
}
