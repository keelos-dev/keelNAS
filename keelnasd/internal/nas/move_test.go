package nas

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"keelnas/internal/sys"
)

// mzSnap / mzDS / mzfs: the ZFS of one keelNAS in the move tests (datasets stay in the world's
// map, which the rest of keelnasd reads).
type mzSnap struct {
	name, class, owner string
	t                  int64
	held               bool
}

type mzfs struct {
	w      *world
	comp   map[string]string   // dataset -> compression
	snaps  map[string][]mzSnap // dataset -> snapshots, oldest first
	size   map[string]int64    // "ds@to" -> what zfs send -n -P says (default 1000)
	free   int64
	resume map[string]string // dataset -> its receive_resume_token
	calls  []string          // the move-related commands
	groups string            // pw groupshow -a
	clock  int64
}

// the streams between the two: what was sent, resume tokens and what they are for
type mzWire struct {
	mu     sync.Mutex
	sends  []string          // the source's zfs send args
	tokTo  map[string]string // resume token -> source ds@snap
	breaks map[string]int    // target dataset -> streams still to break
}

func newMZ(w *world) *mzfs {
	z := &mzfs{w: w, comp: map[string]string{}, snaps: map[string][]mzSnap{}, size: map[string]int64{}, free: 1 << 40,
		resume: map[string]string{}, groups: "keelnas:*:2000:\n", clock: 1000}
	w.extra = z.handle
	return z
}

func (z *mzfs) find(full string) (string, int) {
	ds, n, _ := strings.Cut(full, "@")
	for i, x := range z.snaps[ds] {
		if x.name == n {
			return ds, i
		}
	}
	return ds, -1
}

func (z *mzfs) addSnap(ds, name, class string) {
	z.clock++
	z.snaps[ds] = append(z.snaps[ds], mzSnap{name: name, class: class, t: z.clock})
}

var mzWireNow *mzWire

