package nas

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func syncsOf(t *testing.T, ts *httptest.Server) []syncJobView {
	t.Helper()
	c, m := do(t, ts, "GET", "/v1/syncs", "")
	if c != 200 {
		t.Fatalf("syncs %d %v", c, m)
	}
	b, _ := json.Marshal(m["syncs"])
	var l []syncJobView
	json.Unmarshal(b, &l)
	return l
}

func snapNames(z *mzfs, ds string) []string {
	z.w.mu.Lock()
	defer z.w.mu.Unlock()
	var l []string
	for _, x := range z.snaps[ds] {
		l = append(l, x.name)
	}
	return l
}

func points(l []string) []string {
	return slices.DeleteFunc(slices.Clone(l), func(n string) bool { return !strings.HasPrefix(n, MovePrefix) })
}

// The whole life of a job: plan, first run (full + -I), a second run (-I from the last point,
// the older point gone on both sides, the hold moved), a new share that joins, one that is
// gone, the alerts on both sides, promote.
func TestSyncFlow(t *testing.T) {
	ss, sz, sts := moveSource(t)
	_, line := newToken(t, sts, `{"host":"127.0.0.1"}`)
	ds, dz, dts, _ := moveTarget(t)
	wire := fakeWire(t, sz, dz)
	now := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	ss.Now, ds.Now = func() time.Time { return now }, func() time.Time { return now }

	c, m := do(t, dts, "POST", "/v1/sync/plan", `{"token":"`+line+`"}`)
	if c != 200 || m["ok"] != true || len(m["items"].([]any)) != 2 || m["source"].(map[string]any)["secret"] != nil {
		t.Fatalf("plan %d %v", c, m)
	}
	c, m = do(t, dts, "POST", "/v1/syncs", `{"token":"`+line+`","every":1}`)
	if c != 200 {
		t.Fatalf("start %d %v", c, m)
	}
	id := m["id"].(string)
	l := syncsOf(t, dts)
	if len(l) != 1 || l[0].Status.Error != "" || l[0].Status.LastAt == "" || l[0].Source.Secret != "" || len(l[0].Items) != 2 {
		t.Fatalf("after the first run: %+v", l)
	}
	// the first run: full to the oldest snapshot, -I to the point; everything is here
	want := []string{"-L -c tank/shares/docs@keelnas-20261101-000000"}
	got := []string{}
	wire.mu.Lock()
	for _, x := range wire.sends {
		if strings.Contains(x, "tank/shares/docs@") {
			got = append(got, x)
		}
	}
	wire.mu.Unlock()
	if len(got) != 2 || got[0] != want[0] || !strings.HasPrefix(got[1], "-L -c -I tank/shares/docs@keelnas-20261101-000000 tank/shares/docs@keelmove-"+id+"-") {
		t.Fatalf("sends %q", got)
	}
	here := snapNames(dz, "tank/shares/docs")
	if len(here) != 5 || len(points(here)) != 1 {
		t.Fatalf("snapshots here %v", here)
	}
	p1 := points(here)[0]
	if sp := points(snapNames(sz, "tank/shares/docs")); len(sp) != 1 || sp[0] != p1 {
		t.Fatalf("points on the source %v, here %s", sp, p1)
	}
	sz.w.mu.Lock()
	_, i := sz.find("tank/shares/docs@" + p1)
	held := sz.snaps["tank/shares/docs"][i].held
	sz.w.mu.Unlock()
	if !held {
		t.Error("the point is not held on the source")
	}
	dz.w.mu.Lock()
	_, i = dz.find("tank/shares/docs@keelnas-20261102-010000")
	class := dz.snaps["tank/shares/docs"][i].class
	mp := dz.w.mps["tank/shares/docs"]
	dz.w.mu.Unlock()
	if class != "hourly" || mp != "/sync/tank/shares/docs" {
		t.Errorf("class %q, mountpoint %q", class, mp)
	}
	// nothing is shared here, the settings came along
	st := ds.State()
	if len(st.Shares) != 0 || len(st.LUNs) != 0 || st.Syncs[0].Settings == nil || len(st.Syncs[0].Settings.Shares) != 1 {
		t.Fatalf("state after the first run: shares %v, settings %+v", st.Shares, st.Syncs[0].Settings)
	}
	// the source knows who fetches
	if sv := ss.servedList(); len(sv) != 1 || sv[0].Task != id || sv[0].Datasets != 2 {
		t.Fatalf("served %+v", sv)
	}

	// a second run an hour later: a new hourly snapshot and a new share on the source
	now = now.Add(time.Hour)
	if c, m := do(t, sts, "POST", "/v1/shares", `{"name":"plans","pool":"tank","rw":["alice"]}`); c != 200 {
		t.Fatal(c, m)
	}
	sz.w.mu.Lock()
	sz.addSnap("tank/shares/docs", "keelnas-20261103-010000", "hourly")
	sz.w.mu.Unlock()
	wire.mu.Lock()
	wire.sends = nil
	wire.mu.Unlock()
	ds.Tick(now.Add(5*time.Minute), nil, nil)
	l = syncsOf(t, dts)
	if l[0].Status.Error != "" || len(l[0].Items) != 3 {
		t.Fatalf("second run: %+v", l[0])
	}
	here = snapNames(dz, "tank/shares/docs")
	p2 := points(here)
	if len(p2) != 1 || p2[0] == p1 || !slices.Contains(here, "keelnas-20261103-010000") {
		t.Fatalf("after the second run here: %v", here)
	}
	if sp := points(snapNames(sz, "tank/shares/docs")); len(sp) != 1 || sp[0] != p2[0] {
		t.Fatalf("points on the source after the second run: %v", sp)
	}
	wire.mu.Lock()
	inc := slices.ContainsFunc(wire.sends, func(x string) bool {
		return x == "-L -c -I tank/shares/docs@"+p1+" tank/shares/docs@"+p2[0]
	})
	wire.mu.Unlock()
	if !inc {
		t.Fatalf("no -I from the last point: %q", wire.sends)
	}
	if _, ok := dz.w.datasets["tank/shares/plans"]; !ok {
		t.Error("the new share did not join")
	}
	if len(ds.State().Syncs[0].Settings.Shares) != 2 {
		t.Error("the settings were not read again")
	}

	// without follow a new share is counted and both sides say so
	if c, m := do(t, dts, "PUT", "/v1/syncs/"+id, `{"follow":false,"keep":{"hourly":10,"days":60,"months":24}}`); c != 200 {
		t.Fatal(c, m)
	}
	if c, m := do(t, sts, "POST", "/v1/shares", `{"name":"late","pool":"tank","rw":["alice"]}`); c != 200 {
		t.Fatal(c, m)
	}
	if c, m := do(t, dts, "POST", "/v1/syncs/"+id+"/run", ""); c != 200 {
		t.Fatal(c, m)
	}
	hasAlert := func(s *Server, code string) bool {
		a, _ := s.alerts(nil)
		return slices.ContainsFunc(a, func(x Alert) bool { return x.Code == code })
	}
	if !hasAlert(ds, "sync_untracked") || !hasAlert(ss, "sync_not_covered") {
		t.Error("the share that is not taken is not reported")
	}
	if k := ds.State().Syncs[0].keep(); k.Days != 60 {
		t.Errorf("the keep rule was changed by a run: %+v", k)
	}
	if c, m := do(t, dts, "POST", "/v1/syncs/"+id+"/items", `{"source":"tank/shares/late"}`); c != 200 {
		t.Fatal(c, m)
	}
	// a share deleted on the source stays here, marked
	if c, m := do(t, sts, "DELETE", "/v1/shares/plans?purge=1", ""); c != 200 {
		t.Fatal(c, m)
	}
	if c, m := do(t, dts, "POST", "/v1/syncs/"+id+"/run", ""); c != 200 {
		t.Fatal(c, m)
	}
	l = syncsOf(t, dts)
	gone := 0
	for _, it := range l[0].Items {
		if it.Gone {
			gone++
			if it.Source != "tank/shares/plans" {
				t.Errorf("gone: %s", it.Source)
			}
		}
	}
	if _, ok := dz.w.datasets["tank/shares/plans"]; gone != 1 || !ok || l[0].Status.Error != "" || hasAlert(ds, "sync_untracked") {
		t.Fatalf("after the delete on the source: gone %d, here %v, %+v", gone, ok, l[0].Status)
	}

	// two days without a run: both sides say so
	if hasAlert(ds, "sync_stale") || hasAlert(ss, "sync_not_fetched") {
		t.Error("stale too early")
	}
	now = now.Add(49 * time.Hour)
	if !hasAlert(ds, "sync_stale") || !hasAlert(ss, "sync_not_fetched") {
		t.Error("two days without a run are not reported")
	}

	// promote: behind (the fake says 500 bytes written) refuses; force goes through
	if c, m := do(t, dts, "POST", "/v1/syncs/"+id+"/promote", `{}`); c != 409 || !strings.Contains(fmt.Sprint(m["error"]), "behind") {
		t.Fatalf("promote while behind: %d %v", c, m)
	}
	c, m = do(t, dts, "POST", "/v1/syncs/"+id+"/promote", `{"force":true}`)
	if c != 200 {
		t.Fatalf("promote %d %v", c, m)
	}
	st = ds.State()
	if len(st.Syncs) != 0 || st.Share("docs") == nil || st.Share("late") == nil || st.Share("plans") != nil || !st.Ours("tank/shares/plans") || st.LUN("vol0") == nil || st.User("alice") == nil {
		t.Fatalf("after promote: %+v", st)
	}
	if sh := st.Share("docs"); sh.Dataset != "tank/shares/docs" || fmt.Sprint(sh.RW) != "[alice]" || !st.Ours("tank/shares/docs") {
		t.Errorf("share docs after promote: %+v", sh)
	}
	if st.Snapshots.Hourly != 48 {
		t.Errorf("retention after promote: %+v", st.Snapshots)
	}
	if p := points(snapNames(dz, "tank/shares/docs")); len(p) != 0 {
		t.Errorf("points left here: %v", p)
	}
	if p := points(snapNames(sz, "tank/shares/docs")); len(p) != 0 {
		t.Errorf("points left on the source: %v", p)
	}
	if len(ss.servedList()) != 0 {
		t.Error("the source still expects the target")
	}
	dz.w.mu.Lock()
	mp = dz.w.mps["tank/shares/docs"]
	dz.w.mu.Unlock()
	if mp != "/shares/docs" {
		t.Errorf("mountpoint after promote: %s", mp)
	}
}

