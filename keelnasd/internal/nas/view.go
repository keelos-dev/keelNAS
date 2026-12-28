package nas

// The photo service for keelView (docs/17): a small read-only HTTPS port on the LAN for
// picture frames. The page shows one fixed code (where this keelNAS is and its key's pin,
// nothing secret); a device that scanned it asks (POST /view/v1/pair), someone accepts it on
// the page and chooses the folder it may show, and from then on its token reads that folder's
// photos: list, all, file, thumb. Nothing is ever written to a share. The port is closed until
// the service is switched on.
//
// The protocol is keelView's docs/protocol.md (public). Paired devices are in state.json
// (only the token's sha256); waiting ones are in memory and forgotten after viewWaitFor.

import (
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
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"os"
	pathpkg "path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"keelnas/internal/sys"
)

const (
	DefaultViewPort   = 8444
	viewMaxWaiting    = 5               // devices waiting to be accepted; more get 429
	viewMaxPerAddress = 2               // of them from one address
	viewWaitFor       = 5 * time.Minute // a waiting device nobody accepted is forgotten
	viewAsksPerMinute = 20              // POST /view/v1/pair, all addresses together
	viewMaxAll        = 300000          // photos in one answer of /view/v1/all
	viewMaxDepth      = 32              // folders below folders in /view/v1/all
	viewSNI           = "keelnas-view"
)

// View is the photo service's part of state.json.
type View struct {
	Enabled bool `json:"enabled,omitempty"`
	Port    int  `json:"port,omitempty"` // 0 = DefaultViewPort
	// Cert: the port's certificate and key (PEM). In state.json and not in a file of the
	// system disk, so that it survives an upgrade and a restore: the devices pin its key.
	Cert    string       `json:"cert,omitempty"`
	Devices []ViewDevice `json:"devices,omitempty"`
}

// ViewDevice is one paired device: its token (sha256 only) reads one folder.
type ViewDevice struct {
	ID      string `json:"id"`
	Hash    string `json:"hash"`
	Name    string `json:"name"`           // what the device called itself
	Dataset string `json:"dataset"`        // of the share that was chosen (a renamed share keeps its devices)
	Path    string `json:"path,omitempty"` // below the share's root; "" = the whole share
	Paired  string `json:"paired"`
}

func (v *View) clone() *View {
	if v == nil {
		return nil
	}
	c := *v
	c.Devices = slices.Clone(v.Devices)
	return &c
}

func (v *View) port() int {
	if v != nil && v.Port > 0 {
		return v.Port
	}
	return DefaultViewPort
}

// viewWaiting is a device that asked and was not accepted yet.
type viewWaiting struct {
	ID, Hash, Name, Check, From string
	Asked                       time.Time
}

type viewRT struct {
	mu      sync.Mutex
	ln      net.Listener
	srv     *http.Server
	port    int
	addr    string // tests: where to listen instead of :<port>
	waiting []viewWaiting
	asks    []time.Time
	seen    map[string]time.Time // device id -> its last request (not kept over a restart)

	roots   map[string]string // dataset -> mountpoint, read at most every viewRootsFor
	rootsAt time.Time
	rootOf  func(dataset string) string // tests

	thumbs   chan struct{} // at most cap() thumbnails are made at a time
	cacheDir string        // where made thumbnails are kept; "" = not kept
}

// SetViewCache says where made thumbnails are kept (a directory of the system disk).
func (s *Server) SetViewCache(dir string) {
	s.view.mu.Lock()
	s.view.cacheDir = dir
	s.view.mu.Unlock()
}

// ---- the certificate and the code ----

func viewNewCert() (string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	now := time.Now()
	tmpl := x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: viewSNI},
		DNSNames: []string{viewSNI}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(30, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return "", err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) +
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})), nil
}