// handle runs with the world's lock held.
func (z *mzfs) handle(line string, a []string) (string, error, bool) {
	rec := func() { z.calls = append(z.calls, line) }
	switch {
	case line == "zfs list -H -p -t filesystem,volume -o name,type,used,compression":
		var b strings.Builder
		for n, typ := range z.w.datasets {
			c := z.comp[n]
			if c == "" {
				c = "off"
			}
			fmt.Fprintf(&b, "%s\t%s\t4096\t%s\n", n, typ, c)
		}
		return b.String(), nil, true
	case line == "zfs list -H -p -t snapshot -o name,creation,used,keelnas:class":
		var b strings.Builder
		for ds, l := range z.snaps {
			for _, x := range l {
				c := x.class
				if c == "" {
					c = "-"
				}
				fmt.Fprintf(&b, "%s@%s\t%d\t100\t%s\n", ds, x.name, x.t, c)
			}
		}
		return b.String(), nil, true
	case line == "zfs list -H -p -t snapshot -o name,used,keelnas:move":
		var b strings.Builder
		for ds, l := range z.snaps {
			for _, x := range l {
				o := x.owner
				if o == "" {
					o = "-"
				}
				fmt.Fprintf(&b, "%s@%s\t100\t%s\n", ds, x.name, o)
			}
		}
		return b.String(), nil, true
	case strings.HasPrefix(line, "zfs list -H -o name -t snapshot -d 1 "):
		var b strings.Builder
		for _, x := range z.snaps[a[len(a)-1]] {
			fmt.Fprintf(&b, "%s@%s\n", a[len(a)-1], x.name)
		}
		return b.String(), nil, true
	case strings.HasPrefix(line, "zfs list -H -p -t snapshot -o name,guid,creation,keelnas:class -d 1 "):
		ds := a[len(a)-1]
		if _, ok := z.w.datasets[ds]; !ok {
			return "dataset does not exist", sys.ErrFail, true
		}
		var b strings.Builder
		for _, x := range z.snaps[ds] {
			c := x.class
			if c == "" {
				c = "-"
			}
			t := x.t
			// the same on both sides, as a received snapshot's is
			if st, ok := SnapTime(x.name); ok {
				t = st.Unix()
			} else if len(x.name) > len(snapLayout) && strings.HasPrefix(x.name, MovePrefix) {
				if st, err := time.Parse(snapLayout, x.name[len(x.name)-len(snapLayout):]); err == nil {
					t = st.Unix()
				}
			}
			fmt.Fprintf(&b, "%s@%s\tg-%s\t%d\t%s\n", ds, x.name, x.name, t, c)
		}
		return b.String(), nil, true
	case strings.HasPrefix(line, "zfs rollback -r "):
		rec()
		ds, i := z.find(a[len(a)-1])
		if i < 0 {
			return "no such snapshot", sys.ErrFail, true
		}
		z.snaps[ds] = z.snaps[ds][:i+1]
		return "", nil, true
	case strings.HasPrefix(line, "zfs set readonly=on "):
		rec()
		return "", nil, true
	case strings.HasPrefix(line, "zfs snapshot -o keelnas:move="):
		rec()
		ds, n, _ := strings.Cut(a[4], "@")
		z.clock++
		z.snaps[ds] = append(z.snaps[ds], mzSnap{name: n, owner: strings.TrimPrefix(a[3], "keelnas:move="), t: z.clock})
		return "", nil, true
	case strings.HasPrefix(line, "zfs hold keelmove "), strings.HasPrefix(line, "zfs release keelmove "):
		rec()
		ds, i := z.find(a[3])
		if i < 0 {
			return "no such snapshot", sys.ErrFail, true
		}
		z.snaps[ds][i].held = a[1] == "hold"
		return "", nil, true
	case strings.HasPrefix(line, "zfs get -H -o value keelnas:move "):
		ds, i := z.find(a[len(a)-1])
		if i < 0 {
			return "dataset does not exist", sys.ErrFail, true
		}
		o := z.snaps[ds][i].owner
		if o == "" {
			o = "-"
		}
		return o + "\n", nil, true
	case strings.HasPrefix(line, "zfs destroy") && strings.Contains(line, "@"):
		rec()
		ds, i := z.find(a[len(a)-1])
		if i < 0 {
			return "could not find any snapshots to destroy", sys.ErrFail, true
		}
		if z.snaps[ds][i].held {
			return "dataset is busy", sys.ErrFail, true
		}
		z.snaps[ds] = slices.Delete(z.snaps[ds], i, i+1)
		return "", nil, true
	case strings.HasPrefix(line, "zfs destroy"):
		rec()
		n := a[len(a)-1]
		for x := range z.w.datasets {
			if x == n || strings.HasPrefix(x, n+"/") {
				delete(z.w.datasets, x)
				delete(z.snaps, x)
			}
		}
		return "", nil, true
	case strings.HasPrefix(line, "zfs send -n -P "):
		rec()
		n, ok := z.size[a[len(a)-1]]
		if !ok {
			n = 1000
		}
		return fmt.Sprintf("full\t%s\t%d\nsize\t%d\n", a[len(a)-1], n, n), nil, true
	case strings.HasPrefix(line, "zfs send -n -v -t "):
		mzWireNow.mu.Lock()
		to, ok := mzWireNow.tokTo[a[len(a)-1]]
		mzWireNow.mu.Unlock()
		if !ok {
			return "invalid token", sys.ErrFail, true
		}
		return "resume token contents:\nnvlist version: 0\n\tobject = 1\n\ttoname = " + to + "\n", nil, true
	case strings.HasPrefix(line, "zfs get -H -p -o value referenced "), strings.HasPrefix(line, "zfs get -H -p -o value written@"):
		return "500\n", nil, true
	case strings.HasPrefix(line, "zfs get -H -p -o value available "):
		return fmt.Sprintf("%d\n", z.free), nil, true
	case strings.HasPrefix(line, "zfs get -H -o value receive_resume_token "):
		if t := z.resume[a[len(a)-1]]; t != "" {
			return t + "\n", nil, true
		}
		return "-\n", nil, true
	case strings.HasPrefix(line, "zfs set keelnas:class="):
		rec()
		ds, i := z.find(a[3])
		if i >= 0 {
			z.snaps[ds][i].class = strings.TrimPrefix(a[2], "keelnas:class=")
		}
		return "", nil, true
	case strings.HasPrefix(line, "zfs inherit readonly"), strings.HasPrefix(line, "zfs mount "), strings.HasPrefix(line, "zfs receive -A"),
		strings.HasPrefix(line, "zfs set mountpoint="):
		rec()
		if mp, ok := strings.CutPrefix(a[2], "mountpoint="); ok {
			z.w.mps[a[3]] = mp
		}
		return "", nil, true
	case strings.HasPrefix(line, "zfs create -p -o canmount=off "):
		rec()
		z.w.datasets[a[len(a)-1]] = "filesystem"
		return "", nil, true
	case line == "pw groupshow -a":
		return z.groups, nil, true
	case strings.HasPrefix(line, "pw groupadd"):
		rec()
		return "", nil, true
	}
	return "", nil, false
}

