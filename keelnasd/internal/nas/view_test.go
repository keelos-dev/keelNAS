package nas

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testJPEG is a w x h JPEG, its left half red and its right half blue, with an EXIF
// orientation when orient > 0.
func testJPEG(t *testing.T, w, h, orient int) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{220, 0, 0, 255}
			if x >= w/2 {
				c = color.RGBA{0, 0, 220, 255}
			}
			m.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, nil); err != nil {
		t.Fatal(err)
	}
	if orient == 0 {
		return b.Bytes()
	}
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, byte(orient), 0, 0, 0, 0, 0, 0}
	seg := append([]byte("Exif\x00\x00"), tiff...)
	out := []byte{0xff, 0xd8, 0xff, 0xe1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}
	out = append(out, seg...)
	return append(out, b.Bytes()[2:]...)
}

type viewClient struct {
	t     *testing.T
	base  string
	c     *http.Client
	token string
}

func (v *viewClient) do(method, path, body string) (int, map[string]any, []byte, http.Header) {
	v.t.Helper()
	req, _ := http.NewRequest(method, v.base+path, strings.NewReader(body))
	if v.token != "" {
		req.Header.Set("Authorization", "Bearer "+v.token)
	}
	resp, err := v.c.Do(req)
	if err != nil {
		v.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	json.Unmarshal(b, &m)
	return resp.StatusCode, m, b, resp.Header
}

func TestViewService(t *testing.T) {
	s, _, _, ts := newTestServer(t)
	if c, m := do(t, ts, "POST", "/v1/storage", `{"disks":["vtbd1"]}`); c != 200 {
		t.Fatalf("storage: %d %v", c, m)
	}
	do(t, ts, "POST", "/v1/users", `{"name":"alice","password":"s3cret"}`)
	if c, m := do(t, ts, "POST", "/v1/shares", `{"name":"photos","pool":"tank","rw":["alice"]}`); c != 200 {
		t.Fatalf("share: %d %v", c, m)
	}
	ds := s.State().Share("photos").Dataset

	// the share's files: album/ is what the device gets, secret.jpg lies outside it
	mnt := t.TempDir()
	w := func(rel string, b []byte) {
		p := filepath.Join(mnt, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("secret.jpg", testJPEG(t, 40, 20, 0))
	w("album/a.jpg", testJPEG(t, 1600, 800, 0))
	w("album/turned.JPG", testJPEG(t, 800, 400, 6))
	w("album/notes.txt", []byte("not a photo"))
	w("album/.hidden.jpg", testJPEG(t, 40, 20, 0))
	w("album/phone.heic", []byte("not decodable here"))
	w("album/2026/b.jpg", testJPEG(t, 40, 20, 0))
	w("album/@eaDir/x.jpg", testJPEG(t, 40, 20, 0))
	var pb bytes.Buffer
	png.Encode(&pb, image.NewNRGBA(image.Rect(0, 0, 30, 60)))
	w("album/2026/c.png", pb.Bytes())
	os.Symlink(filepath.Join(mnt, "secret.jpg"), filepath.Join(mnt, "album", "link.jpg"))
	os.Symlink("..", filepath.Join(mnt, "album", "up"))

	s.view.rootOf = func(d string) string {
		if d == ds {
			return mnt
		}
		return ""
	}
	s.view.addr = "127.0.0.1:0"
	s.SetViewCache(filepath.Join(t.TempDir(), "cache"))

	// off: no port, no code
	if c, m := do(t, ts, "GET", "/v1/view", ""); c != 200 || m["enabled"] != false || m["listening"] != "" || m["code"] != "" {
		t.Fatalf("view before: %d %v", c, m)
	}
	if c, m := do(t, ts, "PUT", "/v1/view", `{"enabled":true}`); c != 200 || m["enabled"] != true || m["listening"] == "" {
		t.Fatalf("view on: %d %v", c, m)
	}
	t.Cleanup(func() {
		s.view.mu.Lock()
		if s.view.srv != nil {
			s.view.srv.Close()
		}
		s.view.mu.Unlock()
	})
	_, spki, err := viewCert(s.State().View)
	if err != nil || len(spki) != 64 {
		t.Fatalf("certificate: %v %q", err, spki)
	}
	// the code: when the test's world has a LAN address, it carries the pin and the port
	if _, m := do(t, ts, "GET", "/v1/view", ""); m["code"] != "" {
		var code struct {
			V         int      `json:"keelview-pair"`
			Addresses []string `json:"addresses"`
			SPKI      string   `json:"spki"`
		}
		if err := json.Unmarshal([]byte(m["code"].(string)), &code); err != nil || code.V != 1 || code.SPKI != spki ||
			len(code.Addresses) == 0 || !strings.HasSuffix(code.Addresses[0], ":8444") || !strings.HasPrefix(m["qr"].(string), "<svg") {
			t.Fatalf("code: %v %v", err, m)
		}
	} else if m["code_error"] == nil {
		t.Fatalf("neither a code nor why not: %v", m)
	}

	// a client that accepts the pinned key only, as keelView does
	pinned := false
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			c, err := x509.ParseCertificate(raw[0])
			if err != nil {
				return err
			}
			sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
			pinned = hex.EncodeToString(sum[:]) == spki
			return nil
		}}}}
	vc := &viewClient{t: t, base: "https://" + s.viewListening(), c: hc}

	// no token: 401; a bad request: 400
	if c, m, _, _ := vc.do("GET", "/view/v1/list?path=", ""); c != 401 || m["error"] != "removed" {
		t.Fatalf("no token: %d %v", c, m)
	}
	if !pinned {
		t.Fatal("the port's key is not the code's pin")
	}
	if c, m, _, _ := vc.do("POST", "/view/v1/pair", `{"name":"  "}`); c != 400 {
		t.Fatalf("empty name: %d %v", c, m)
	}

	// ask, wait
	c, m, _, _ := vc.do("POST", "/view/v1/pair", `{"name":"Living room\tiPad"}`)
	if c != 200 || len(m["check"].(string)) != 4 || !strings.HasPrefix(m["device"].(string), "vw-") {
		t.Fatalf("pair: %d %v", c, m)
	}
	dev, check := m["device"].(string), m["check"].(string)
	vc.token = m["token"].(string)
	if c, m, _, _ := vc.do("GET", "/view/v1/pair", ""); c != 200 || m["state"] != "waiting" {
		t.Fatalf("waiting: %d %v", c, m)
	}
	if c, m, _, _ := vc.do("GET", "/view/v1/list?path=", ""); c != 403 || m["error"] != "waiting" {
		t.Fatalf("list while waiting: %d %v", c, m)
	}
	_, m = do(t, ts, "GET", "/v1/view", "")
	wl := m["waiting"].([]any)
	if len(wl) != 1 || wl[0].(map[string]any)["check"] != check || wl[0].(map[string]any)["name"] != "Living room iPad" {
		t.Fatalf("the page's waiting list: %v", m)
	}

	// the same address may have two waiting, not three
	other := &viewClient{t: t, base: vc.base, c: hc}
	c, m, _, _ = other.do("POST", "/view/v1/pair", `{"name":"second"}`)
	if c != 200 {
		t.Fatalf("second: %d %v", c, m)
	}
	other.token = m["token"].(string)
	if c, m, _, _ := other.do("POST", "/view/v1/pair", `{"name":"third"}`); c != 429 || m["error"] != "busy" {
		t.Fatalf("third: %d %v", c, m)
	}
	// turned down: 401
	if c, m := do(t, ts, "DELETE", "/v1/view/waiting/"+m["device"].(string), ""); c != 200 {
		t.Fatalf("turn down: %d %v", c, m)
	}
	if c, m, _, _ := other.do("GET", "/view/v1/pair", ""); c != 401 || m["error"] != "removed" {
		t.Fatalf("turned down: %d %v", c, m)
	}

	// the folders to choose from; accepting needs a real folder
	if c, m := do(t, ts, "GET", "/v1/view/folders?share=photos&path=", ""); c != 200 || len(m["dirs"].([]any)) != 1 || m["dirs"].([]any)[0] != "album" {
		t.Fatalf("folders: %d %v", c, m)
	}
	for _, p := range []string{"nothere", "../x", "album/up/..", "album/a.jpg", ".zfs"} {
		if c, m := do(t, ts, "POST", "/v1/view/waiting/"+dev+"/accept", `{"share":"photos","path":"`+p+`"}`); c != 400 {
			t.Fatalf("accept with %s: %d %v", p, c, m)
		}
	}
	if c, m := do(t, ts, "POST", "/v1/view/waiting/"+dev+"/accept", `{"share":"photos","path":"album"}`); c != 200 {
		t.Fatalf("accept: %d %v", c, m)
	}
	if c, m, _, _ := vc.do("GET", "/view/v1/pair", ""); c != 200 || m["state"] != "paired" || m["name"] != "photos/album" {
		t.Fatalf("paired: %d %v", c, m)
	}
	if d := s.State().View.Devices; len(d) != 1 || d[0].Hash != tokenHash(vc.token) || strings.Contains(string(mustJSON(t, s.State())), vc.token) {
		t.Fatalf("the state keeps the token's hash only: %+v", d)
	}

	// list: photos and folders, nothing hidden, no links
	c, m, _, _ = vc.do("GET", "/view/v1/list?path=", "")
	if c != 200 {
		t.Fatalf("list: %d %v", c, m)
	}
	names := []string{}
	for _, p := range m["photos"].([]any) {
		names = append(names, p.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "a.jpg,phone.heic,turned.JPG" || len(m["dirs"].([]any)) != 1 || m["dirs"].([]any)[0] != "2026" {
		t.Fatalf("list: %v", m)
	}
	if p := m["photos"].([]any)[0].(map[string]any); p["size"].(float64) <= 0 || p["mtime"].(float64) < float64(time.Now().Unix()-3600) {
		t.Fatalf("list entry: %v", p)
	}
	if c, m, _, _ := vc.do("GET", "/view/v1/list?path=2026", ""); c != 200 || len(m["photos"].([]any)) != 2 {
		t.Fatalf("list 2026: %d %v", c, m)
	}
	// nothing outside the paired folder
	for _, p := range []string{"..", "../", "up", "up/secret.jpg", "/etc", "2026/../..", ".zfs", "nothere"} {
		if c, m, _, _ := vc.do("GET", "/view/v1/list?path="+p, ""); c != 404 || m["error"] != "not_found" {
			t.Errorf("list %s: %d %v", p, c, m)
		}
	}
	for _, p := range []string{"../secret.jpg", "link.jpg", "up/secret.jpg", "notes.txt", ".hidden.jpg", "2026", ""} {
		if c, _, _, _ := vc.do("GET", "/view/v1/file?path="+p, ""); c != 404 {
			t.Errorf("file %s: %d", p, c)
		}
		if c, _, _, _ := vc.do("GET", "/view/v1/thumb?path="+p+"&size=400", ""); c != 404 {
			t.Errorf("thumb %s: %d", p, c)
		}
	}

	// all
	c, m, _, _ = vc.do("GET", "/view/v1/all", "")
	paths := []string{}
	for _, p := range m["photos"].([]any) {
		paths = append(paths, p.(map[string]any)["path"].(string))
	}
	if c != 200 || strings.Join(paths, ",") != "a.jpg,phone.heic,turned.JPG,2026/b.jpg,2026/c.png" {
		t.Fatalf("all: %d %v", c, paths)
	}

	// file: the bytes as they are
	want, _ := os.ReadFile(filepath.Join(mnt, "album/2026/b.jpg"))
	if c, _, b, h := vc.do("GET", "/view/v1/file?path=2026/b.jpg", ""); c != 200 || !bytes.Equal(b, want) || h.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("file: %d %d bytes %s", c, len(b), h.Get("Content-Type"))
	}

	// thumb: smaller, upright, kept
	size := func(b []byte) (image.Image, int, int) {
		m, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("thumb is not a JPEG: %v", err)
		}
		return m, m.Bounds().Dx(), m.Bounds().Dy()
	}
	c, _, b, h := vc.do("GET", "/view/v1/thumb?path=a.jpg&size=400", "")
	if _, tw, th := size(b); c != 200 || tw != 400 || th != 200 || h.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumb a.jpg: %d %dx%d", c, tw, th)
	}
	if _, _, b2, _ := vc.do("GET", "/view/v1/thumb?path=a.jpg&size=390", ""); !bytes.Equal(b, b2) {
		t.Error("the kept thumbnail was not used")
	}
	_, _, b, _ = vc.do("GET", "/view/v1/thumb?path=a.jpg&size=3000", "")
	if _, tw, th := size(b); tw != 1600 || th != 800 {
		t.Errorf("never enlarged: %dx%d", tw, th)
	}
	_, _, b, _ = vc.do("GET", "/view/v1/thumb?path=turned.JPG&size=400", "")
	tm, tw, th := size(b)
	if tw != 200 || th != 400 {
		t.Fatalf("turned: %dx%d", tw, th)
	}
	if r, _, bl, _ := tm.At(100, 50).RGBA(); r>>8 < 150 || bl>>8 > 80 {
		t.Errorf("turned: the top is not the red half (%v)", tm.At(100, 50))
	}
	if r, _, bl, _ := tm.At(100, 350).RGBA(); bl>>8 < 150 || r>>8 > 80 {
		t.Errorf("turned: the bottom is not the blue half (%v)", tm.At(100, 350))
	}
	_, _, b, _ = vc.do("GET", "/view/v1/thumb?path=2026/c.png&size=400", "")
	if _, tw, th := size(b); tw != 30 || th != 60 {
		t.Errorf("png: %dx%d", tw, th)
	}
	if c, m, _, _ := vc.do("GET", "/view/v1/thumb?path=phone.heic&size=400", ""); c != 415 {
		t.Errorf("heic: %d %v", c, m)
	}

	// the page: paired, seen; the cache sweep
	_, m = do(t, ts, "GET", "/v1/view", "")
	dl := m["devices"].([]any)
	if len(dl) != 1 || dl[0].(map[string]any)["share"] != "photos" || dl[0].(map[string]any)["path"] != "album" || dl[0].(map[string]any)["seen"] == "" {
		t.Fatalf("devices: %v", m)
	}
	s.viewCacheSweep(1)
	left := 0
	filepath.WalkDir(s.view.cacheDir, func(p string, de os.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			left++
		}
		return nil
	})
	if left != 0 {
		t.Errorf("%d kept thumbnails after the sweep", left)
	}

	// off and on again: the device still works; the key is the same
	if c, m := do(t, ts, "PUT", "/v1/view", `{"enabled":false}`); c != 200 || m["listening"] != "" {
		t.Fatalf("off: %d %v", c, m)
	}
	if c, m := do(t, ts, "PUT", "/v1/view", `{"enabled":true}`); c != 200 || m["listening"] == "" {
		t.Fatalf("on again: %d %v", c, m)
	}
	if _, again, _ := viewCert(s.State().View); again != spki {
		t.Fatal("a new key after off and on")
	}
	vc.base = "https://" + s.viewListening()
	if c, _, _, _ := vc.do("GET", "/view/v1/list?path=", ""); c != 200 {
		t.Fatalf("after off and on: %d", c)
	}

	// a renamed share keeps its device
	if c, m := do(t, ts, "PUT", "/v1/shares/photos", `{"name":"pictures","rw":["alice"],"ro":[]}`); c != 200 {
		t.Fatalf("rename: %d %v", c, m)
	}
	if c, m, _, _ := vc.do("GET", "/view/v1/pair", ""); c != 200 || m["name"] != "pictures/album" {
		t.Fatalf("after the rename: %d %v", c, m)
	}

	// removed: 401 at once
	if c, m := do(t, ts, "DELETE", "/v1/view/devices/"+dev, ""); c != 200 {
		t.Fatalf("remove: %d %v", c, m)
	}
	if c, m, _, _ := vc.do("GET", "/view/v1/list?path=", ""); c != 401 || m["error"] != "removed" {
		t.Fatalf("after remove: %d %v", c, m)
	}

	// a deleted share takes its devices with it
	c, m, _, _ = vc.do("POST", "/view/v1/pair", `{"name":"again"}`)
	if c != 200 {
		t.Fatalf("pair again: %d %v", c, m)
	}
	vc.token = m["token"].(string)
	if c, m := do(t, ts, "POST", "/v1/view/waiting/"+m["device"].(string)+"/accept", `{"share":"pictures","path":""}`); c != 200 {
		t.Fatalf("accept the whole share: %d %v", c, m)
	}
	if c, _, _, _ := vc.do("GET", "/view/v1/file?path=secret.jpg", ""); c != 200 {
		t.Fatalf("whole share: %d", c)
	}
	if c, m := do(t, ts, "DELETE", "/v1/shares/pictures", ""); c != 200 {
		t.Fatalf("delete share: %d %v", c, m)
	}
	if c, _, _, _ := vc.do("GET", "/view/v1/pair", ""); c != 401 || len(s.State().View.Devices) != 0 {
		t.Fatalf("after the share is gone: %d %+v", c, s.State().View.Devices)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A waiting device nobody accepted is forgotten, and asking is limited.
func TestViewWaitingExpires(t *testing.T) {
	s, _, _, _ := newTestServer(t)
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	s.view.waiting = []viewWaiting{{ID: "vw-1", Hash: tokenHash("t1"), Name: "x", Asked: now}}
	req, _ := http.NewRequest("GET", "/view/v1/pair", nil)
	req.Header.Set("Authorization", "Bearer t1")
	if _, w := s.viewAuth(req); !w {
		t.Fatal("not waiting")
	}
	now = now.Add(viewWaitFor + time.Second)
	if d, w := s.viewAuth(req); w || d != nil || len(s.view.waiting) != 0 {
		t.Fatal("still waiting after viewWaitFor")
	}
}

func TestViewNameAndRel(t *testing.T) {
	if n := viewName(" a\x00b\n c" + strings.Repeat("x", 100)); len([]rune(n)) != 64 || !strings.HasPrefix(n, "ab cx") {
		t.Errorf("viewName: %q", n)
	}
	for p, want := range map[string]string{"": ".", "a/b": "a/b", "a//b/": "a/b"} {
		if got, ok := viewRel(p); !ok || got != want {
			t.Errorf("viewRel(%q) = %q %v", p, got, ok)
		}
	}
	for _, p := range []string{"..", "a/../b", "/a", ".zfs/snapshot", "a/.b", "a\x00b"} {
		if _, ok := viewRel(p); ok {
			t.Errorf("viewRel(%q) passed", p)
		}
	}
	if svg, err := qrSVG(`{"keelview-pair":1,"name":"nas","addresses":["https://192.168.1.20:8444"],"spki":"` + strings.Repeat("5f", 32) + `"}`); err != nil || !strings.HasPrefix(svg, "<svg") || !strings.Contains(svg, "M4 4h7v1h-7z") {
		t.Errorf("qrSVG: %v %.80s", err, svg)
	}
	if viewSize(1) != 400 || viewSize(401) != 1280 || viewSize(2732) != 3000 || viewSize(9999) != 3000 {
		t.Error("viewSize")
	}
}