// viewCert parses the state's certificate; spki is the sha256 of its public key
// (SubjectPublicKeyInfo, DER), the pin in the code.
func viewCert(v *View) (cert tls.Certificate, spki string, err error) {
	if v == nil || v.Cert == "" {
		return cert, "", errors.New("the photo service has no certificate yet")
	}
	cert, err = tls.X509KeyPair([]byte(v.Cert), []byte(v.Cert))
	if err != nil {
		return cert, "", err
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return cert, "", err
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return cert, hex.EncodeToString(sum[:]), nil
}

// viewCode is the text of the code on the page: one line of JSON, the same every time.
func (s *Server) viewCode(st *State) (string, error) {
	_, spki, err := viewCert(st.View)
	if err != nil {
		return "", err
	}
	addrs := []string{}
	if l := lan(s.ifaces()); l != nil {
		for _, a := range l.Address {
			a, _, _ = strings.Cut(a, "/")
			if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
				addrs = append(addrs, "https://"+net.JoinHostPort(a, strconv.Itoa(st.View.port())))
			}
		}
	}
	if len(addrs) == 0 {
		return "", errors.New("this keelNAS has no address on the LAN")
	}
	name := s.hostname()
	if len(st.Names) > 0 {
		name = st.Names[0]
	}
	// a struct, not a map: the fields in the order the protocol shows them
	b, err := json.Marshal(struct {
		V         int      `json:"keelview-pair"`
		Name      string   `json:"name"`
		Addresses []string `json:"addresses"`
		SPKI      string   `json:"spki"`
	}{1, name, addrs, spki})
	return string(b), err
}

// ---- the listener: only while the service is on ----

// viewListen starts, stops or moves the port as the state says (after every change, at the
// start, and every minute from Tick, so a failed listen is tried again).
func (s *Server) viewListen() {
	s.mu.Lock()
	v := s.st.View.clone()
	s.mu.Unlock()
	want := v != nil && v.Enabled
	s.view.mu.Lock()
	defer s.view.mu.Unlock()
	if s.view.ln != nil && (!want || s.view.port != v.port()) {
		s.view.srv.Close()
		s.view.ln, s.view.srv = nil, nil
		s.Log.Printf("view: the port is closed")
	}
	if !want || s.view.ln != nil {
		return
	}
	cert, _, err := viewCert(v)
	if err != nil {
		s.Log.Printf("view: certificate: %v", err)
		return
	}
	addr := s.view.addr
	if addr == "" {
		addr = ":" + strconv.Itoa(v.port())
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.Log.Printf("view: listen %s: %v", addr, err)
		return
	}
	srv := &http.Server{Handler: s.viewHandler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: s.Log}
	go srv.Serve(tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}))
	s.view.ln, s.view.srv, s.view.port = ln, srv, v.port()
	s.Log.Printf("view: listening on %s (photos for paired devices)", ln.Addr())
}

func (s *Server) viewListening() string {
	s.view.mu.Lock()
	defer s.view.mu.Unlock()
	if s.view.ln == nil {
		return ""
	}
	return s.view.ln.Addr().String()
}

// ---- the port's calls ----

// viewErr answers as the protocol's section 4 says: {"error": word, "message": text}.
func viewErr(w http.ResponseWriter, code int, word, msg string) {
	writeJSON(w, code, map[string]string{"error": word, "message": msg})
}

func (s *Server) viewHandler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /view/v1/pair", s.viewAsk)
	m.HandleFunc("GET /view/v1/pair", s.viewState)
	m.HandleFunc("GET /view/v1/list", s.viewPaired(s.viewList))
	m.HandleFunc("GET /view/v1/all", s.viewPaired(s.viewAll))
	m.HandleFunc("GET /view/v1/file", s.viewPaired(s.viewFile))
	m.HandleFunc("GET /view/v1/thumb", s.viewPaired(s.viewThumb))
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		viewErr(w, http.StatusNotFound, "not_found", "no such call")
	})
	return m
}

// viewExpire forgets the waiting devices that waited too long; view.mu is held.
func (s *Server) viewExpire(now time.Time) {
	s.view.waiting = slices.DeleteFunc(s.view.waiting, func(x viewWaiting) bool {
		if now.Sub(x.Asked) > viewWaitFor {
			s.Log.Printf("view: %s (%q from %s) waited too long, forgotten", x.ID, x.Name, x.From)
			return true
		}
		return false
	})
}