// fakeWire puts mvSend (on the source) and mvRecv (on the target) in place.
func fakeWire(t *testing.T, src, dst *mzfs) *mzWire {
	wire := &mzWire{tokTo: map[string]string{}, breaks: map[string]int{}}
	mzWireNow = wire
	oldS, oldR, oldW := mvSend, mvRecv, mvRetryWait
	t.Cleanup(func() { mvSend, mvRecv, mvRetryWait = oldS, oldR, oldW })
	mvRetryWait = 0
	mvSend = func(_ context.Context, args ...string) (io.ReadCloser, error) {
		wire.mu.Lock()
		wire.sends = append(wire.sends, strings.Join(args, " "))
		wire.mu.Unlock()
		body := "STREAM " + strings.Join(args, " ") + "\n" + strings.Repeat("x", 3000)
		return io.NopCloser(strings.NewReader(body)), nil
	}
	mvRecv = func(_ context.Context, stream io.Reader, args ...string) error {
		target := args[len(args)-1]
		if got := strings.Join(args, " "); got != "-u -s -o readonly=on "+target {
			return fmt.Errorf("receive %s", got)
		}
		head := make([]byte, 300)
		n, _ := io.ReadFull(stream, head)
		line, _, _ := strings.Cut(string(head[:n]), "\n")
		f := strings.Fields(line)
		var to string
		wire.mu.Lock()
		if len(f) >= 3 && f[1] == "-t" {
			to = wire.tokTo[f[2]]
		} else {
			to = f[len(f)-1]
		}
		brk := wire.breaks[target] > 0
		if brk {
			wire.breaks[target]--
			tok := fmt.Sprintf("1-tok-%d", len(wire.tokTo))
			wire.tokTo[tok] = to
			wire.mu.Unlock()
			dst.w.mu.Lock()
			dst.resume[target] = tok
			dst.w.mu.Unlock()
			return errors.New("cannot receive: stream broke")
		}
		wire.mu.Unlock()
		io.Copy(io.Discard, stream)
		sds, sn, _ := strings.Cut(to, "@")
		// -I: the snapshots between come too, with the times they have on the source
		var between []mzSnap
		if i := slices.Index(f, "-I"); i >= 0 && i+1 < len(f) {
			_, from, _ := strings.Cut(f[i+1], "@")
			src.w.mu.Lock()
			in := false
			for _, x := range src.snaps[sds] {
				if x.name == sn {
					break
				}
				if in {
					between = append(between, mzSnap{name: x.name, t: x.t})
				}
				if x.name == from {
					in = true
				}
			}
			src.w.mu.Unlock()
		}
		dst.w.mu.Lock()
		defer dst.w.mu.Unlock()
		dst.snaps[target] = append(dst.snaps[target], between...)
		typ := "filesystem"
		if strings.Contains(target, "/luns/") {
			typ = "volume"
		}
		dst.w.datasets[target] = typ
		delete(dst.resume, target)
		dst.addSnap(target, sn, "")
		return nil
	}
	return wire
}

// moveSource: a keelNAS with a pool, two users, a share with snapshots, an iSCSI LUN and a
// dataset without a share; its port on 127.0.0.1.
func moveSource(t *testing.T) (*Server, *mzfs, *httptest.Server) {
	s, w, _, ts := newTestServer(t)
	z := newMZ(w)
	s.mvl.addr = "127.0.0.1:0"
	t.Cleanup(func() {
		s.mu.Lock()
		s.st.MoveTokens = nil
		s.mu.Unlock()
		s.moveListen()
	})
	for _, r := range [][3]string{
		{"POST", "/v1/storage", `{"disks":["vtbd1"]}`},
		{"POST", "/v1/users", `{"name":"alice","password":"pw-alice"}`},
		{"POST", "/v1/users", `{"name":"bob","password":"pw-bob"}`},
		{"POST", "/v1/shares", `{"name":"docs","pool":"tank","rw":["alice"],"ro":["bob"]}`},
		{"POST", "/v1/luns", `{"name":"vol0","pool":"tank","size_gib":2}`},
		{"PUT", "/v1/settings", `{"snapshots":{"hourly":48,"daily":14,"weekly":8}}`},
	} {
		if c, m := do(t, ts, r[0], r[1], r[2]); c != 200 {
			t.Fatalf("%s %s: %d %v", r[0], r[1], c, m)
		}
	}
	w.mu.Lock()
	w.datasets["tank/old"] = "filesystem"
	z.comp["tank/shares/docs"] = "lz4"
	z.addSnap("tank/shares/docs", "keelnas-20261101-000000", "daily")
	z.addSnap("tank/shares/docs", "keelnas-20261102-000000", "daily")
	z.addSnap("tank/shares/docs", "keelnas-20261102-010000", "hourly")
	z.addSnap("tank/shares/docs", "keelnas-20261102-013000", "")
	z.addSnap("tank/luns/vol0", "keelnas-20261102-010000", "hourly")
	w.mu.Unlock()
	return s, z, ts
}

func newToken(t *testing.T, ts *httptest.Server, body string) (string, string) {
	t.Helper()
	c, m := do(t, ts, "POST", "/v1/move/tokens", body)
	if c != 200 {
		t.Fatalf("token: %d %v", c, m)
	}
	return m["id"].(string), m["token"].(string)
}