// A finished move goes on as a sync: the dataset is rolled back to the newest snapshot both
// sides have, its share here goes; without "adopt" the plan refuses.
func TestSyncAdoptAndKeep(t *testing.T) {
	_, sz, sts := moveSource(t)
	_, line := newToken(t, sts, `{"host":"127.0.0.1"}`)
	ds, dz, dts, _ := moveTarget(t)
	wire := fakeWire(t, sz, dz)
	c, m := do(t, dts, "POST", "/v1/moves", `{"token":"`+line+`","items":[{"dataset":"tank/shares/docs"}]}`)
	if c != 200 {
		t.Fatal(c, m)
	}
	mid := m["id"].(string)
	if c, m := do(t, dts, "POST", "/v1/moves/"+mid+"/finish", ""); c != 200 {
		t.Fatal(c, m)
	}
	// the copy here lives on: a snapshot of its own
	dz.w.mu.Lock()
	dz.addSnap("tank/shares/docs", "keelnas-20261109-000000", "daily")
	dz.w.mu.Unlock()
	body := `{"token":"` + line + `","items":["tank/shares/docs"]`
	c, m = do(t, dts, "POST", "/v1/sync/plan", body+`}`)
	if c != 200 || m["ok"] != false || !strings.Contains(fmt.Sprint(m["problems"]), "sync.adopt") {
		t.Fatalf("plan without adopt: %d %v", c, m)
	}
	if c, _ := do(t, dts, "POST", "/v1/syncs", body+`}`); c != 409 {
		t.Fatalf("start without adopt: %d", c)
	}
	c, m = do(t, dts, "POST", "/v1/syncs", body+`,"adopt":true}`)
	if c != 200 {
		t.Fatalf("start with adopt: %d %v", c, m)
	}
	l := syncsOf(t, dts)
	if l[0].Status.Error != "" || l[0].Items[0].Adopt {
		t.Fatalf("adopted: %+v", l[0])
	}
	here := snapNames(dz, "tank/shares/docs")
	if slices.Contains(here, "keelnas-20261109-000000") || len(points(here)) != 1 {
		t.Errorf("snapshots here after the adoption: %v", here)
	}
	dz.w.mu.Lock()
	calls := strings.Join(dz.calls, "\n")
	dz.w.mu.Unlock()
	if !strings.Contains(calls, "zfs rollback -r tank/shares/docs@keelnas-20261102-013000") || !strings.Contains(calls, "zfs set readonly=on tank/shares/docs") {
		t.Errorf("no rollback to the common snapshot:\n%s", calls)
	}
	if ds.State().Share("docs") != nil {
		t.Error("the share here is still on")
	}
	wire.mu.Lock()
	last := wire.sends[len(wire.sends)-1]
	wire.mu.Unlock()
	if !strings.HasPrefix(last, "-L -c -I tank/shares/docs@keelnas-20261102-013000 ") {
		t.Errorf("the adoption sent %q", last)
	}
	// only the one dataset was asked for: the LUN is left out on purpose, no alert
	if a, _ := ds.alerts(nil); slices.ContainsFunc(a, func(x Alert) bool { return x.Code == "sync_untracked" }) {
		t.Error("a dataset left out on purpose is reported")
	}
	if c, m := do(t, dts, "DELETE", "/v1/syncs/"+l[0].ID, ""); c != 200 {
		t.Fatal(c, m)
	}
	if _, ok := dz.w.datasets["tank/shares/docs"]; !ok || len(ds.State().Syncs) != 0 {
		t.Error("stop took the copy away")
	}

	// a move that has received everything is kept in sync instead of finished
	c, m = do(t, dts, "POST", "/v1/moves", `{"token":"`+line+`","items":[{"dataset":"tank/luns/vol0"}]}`)
	if c != 200 {
		t.Fatal(c, m)
	}
	mid = m["id"].(string)
	c, m = do(t, dts, "POST", "/v1/moves/"+mid+"/keep", `{"every":6}`)
	if c != 200 {
		t.Fatalf("keep %d %v", c, m)
	}
	l = syncsOf(t, dts)
	if len(l) != 1 || l[0].Status.Error != "" || l[0].Every != 6 || l[0].Items[0].Target != "tank/luns/vol0" {
		t.Fatalf("kept: %+v", l)
	}
	if p := points(snapNames(dz, "tank/luns/vol0")); len(p) != 1 || !strings.HasPrefix(p[0], MovePrefix+l[0].ID+"-") {
		t.Errorf("points here after keep: %v", p)
	}
	if p := points(snapNames(sz, "tank/luns/vol0")); len(p) != 1 {
		t.Errorf("points on the source after keep (the move's end snapshot must be gone): %v", p)
	}
	if st := ds.State(); st.LUN("vol0") != nil {
		t.Error("the iSCSI target is on while it is kept in sync")
	}
	if _, mm := do(t, dts, "GET", "/v1/moves/"+mid, ""); mm["state"] != "done" {
		t.Errorf("the move is %v", mm["state"])
	}
}