// viewName makes a device's own name fit for the page: no control characters, 64 at most.
func viewName(n string) string {
	n = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, n)
	n = strings.Join(strings.Fields(n), " ")
	if r := []rune(n); len(r) > 64 {
		n = string(r[:64])
	}
	return n
}

// POST /view/v1/pair {"name"} → {token, device, check}: a device asks. No authorization:
// anyone on the LAN can ask, so few may wait and asking is limited.
func (s *Server) viewAsk(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		viewErr(w, http.StatusBadRequest, "bad_request", "a JSON body with the device's name is needed")
		return
	}
	name := viewName(req.Name)
	if name == "" {
		viewErr(w, http.StatusBadRequest, "bad_request", "name: the device's name")
		return
	}
	from, _, _ := net.SplitHostPort(r.RemoteAddr)
	now := s.now()
	sb, ib, cb := make([]byte, 32), make([]byte, 8), make([]byte, 2)
	rand.Read(sb)
	rand.Read(ib)
	rand.Read(cb)
	x := viewWaiting{ID: "vw-" + hex.EncodeToString(ib), Name: name, From: from, Asked: now,
		Check: fmt.Sprintf("%04d", (int(cb[0])<<8|int(cb[1]))%10000)}
	token := base64.RawURLEncoding.EncodeToString(sb)
	x.Hash = tokenHash(token)

	s.view.mu.Lock()
	s.viewExpire(now)
	s.view.asks = slices.DeleteFunc(s.view.asks, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
	same := 0
	for _, o := range s.view.waiting {
		if o.From == from {
			same++
		}
	}
	if len(s.view.asks) >= viewAsksPerMinute || len(s.view.waiting) >= viewMaxWaiting || same >= viewMaxPerAddress {
		s.view.mu.Unlock()
		viewErr(w, http.StatusTooManyRequests, "busy", "too many devices are waiting to be accepted; try again in a few minutes")
		return
	}
	s.view.asks = append(s.view.asks, now)
	s.view.waiting = append(s.view.waiting, x)
	s.view.mu.Unlock()
	s.Log.Printf("view: %s (%q from %s) asks to be paired, number %s", x.ID, x.Name, from, x.Check)
	writeJSON(w, http.StatusOK, map[string]string{"token": token, "device": x.ID, "check": x.Check})
}

// viewAuth finds the request's token: a paired device, or a waiting one.
func (s *Server) viewAuth(r *http.Request) (dev *ViewDevice, waiting bool) {
	sec, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || sec == "" {
		return nil, false
	}
	h := []byte(tokenHash(sec))
	s.mu.Lock()
	if v := s.st.View; v != nil {
		for _, d := range v.Devices {
			// a device whose share is gone is as good as removed (deleteShare drops it too)
			if subtle.ConstantTimeCompare(h, []byte(d.Hash)) == 1 && s.st.ShareOf(d.Dataset) != nil {
				s.mu.Unlock()
				return &d, false
			}
		}
	}
	s.mu.Unlock()
	s.view.mu.Lock()
	defer s.view.mu.Unlock()
	s.viewExpire(s.now())
	for _, x := range s.view.waiting {
		if subtle.ConstantTimeCompare(h, []byte(x.Hash)) == 1 {
			return nil, true
		}
	}
	return nil, false
}

// viewFolderName is what a device calls its folder on screen: the share, and the path in it.
func viewFolderName(st *State, d ViewDevice) string {
	n := d.Dataset
	if sh := st.ShareOf(d.Dataset); sh != nil {
		n = sh.Name
	}
	if d.Path != "" {
		n += "/" + d.Path
	}
	return n
}