func srcOf(t *testing.T, line string) BackupSource {
	h, p, sec, pin, err := ParsePullToken(line)
	if err != nil {
		t.Fatal(err)
	}
	return BackupSource{Host: h, Port: p, Secret: sec, Pin: pin}
}

func TestMoveTokens(t *testing.T) {
	s, _, ts := moveSource(t)
	s.moveListen()
	if a := s.moveListening(); a != "" {
		t.Fatalf("listening without a token: %s", a)
	}
	if c, _ := do(t, ts, "POST", "/v1/move/tokens", `{}`); c != 400 {
		t.Errorf("no host and no LAN address: %d", c)
	}
	if c, _ := do(t, ts, "POST", "/v1/move/tokens", `{"host":"127.0.0.1","allow":"nope"}`); c != 400 {
		t.Errorf("bad allow: %d", c)
	}
	id, line := newToken(t, ts, `{"host":"127.0.0.1"}`)
	src := srcOf(t, line)
	_, pin, _ := s.moveCert()
	addr := s.moveListening()
	if src.Pin != pin || addr == "" || !strings.HasSuffix(addr, fmt.Sprintf(":%d", src.Port)) {
		t.Fatalf("line %s, pin %s, listening %s", line, pin, addr)
	}
	// only the hash is kept
	if st := s.State(); len(st.MoveTokens) != 1 || strings.Contains(string(st.Marshal()), src.Secret) || st.MoveTokens[0].Hash != tokenHash(src.Secret) {
		t.Errorf("state %+v", st.MoveTokens)
	}
	in, err := mvGetInfo(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if in.Retention.Hourly != 48 || len(in.Users) != 2 || in.Users[0].UID != 2001 || in.Users[0].Kind != "local" ||
		len(in.LUNs) != 1 || in.LUNs[0].IQN != IQN("keelnas", "vol0") || len(in.Shares) != 1 || in.Groups[0].GID != GroupID {
		t.Errorf("info %+v", in)
	}
	var names []string
	for _, d := range in.Datasets {
		names = append(names, d.Name+"|"+d.Share+"|"+d.LUN)
		if d.Name == "tank/shares/docs" && (len(d.Snapshots) != 4 || !d.Compressed || d.Snapshots[3].Class != "manual" || d.Snapshots[0].Class != "daily") {
			t.Errorf("docs %+v", d)
		}
	}
	if strings.Join(names, " ") != "tank/luns/vol0||vol0 tank/old|| tank/shares/docs|docs|" {
		t.Errorf("datasets %v", names)
	}
	// a wrong secret; a call that is not there; a token for another address
	bad := src
	bad.Secret = "wrong-wrong-wrong-wrong-wrong"
	if _, err := mvGetInfo(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("wrong secret: %v", err)
	}
	if err := mvCall(context.Background(), src, "GET", "/backup/v1/nope?ds=tank/shares/docs", nil, nil); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("no such call: %v", err)
	}
	if err := mvCall(context.Background(), src, "GET", "/backup/v1/tree?ds=tank/shares/docs&snap=keelnas-20261101-000000", nil, nil); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("tree of a snapshot the token did not make: %v", err)
	}
	id2, line2 := newToken(t, ts, `{"host":"127.0.0.1","allow":"192.0.2.7"}`)
	if _, err := mvGetInfo(context.Background(), srcOf(t, line2)); err == nil {
		t.Error("a token for 192.0.2.7 let 127.0.0.1 in")
	}
	c, m := do(t, ts, "GET", "/v1/move/tokens", ``)
	if c != 200 || len(m["tokens"].([]any)) != 2 || m["listening"] == "" || strings.Contains(fmt.Sprint(m), "hash") {
		t.Errorf("list %d %v", c, m)
	}
	// revoked: refused at once; with the last one the port closes
	if c, _ := do(t, ts, "DELETE", "/v1/move/tokens/"+id, ``); c != 200 {
		t.Fatal(c)
	}
	if _, err := mvGetInfo(context.Background(), src); err == nil {
		t.Error("a revoked token still works")
	}
	if c, _ := do(t, ts, "DELETE", "/v1/move/tokens/"+id, ``); c != 404 {
		t.Errorf("twice: %d", c)
	}
	do(t, ts, "DELETE", "/v1/move/tokens/"+id2, ``)
	if a := s.moveListening(); a != "" {
		t.Errorf("still listening: %s", a)
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		c.Close()
		t.Errorf("%s still takes connections", addr)
	}
}