func TestSyncPrunePlan(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	at := func(s string) int64 {
		x, _ := time.Parse("2006-01-02 15", s)
		return x.Unix()
	}
	l := []syncSnap{
		{Name: "d-2025-10-01", Class: "daily", Time: at("2025-10-01 00")}, // older than 12 months
		{Name: "d-2026-02-01", Class: "daily", Time: at("2026-02-01 00")}, // first of its month
		{Name: "d-2026-02-02", Class: "daily", Time: at("2026-02-02 00")},
		{Name: "w-2026-11-02", Class: "weekly", Time: at("2026-11-02 00")}, // first of November
		{Name: "d-2026-11-20", Class: "daily", Time: at("2026-11-20 00")},
		{Name: "manual", Time: at("2026-01-05 00")},
		{Name: "keelmove-ab-old", Time: at("2026-12-30 00")},
		{Name: "d-2026-12-10", Class: "daily", Time: at("2026-12-10 00")}, // within 30 days
		{Name: "h-1", Class: "hourly", Time: at("2026-12-31 09")},
		{Name: "h-2", Class: "hourly", Time: at("2026-12-31 10")},
		{Name: "h-3", Class: "hourly", Time: at("2026-12-31 11")},
		{Name: "keelmove-ab-new", Time: at("2026-12-31 12")},
	}
	got := fmt.Sprint(SyncPrunePlan(l, SyncKeep{Hourly: 2, Days: 30, Months: 12}, now, "keelmove-ab-new"))
	if want := "[d-2025-10-01 d-2026-02-02 d-2026-11-20 keelmove-ab-old h-1]"; got != want {
		t.Errorf("plan %s, want %s", got, want)
	}
	// the newest stays whatever it is
	if got := SyncPrunePlan(l[:9], SyncKeep{Hourly: 0, Days: 1, Months: 0}, now, ""); slices.Contains(got, "h-1") {
		t.Errorf("the newest snapshot is in the plan: %v", got)
	}
}