// GET /view/v1/pair → {"state": "waiting"} | {"state": "paired", "name"} | 401 removed
func (s *Server) viewState(w http.ResponseWriter, r *http.Request) {
	dev, waiting := s.viewAuth(r)
	switch {
	case dev != nil:
		writeJSON(w, http.StatusOK, map[string]string{"state": "paired", "name": viewFolderName(s.State(), *dev)})
	case waiting:
		writeJSON(w, http.StatusOK, map[string]string{"state": "waiting"})
	default:
		viewErr(w, http.StatusUnauthorized, "removed", "this device is not paired (turned down, removed, or it waited too long): scan the code again")
	}
}

const viewRootsFor = 30 * time.Second

// viewRoot is where a dataset is mounted ("" = not mounted); zfs is asked at most every
// viewRootsFor, a grid of thumbnails is hundreds of requests.
func (s *Server) viewRoot(dataset string) string {
	s.view.mu.Lock()
	defer s.view.mu.Unlock()
	if s.view.rootOf != nil {
		return s.view.rootOf(dataset)
	}
	if s.view.roots == nil || time.Since(s.view.rootsAt) > viewRootsFor {
		m := map[string]string{}
		for n, d := range s.datasets() {
			m[n] = d.Mountpoint
		}
		s.view.roots, s.view.rootsAt = m, time.Now()
	}
	if p := s.view.roots[dataset]; strings.HasPrefix(p, "/") {
		return p
	}
	return ""
}

// viewOpen opens a folder of a dataset as an os.Root: nothing opened through it can lie
// outside it ("..", symbolic links).
func (s *Server) viewOpen(dataset, path string) (*os.Root, error) {
	mp := s.viewRoot(dataset)
	if mp == "" {
		return nil, fs.ErrNotExist
	}
	root, err := os.OpenRoot(mp)
	if err != nil || path == "" {
		return root, err
	}
	defer root.Close()
	return root.OpenRoot(path)
}

type viewCall func(w http.ResponseWriter, r *http.Request, d ViewDevice, root *os.Root)

// viewPaired lets a paired device's request through, with its folder opened.
func (s *Server) viewPaired(h viewCall) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dev, waiting := s.viewAuth(r)
		if dev == nil {
			if waiting {
				viewErr(w, http.StatusForbidden, "waiting", "this device was not accepted yet")
			} else {
				viewErr(w, http.StatusUnauthorized, "removed", "this device is not paired: scan the code again")
			}
			return
		}
		s.view.mu.Lock()
		if s.view.seen == nil {
			s.view.seen = map[string]time.Time{}
		}
		s.view.seen[dev.ID] = s.now()
		s.view.mu.Unlock()
		root, err := s.viewOpen(dev.Dataset, dev.Path)
		if err != nil {
			viewErr(w, http.StatusNotFound, "not_found", "the paired folder is not there")
			return
		}
		defer root.Close()
		h(w, r, *dev, root)
	}
}

// viewExts: the files that count as photos (what keelView shows).
var viewExts = map[string]string{
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "heic": "image/heic", "heif": "image/heif", "png": "image/png",
	"gif": "image/gif", "webp": "image/webp", "tif": "image/tiff", "tiff": "image/tiff", "bmp": "image/bmp",
}

func viewExt(name string) string {
	return strings.ToLower(strings.TrimPrefix(pathpkg.Ext(name), "."))
}

func viewIsPhoto(name string) bool {
	_, ok := viewExts[viewExt(name)]
	return ok && !strings.HasPrefix(name, ".")
}

// viewHiddenDir: folders that are not shown (keelView leaves the same ones out): .zfs and
// other dot names, @eaDir, #recycle, $RECYCLE.BIN.
func viewHiddenDir(name string) bool {
	return name == "" || strings.ContainsRune(".@#$", rune(name[0]))
}

// viewRel checks a request's path: relative, no "..", no hidden element. "." is the folder itself.
func viewRel(p string) (string, bool) {
	rel, err := sys.CleanRel(p)
	if err != nil || strings.HasPrefix(p, "/") {
		return "", false
	}
	if rel != "." {
		for _, el := range strings.Split(rel, "/") {
			if strings.HasPrefix(el, ".") {
				return "", false
			}
		}
	}
	return rel, true
}