func TestMoveSourceSnapshots(t *testing.T) {
	s, z, ts := moveSource(t)
	_, line := newToken(t, ts, `{"host":"127.0.0.1"}`)
	_, line2 := newToken(t, ts, `{"host":"127.0.0.1"}`)
	src, src2 := srcOf(t, line), srcOf(t, line2)
	ctx := context.Background()
	var out struct {
		Snap string `json:"snap"`
	}
	if err := mvCall(ctx, src, "POST", "/backup/v1/snapshot", map[string]string{"ds": "tank/shares/docs", "task": "t1"}, &out); err != nil || !strings.HasPrefix(out.Snap, "keelmove-t1-") {
		t.Fatalf("%v %v", out, err)
	}
	if err := mvCall(ctx, src, "POST", "/backup/v1/snapshot", map[string]string{"ds": "tank", "task": "t1"}, nil); err == nil {
		t.Error("the pool's root taken")
	}
	if err := mvCall(ctx, src, "POST", "/backup/v1/snapshot", map[string]string{"ds": "tank/old", "task": "../x"}, nil); err == nil {
		t.Error("bad task id taken")
	}
	z.w.mu.Lock()
	_, i := z.find("tank/shares/docs@" + out.Snap)
	held := i >= 0 && z.snaps["tank/shares/docs"][i].held
	z.w.mu.Unlock()
	if !held {
		t.Error("not held")
	}
	del := func(src BackupSource, snap string) error {
		return mvCall(ctx, src, "DELETE", "/backup/v1/snapshot?ds=tank/shares/docs&snap="+snap, nil, nil)
	}
	// not a keelmove- one; another token's; then its own
	if err := del(src, "keelnas-20261101-000000"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("keelnas- snapshot: %v", err)
	}
	if err := del(src2, out.Snap); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("other token: %v", err)
	}
	if err := del(src, out.Snap); err != nil {
		t.Errorf("own: %v", err)
	}
	if err := del(src, out.Snap); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("twice: %v", err)
	}
	z.w.mu.Lock()
	n := len(z.snaps["tank/shares/docs"])
	z.w.mu.Unlock()
	if n != 4 {
		t.Errorf("%d snapshots left", n)
	}
	// estimate: full + adjacent -i with -c (docs is compressed); the dry one adds "now"
	var e struct {
		Bytes int64 `json:"bytes"`
	}
	z.w.mu.Lock()
	z.size["tank/shares/docs@keelnas-20261102-010000"] = 7
	z.w.mu.Unlock()
	if err := mvCall(ctx, src, "POST", "/backup/v1/estimate", map[string]any{"ds": "tank/shares/docs", "snaps": []string{"keelnas-20261101-000000", "keelnas-20261102-010000"}, "current": true}, &e); err != nil || e.Bytes != 1000+7+500 {
		t.Errorf("estimate %d %v", e.Bytes, err)
	}
	z.w.mu.Lock()
	calls := strings.Join(z.calls, "\n")
	z.w.mu.Unlock()
	if !strings.Contains(calls, "zfs send -n -P -L -c tank/shares/docs@keelnas-20261101-000000\n") ||
		!strings.Contains(calls, "zfs send -n -P -L -c -i tank/shares/docs@keelnas-20261101-000000 tank/shares/docs@keelnas-20261102-010000") {
		t.Errorf("estimate calls:\n%s", calls)
	}
	// a resume token for another dataset is refused
	wire := fakeWire(t, z, z)
	wire.tokTo["1-abc"] = "tank/old@x"
	if err := mvCall(ctx, src, "GET", "/backup/v1/send?ds=tank/shares/docs&resume=1-abc", nil, nil); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("resume for another dataset: %v", err)
	}
	if err := mvCall(ctx, src, "GET", "/backup/v1/send?ds=tank/shares/docs&to=-n", nil, nil); err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("an option as a snapshot: %v", err)
	}
	_ = s
}

// moveTarget: an empty keelNAS with a pool.
func moveTarget(t *testing.T) (*Server, *mzfs, *httptest.Server, *sys.Fake) {
	s, w, f, ts := newTestServer(t)
	s.syncJobs = true
	z := newMZ(w)
	if c, m := do(t, ts, "POST", "/v1/storage", `{"disks":["vtbd1"]}`); c != 200 {
		t.Fatal(c, m)
	}
	return s, z, ts, f
}

func planOf(t *testing.T, ts *httptest.Server, body string) movePlan {
	t.Helper()
	c, m := do(t, ts, "POST", "/v1/move/plan", body)
	if c != 200 {
		t.Fatalf("plan %d %v", c, m)
	}
	b, _ := json.Marshal(m)
	var p movePlan
	json.Unmarshal(b, &p)
	return p
}

func TestMoveFlow(t *testing.T) {
	_, sz, sts := moveSource(t)
	_, line := newToken(t, sts, `{"host":"127.0.0.1"}`)
	ds, dz, dts, df := moveTarget(t)
	wire := fakeWire(t, sz, dz)

	// pair: what the source has, the default selection
	c, m := do(t, dts, "POST", "/v1/move/pair", `{"token":"`+line+`"}`)
	if c != 200 || fmt.Sprint(m["default"]) != "[tank/luns/vol0 tank/shares/docs]" || m["source"].(map[string]any)["secret"] != nil {
		t.Fatalf("pair %d %v", c, m)
	}
	if c, _ := do(t, dts, "POST", "/v1/move/pair", `{"token":"`+line[:len(line)-64]+strings.Repeat("0", 64)+`"}`); c != 502 {
		t.Errorf("wrong pin: %d", c)
	}
	// the dry plan: the default is the shared datasets and the LUN, all snapshots
	p := planOf(t, dts, `{"token":"`+line+`"}`)
	if !p.OK || len(p.Items) != 2 || len(p.Items[1].Snaps) != 4 || fmt.Sprint(p.NotTaken) != "[tank/old]" || len(p.Users) != 2 ||
		fmt.Sprint(p.PasswordsNeeded) != "[alice bob]" || p.Retention.Daily != 14 || len(p.LUNs) != 1 || p.Shares[0].Dataset != "tank/shares/docs" {
		t.Fatalf("plan %+v", p)
	}
	// pick two of docs' snapshots, none of the volume's; the volume's stream breaks once
	wire.breaks["tank/luns/vol0"] = 1
	body := `{"token":"` + line + `","items":[{"dataset":"tank/shares/docs","snapshots":"pick","pick":["keelnas-20261102-010000","keelnas-20261101-000000"]},{"dataset":"tank/luns/vol0","snapshots":"none"}]}`
	c, m = do(t, dts, "POST", "/v1/moves", body)
	if c != 200 || m["state"] != "received" || m["source"].(map[string]any)["secret"] != nil {
		t.Fatalf("start %d %v", c, m)
	}
	id := m["id"].(string)
	task := ds.mvGet(id)
	end := task.Items[0].End
	if !strings.HasPrefix(end, "keelmove-"+id+"-") || task.Items[1].End == "" {
		t.Fatalf("end %+v", task.Items)
	}
	want := []string{
		"-L -c tank/shares/docs@keelnas-20261101-000000",
		"-L -c -i tank/shares/docs@keelnas-20261101-000000 tank/shares/docs@keelnas-20261102-010000",
		"-L -c -i tank/shares/docs@keelnas-20261102-010000 tank/shares/docs@" + end,
		"-L tank/luns/vol0@" + task.Items[1].End, // broken here
		"-t 1-tok-0",                             // resumed
	}
	if strings.Join(wire.sends, "\n") != strings.Join(want, "\n") {
		t.Errorf("sends:\n%s\nwant\n%s", strings.Join(wire.sends, "\n"), strings.Join(want, "\n"))
	}
	if task.Bytes == 0 || task.Estimate != 4000 || task.Items[0].Bytes == 0 {
		t.Errorf("bytes %d estimate %d", task.Bytes, task.Estimate)
	}
	// received: snapshots and classes here, users with the source's uid, the retention;
	// shares and the iSCSI target not yet
	dz.w.mu.Lock()
	var got []string
	for _, x := range dz.snaps["tank/shares/docs"] {
		got = append(got, x.name+":"+x.class)
	}
	dz.w.mu.Unlock()
	if strings.Join(got, " ") != "keelnas-20261101-000000:daily keelnas-20261102-010000:hourly "+end+":" {
		t.Errorf("target snapshots %v", got)
	}
	st := ds.State()
	if u := st.User("alice"); u == nil || u.UID != 2001 || st.User("bob").UID != 2002 || st.Snapshots != (Retention{48, 14, 8}) {
		t.Errorf("users %+v retention %+v", st.Users, st.Snapshots)
	}
	if len(st.Shares) != 0 || len(st.LUNs) != 0 {
		t.Errorf("shares or LUNs on before finish: %+v %+v", st.Shares, st.LUNs)
	}
	if b, _ := df.ReadFile(CtlConf); strings.Contains(string(b), "vol0") {
		t.Errorf("iSCSI target exported before finish:\n%s", b)
	}
	if c, m := do(t, dts, "GET", "/v1/jobs", ``); c != 200 || !strings.Contains(fmt.Sprint(m), "kind:move") {
		t.Errorf("jobs %v", m)
	}
	// a second move while this one waits is fine, but not into the same names
	if p := planOf(t, dts, `{"token":"`+line+`"}`); p.OK {
		t.Errorf("same names again: %+v", p)
	}
	// finish: read-write, mounted, shares and the target on, end snapshots gone on both sides
	c, m = do(t, dts, "POST", "/v1/moves/"+id+"/finish", ``)
	if c != 200 || m["state"] != "done" {
		t.Fatalf("finish %d %v", c, m)
	}
	st = ds.State()
	if sh := st.Share("docs"); sh == nil || sh.Dataset != "tank/shares/docs" || fmt.Sprint(sh.RW, sh.RO) != "[alice] [bob]" || st.LUN("vol0") == nil || st.LUN("vol0").SizeGiB != 2 || !st.Ours("tank/shares/docs") {
		t.Errorf("after finish %+v %+v", st.Shares, st.LUNs)
	}
	if b, _ := df.ReadFile(CtlConf); !strings.Contains(string(b), IQN("keelnas", "vol0")) {
		t.Errorf("iSCSI target not on after finish:\n%s", b)
	}
	dz.w.mu.Lock()
	dcalls := strings.Join(dz.calls, "\n")
	left := len(dz.snaps["tank/shares/docs"])
	dz.w.mu.Unlock()
	for _, w := range []string{"zfs inherit readonly tank/shares/docs", "zfs set mountpoint=/shares/docs tank/shares/docs", "zfs mount tank/shares/docs", "zfs inherit readonly tank/luns/vol0"} {
		if !strings.Contains(dcalls, w) {
			t.Errorf("no %q in\n%s", w, dcalls)
		}
	}
	if left != 2 {
		t.Errorf("target kept %d snapshots", left)
	}
	sz.w.mu.Lock()
	for d, l := range sz.snaps {
		for _, x := range l {
			if strings.HasPrefix(x.name, MovePrefix) {
				t.Errorf("source kept %s@%s", d, x.name)
			}
		}
	}
	sz.w.mu.Unlock()
	if c, _ := do(t, dts, "POST", "/v1/moves/"+id+"/finish", ``); c != 409 {
		t.Errorf("finish twice: %d", c)
	}
	if c, _ := do(t, dts, "DELETE", "/v1/moves/"+id, ``); c != 200 {
		t.Errorf("forget: %d", c)
	}
}