type viewPhoto struct {
	Name  string `json:"name,omitempty"`
	Path  string `json:"path,omitempty"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

// viewRead reads one folder: its sub-folders and its photos, by name. Symbolic links are
// left out (never followed).
func viewRead(root *os.Root, rel string) (dirs []string, photos []viewPhoto, err error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if err != nil {
		return nil, nil, err
	}
	dirs, photos = []string{}, []viewPhoto{}
	for _, de := range des {
		n := de.Name()
		switch {
		case de.IsDir():
			if !viewHiddenDir(n) {
				dirs = append(dirs, n)
			}
		case de.Type().IsRegular() && viewIsPhoto(n):
			if fi, err := de.Info(); err == nil {
				photos = append(photos, viewPhoto{Name: n, Size: fi.Size(), Mtime: fi.ModTime().Unix()})
			}
		}
	}
	sort.Strings(dirs)
	sort.Slice(photos, func(i, j int) bool { return photos[i].Name < photos[j].Name })
	return dirs, photos, nil
}

// GET /view/v1/list?path=P → {"dirs": [...], "photos": [{name, size, mtime}]}
func (s *Server) viewList(w http.ResponseWriter, r *http.Request, d ViewDevice, root *os.Root) {
	rel, ok := viewRel(r.URL.Query().Get("path"))
	if !ok {
		viewErr(w, http.StatusNotFound, "not_found", "no such folder")
		return
	}
	dirs, photos, err := viewRead(root, rel)
	if err != nil {
		viewErr(w, http.StatusNotFound, "not_found", "no such folder")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dirs": dirs, "photos": photos})
}

// GET /view/v1/all → {"photos": [{path, size, mtime}]}: every photo below the paired folder,
// folder by folder (at most viewMaxAll; the device can walk with list for more).
func (s *Server) viewAll(w http.ResponseWriter, r *http.Request, d ViewDevice, root *os.Root) {
	out := []viewPhoto{}
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		if depth > viewMaxDepth || len(out) >= viewMaxAll || r.Context().Err() != nil {
			return
		}
		dirs, photos, err := viewRead(root, rel)
		if err != nil {
			return
		}
		for _, p := range photos {
			if len(out) >= viewMaxAll {
				return
			}
			out = append(out, viewPhoto{Path: pathpkg.Join(rel, p.Name), Size: p.Size, Mtime: p.Mtime})
		}
		for _, n := range dirs {
			walk(pathpkg.Join(rel, n), depth+1)
		}
	}
	walk(".", 0)
	writeJSON(w, http.StatusOK, map[string]any{"photos": out})
}

// viewOpenPhoto opens the photo a request names: a regular file with a photo's extension.
func viewOpenPhoto(root *os.Root, p string) (*os.File, os.FileInfo, string, bool) {
	rel, ok := viewRel(p)
	if !ok || rel == "." || !viewIsPhoto(pathpkg.Base(rel)) {
		return nil, nil, "", false
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, nil, "", false
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, nil, "", false
	}
	return f, fi, rel, true
}

// GET /view/v1/file?path=P → the file as it is (ranges work).
func (s *Server) viewFile(w http.ResponseWriter, r *http.Request, d ViewDevice, root *os.Root) {
	f, fi, rel, ok := viewOpenPhoto(root, r.URL.Query().Get("path"))
	if !ok {
		viewErr(w, http.StatusNotFound, "not_found", "no such photo")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", viewExts[viewExt(rel)])
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// ---- keel's side: the page ----

type viewWaitingInfo struct {
	Device string `json:"device"`
	Name   string `json:"name"`
	Check  string `json:"check"`
	From   string `json:"from"`
	Asked  string `json:"asked"`
}

type viewDeviceInfo struct {
	Device string `json:"device"`
	Name   string `json:"name"`
	Share  string `json:"share"`
	Path   string `json:"path"`
	Paired string `json:"paired"`
	Seen   string `json:"seen"` // "" = not since keelnasd started
}

type viewInfo struct {
	Enabled   bool              `json:"enabled"`
	Port      int               `json:"port"`
	Listening string            `json:"listening"` // "" = the port is closed
	Code      string            `json:"code"`      // the code's text; "" with code_error
	CodeError string            `json:"code_error,omitempty"`
	QR        string            `json:"qr"` // the code as an SVG picture
	Waiting   []viewWaitingInfo `json:"waiting"`
	Devices   []viewDeviceInfo  `json:"devices"`
}

// GET /v1/view
func (s *Server) getView(r *http.Request) (any, error) {
	st := s.State()
	res := viewInfo{Port: st.View.port(), Listening: s.viewListening(), Waiting: []viewWaitingInfo{}, Devices: []viewDeviceInfo{}}
	if st.View == nil {
		return res, nil
	}
	res.Enabled = st.View.Enabled
	if res.Enabled {
		code, err := s.viewCode(st)
		if err != nil {
			res.CodeError = err.Error()
		} else if svg, err := qrSVG(code); err != nil {
			res.CodeError = err.Error()
		} else {
			res.Code, res.QR = code, svg
		}
	}
	s.view.mu.Lock()
	s.viewExpire(s.now())
	for _, x := range s.view.waiting {
		res.Waiting = append(res.Waiting, viewWaitingInfo{x.ID, x.Name, x.Check, x.From, x.Asked.Format(time.RFC3339)})
	}
	seen := map[string]time.Time{}
	for k, v := range s.view.seen {
		seen[k] = v
	}
	s.view.mu.Unlock()
	for _, d := range st.View.Devices {
		di := viewDeviceInfo{Device: d.ID, Name: d.Name, Path: d.Path, Paired: d.Paired}
		if sh := st.ShareOf(d.Dataset); sh != nil {
			di.Share = sh.Name
		}
		if t, ok := seen[d.ID]; ok {
			di.Seen = t.Format(time.RFC3339)
		}
		res.Devices = append(res.Devices, di)
	}
	return res, nil
}

// PUT /v1/view {"enabled", "port"}: switch the service on or off, change its port. Switching
// it off closes the port; the paired devices stay and work again when it is on.
func (s *Server) putView(r *http.Request) (any, error) {
	var req struct {
		Enabled *bool `json:"enabled"`
		Port    *int  `json:"port"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	ns := s.st.Clone()
	if ns.View == nil {
		ns.View = &View{}
	}
	if req.Port != nil {
		p := *req.Port
		if p == DefaultViewPort {
			p = 0
		}
		if p != 0 && (p < 1024 || p > 65535 || p == ns.movePort() || p == 3260 || strings.HasSuffix(ns.Listen, ":"+strconv.Itoa(p))) {
			s.mu.Unlock()
			return nil, bad("port: 1024 to 65535, and not one keelNAS uses already")
		}
		ns.View.Port = p
	}
	if req.Enabled != nil {
		ns.View.Enabled = *req.Enabled
	}
	if ns.View.Enabled && ns.View.Cert == "" {
		c, err := viewNewCert()
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		ns.View.Cert = c
	}
	_, err := s.commit(ns)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.viewListen()
	return s.getView(r)
}