func TestMoveRefusals(t *testing.T) {
	ss, sz, sts := moveSource(t)
	_, line := newToken(t, sts, `{"host":"127.0.0.1"}`)
	// a keelAuth group on the source
	ss.mu.Lock()
	ss.st.Directory = &Directory{Users: []DirUser{}, Groups: []DirGroup{{Name: "staff", GID: 70000}}}
	ss.mu.Unlock()
	ds, dz, dts, _ := moveTarget(t)
	wire := fakeWire(t, sz, dz)
	// the target is not empty: a share docs, carol with alice's uid, another group with staff's gid
	for _, r := range [][3]string{
		{"POST", "/v1/users", `{"name":"carol","password":"pw"}`},
		{"POST", "/v1/shares", `{"name":"docs","pool":"tank","rw":["carol"]}`},
	} {
		if c, m := do(t, dts, r[0], r[1], r[2]); c != 200 {
			t.Fatalf("%s: %d %v", r[1], c, m)
		}
	}
	dz.w.mu.Lock()
	dz.groups = "keelnas:*:2000:\nmedia:*:70000:\n"
	dz.free = 1 << 20
	dz.w.mu.Unlock()
	p := planOf(t, dts, `{"token":"`+line+`"}`)
	kinds := map[string][]string{}
	for _, x := range p.Problems {
		kinds[x.Kind] = append(kinds[x.Kind], x.Text)
	}
	if p.OK || len(kinds["dataset"]) != 1 || len(kinds["share"]) != 1 || len(kinds["uid"]) != 1 || len(kinds["gid"]) != 1 || len(kinds["space"]) != 0 {
		t.Fatalf("problems %v", kinds)
	}
	if !strings.Contains(kinds["uid"][0], "uid 2001 is alice on the source and carol here") || !strings.Contains(kinds["gid"][0], "gid 70000 is keelAuth group staff on the source and media here: keelAuth groups are never remapped") {
		t.Errorf("%v", kinds)
	}
	// every problem has its code and arguments next to the text
	codes := map[string]string{}
	for _, x := range p.Problems {
		codes[x.Code] = strings.Join(x.Args, "|")
		if x.Text != mvMsg(x.Code, toAny(x.Args)...).Text {
			t.Errorf("problem %+v: text and code differ", x)
		}
	}
	if codes["uid.id"] != "2001|alice|carol" || codes["gid.kaid"] != "70000|staff|media" || codes["share.exists"] != "docs" || codes["dataset.exists"] != "tank/shares/docs" {
		t.Errorf("codes %v", codes)
	}
	if c, m := do(t, dts, "POST", "/v1/moves", `{"token":"`+line+`"}`); c != 409 || !strings.Contains(m["error"].(string), "share docs exists here") {
		t.Errorf("start %d %v", c, m)
	}
	// renamed, without the iSCSI volume: only the people clash
	body := `{"token":"` + line + `","items":[{"dataset":"tank/shares/docs","rename":"docs2"}]}`
	p = planOf(t, dts, body)
	if len(p.Problems) != 2 || p.Items[0].Target != "tank/shares/docs2" || p.Shares[0].Name != "docs2" {
		t.Errorf("renamed %+v", p)
	}
	// no people clash: a target that has nobody; space: refused, says how much is missing
	ds2, dz2, dts2, _ := moveTarget(t)
	fakeWire(t, sz, dz2)
	_ = ds
	_ = wire
	dz2.w.mu.Lock()
	dz2.groups = "keelnas:*:2000:\nstaff:*:70000:\n"
	dz2.free = 2000
	dz2.w.mu.Unlock()
	p = planOf(t, dts2, `{"token":"`+line+`","items":[{"dataset":"tank/shares/docs"}]}`)
	// 4 snapshots × 1000 + 500 written since the last = 4500, a tenth more 4950, 2000 free
	if p.OK || len(p.Problems) != 1 || p.Problems[0].Kind != "space" || p.Estimate != 4500 || p.Missing != 2950 || !strings.Contains(p.Problems[0].Text, "missing") {
		t.Fatalf("space %+v", p)
	}
	if c, m := do(t, dts2, "POST", "/v1/moves", `{"token":"`+line+`","items":[{"dataset":"tank/shares/docs"}]}`); c != 409 || !strings.Contains(m["error"].(string), "not enough space") {
		t.Errorf("start %d %v", c, m)
	}
	// the dry estimate fits, the exact one (with the end snapshot) does not: refused after
	// the end snapshot, which the source drops again
	dz2.w.mu.Lock()
	dz2.free = 1000000
	dz2.w.mu.Unlock()
	sz.w.mu.Lock()
	sz.w.mu.Unlock()
	oldSend := sz.w.extra
	sz.w.extra = func(line string, a []string) (string, error, bool) {
		if strings.HasPrefix(line, "zfs send -n -P ") && strings.Contains(line, "@keelmove-") {
			return "size\t5000000\n", nil, true
		}
		return oldSend(line, a)
	}
	c, m := do(t, dts2, "POST", "/v1/moves", `{"token":"`+line+`","items":[{"dataset":"tank/shares/docs","snapshots":"none"}]}`)
	if c != 200 || m["state"] != "failed" || !strings.Contains(m["error"].(string), "not enough space") || !strings.Contains(m["error"].(string), "missing") {
		t.Fatalf("exact estimate %d %v", c, m)
	}
	sz.w.mu.Lock()
	for _, x := range sz.snaps["tank/shares/docs"] {
		if strings.HasPrefix(x.name, MovePrefix) {
			t.Errorf("end snapshot left on the source: %s", x.name)
		}
	}
	sz.w.mu.Unlock()
	if st := ds2.State(); len(st.Users) != 0 {
		t.Errorf("users made by a refused move: %+v", st.Users)
	}
	// cancel it: nothing left here
	if c, m := do(t, dts2, "POST", "/v1/moves/"+m["id"].(string)+"/cancel", ``); c != 200 || m["state"] != "cancelled" {
		t.Errorf("cancel %d %v", c, m)
	}
}