// POST /v1/view/waiting/{id}/accept {"share", "path"}: accept a waiting device and give it
// a folder.
func (s *Server) postViewAccept(r *http.Request) (any, error) {
	id := r.PathValue("id")
	var req struct {
		Share string `json:"share"`
		Path  string `json:"path"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	st := s.State()
	sh := st.Share(req.Share)
	if sh == nil {
		return nil, bad("share: no share %q", req.Share)
	}
	rel, ok := viewRel(req.Path)
	if !ok {
		return nil, bad("path: a folder of the share")
	}
	if rel == "." {
		rel = ""
	}
	root, err := s.viewOpen(sh.Dataset, rel)
	if err != nil {
		return nil, bad("path: %s has no folder %q", sh.Name, req.Path)
	}
	root.Close()

	s.view.mu.Lock()
	s.viewExpire(s.now())
	i := slices.IndexFunc(s.view.waiting, func(x viewWaiting) bool { return x.ID == id })
	if i < 0 {
		s.view.mu.Unlock()
		return nil, notFound("no waiting device %s (it may have waited too long: scan the code again)", id)
	}
	x := s.view.waiting[i]
	s.view.waiting = slices.Delete(s.view.waiting, i, i+1)
	s.view.mu.Unlock()

	s.mu.Lock()
	ns := s.st.Clone()
	if ns.View == nil || ns.ShareOf(sh.Dataset) == nil {
		s.mu.Unlock()
		return nil, conflict("the photo service or the share changed meanwhile")
	}
	d := ViewDevice{ID: x.ID, Hash: x.Hash, Name: x.Name, Dataset: sh.Dataset, Path: rel, Paired: s.now().Format(time.RFC3339)}
	ns.View.Devices = append(ns.View.Devices, d)
	_, err = s.commit(ns)
	s.mu.Unlock()
	if err != nil {
		s.view.mu.Lock()
		s.view.waiting = append(s.view.waiting, x)
		s.view.mu.Unlock()
		return nil, err
	}
	s.Log.Printf("view: %s (%q from %s) accepted, may read %s", x.ID, x.Name, x.From, viewFolderName(ns, d))
	s.auditNote(*sh, r, rel, fmt.Sprintf("keelView device %q (%s, %s) may read the photos here", x.Name, x.ID, x.From))
	return map[string]bool{"ok": true}, nil
}

// DELETE /v1/view/waiting/{id}: turn a waiting device down.
func (s *Server) deleteViewWaiting(r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.view.mu.Lock()
	defer s.view.mu.Unlock()
	n := len(s.view.waiting)
	s.view.waiting = slices.DeleteFunc(s.view.waiting, func(x viewWaiting) bool { return x.ID == id })
	if len(s.view.waiting) == n {
		return nil, notFound("no waiting device %s", id)
	}
	s.Log.Printf("view: %s turned down", id)
	return map[string]bool{"ok": true}, nil
}

// DELETE /v1/view/devices/{id}: remove a paired device; its token is refused from now on.
func (s *Server) deleteViewDevice(r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.mu.Lock()
	ns := s.st.Clone()
	if ns.View == nil || !slices.ContainsFunc(ns.View.Devices, func(d ViewDevice) bool { return d.ID == id }) {
		s.mu.Unlock()
		return nil, notFound("no device %s", id)
	}
	ns.View.Devices = slices.DeleteFunc(ns.View.Devices, func(d ViewDevice) bool { return d.ID == id })
	_, err := s.commit(ns)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.view.mu.Lock()
	delete(s.view.seen, id)
	s.view.mu.Unlock()
	s.Log.Printf("view: %s removed", id)
	return map[string]bool{"ok": true}, nil
}

// GET /v1/view/folders?share=S&path=P → {"dirs": [...]}: the folders to choose from when a
// device is accepted (the same ones a device would be shown).
func (s *Server) getViewFolders(r *http.Request) (any, error) {
	q := r.URL.Query()
	sh := s.State().Share(q.Get("share"))
	if sh == nil {
		return nil, notFound("no share %s", q.Get("share"))
	}
	rel, ok := viewRel(q.Get("path"))
	if !ok {
		return nil, notFound("no such folder")
	}
	root, err := s.viewOpen(sh.Dataset, "")
	if err != nil {
		return nil, notFound("share %s is not there", sh.Name)
	}
	defer root.Close()
	dirs, photos, err := viewRead(root, rel)
	if err != nil {
		return nil, notFound("no such folder")
	}
	return map[string]any{"dirs": dirs, "photos": len(photos)}, nil
}

// viewDropDataset removes the devices paired with a dataset's folders (its share is deleted).
func (st *State) viewDropDataset(dataset string) {
	if st.View != nil {
		st.View.Devices = slices.DeleteFunc(st.View.Devices, func(d ViewDevice) bool { return d.Dataset == dataset })
	}
}