// A task survives a restart of keelnasd: failed (the stream keeps breaking), then a new
// keelnasd on the same system disk continues it from where it was.
func TestMoveRestart(t *testing.T) {
	_, sz, sts := moveSource(t)
	_, line := newToken(t, sts, `{"host":"127.0.0.1"}`)
	ds, dz, dts, df := moveTarget(t)
	wire := fakeWire(t, sz, dz)
	oldR := mvRetries
	mvRetries = 1
	t.Cleanup(func() { mvRetries = oldR })
	wire.breaks["tank/shares/docs"] = 2 // both tries of the first step
	c, m := do(t, dts, "POST", "/v1/moves", `{"token":"`+line+`","items":[{"dataset":"tank/shares/docs","snapshots":"pick","pick":["keelnas-20261101-000000"]}]}`)
	if c != 200 || m["state"] != "failed" || !strings.Contains(m["error"].(string), "stream broke") {
		t.Fatalf("%d %v", c, m)
	}
	id := m["id"].(string)
	// a new keelnasd: the task is read back, marked running as if it had been cut off
	ds.mv.mu.Lock()
	ds.mv.tasks[0].State = "running"
	ds.mvSaveLocked()
	ds.mv.mu.Unlock()
	s2, err := NewServer(df, StatePath, "test", log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	s2.syncJobs = true
	s2.MoveResume()
	task := s2.mvGet(id)
	if task == nil || task.State != "received" || len(task.Items[0].Done) != 2 {
		t.Fatalf("after restart %+v", task)
	}
	// the broken step was resumed with its token, not sent again in full
	sends := strings.Join(wire.sends, "\n")
	if strings.Count(sends, "-L -c tank/shares/docs@keelnas-20261101-000000") != 1 || !strings.Contains(sends, "-t 1-tok-1") {
		t.Errorf("sends:\n%s", sends)
	}
}
