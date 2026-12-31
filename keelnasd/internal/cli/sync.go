package cli

// keelnas sync …: keeping this keelNAS in sync from another one, as its backup (docs/18).

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

type syncJob struct {
	ID     string `json:"id"`
	Source struct {
		Name string `json:"name"`
		Host string `json:"host"`
		Port int    `json:"port"`
	} `json:"source"`
	Every  int  `json:"every"`
	Hour   int  `json:"hour"`
	Paused bool `json:"paused"`
	Follow bool `json:"follow"`
	Keep   struct {
		Hourly int `json:"hourly"`
		Days   int `json:"days"`
		Months int `json:"months"`
	} `json:"keep"`
	Running bool  `json:"running"`
	Moved   int64 `json:"moved"`
	Status  struct {
		LastAt    string   `json:"last_at"`
		Error     string   `json:"error"`
		Untracked []string `json:"untracked"`
	} `json:"status"`
	BehindError string `json:"behind_error"`
	Items       []struct {
		Source string `json:"source"`
		Target string `json:"target"`
		Gone   bool   `json:"gone"`
		Snap   string `json:"snap"`
		At     string `json:"at"`
		Error  string `json:"error"`
		Behind *struct {
			Snapshots int   `json:"snapshots"`
			Written   int64 `json:"written"`
		} `json:"behind"`
	} `json:"items"`
}

func (c *CLI) printSync(j syncJob) {
	when := fmt.Sprintf("every day at %02d:00 UTC", j.Hour)
	if j.Every > 0 {
		when = fmt.Sprintf("every %d h", j.Every)
	}
	state := "in sync"
	switch {
	case j.Running:
		state = fmt.Sprintf("running (%d bytes)", j.Moved)
	case j.Paused:
		state = "paused"
	case j.Status.Error != "":
		state = "FAILED: " + j.Status.Error
	}
	last := j.Status.LastAt
	if last == "" {
		last = "never"
	}
	fmt.Fprintf(c.Out, "sync %s from %s (%s:%d), %s; keeps %d hourly, %d days, %d months; last complete %s; %s\n",
		j.ID, j.Source.Name, j.Source.Host, j.Source.Port, when, j.Keep.Hourly, j.Keep.Days, j.Keep.Months, last, state)
	for _, it := range j.Items {
		at := it.At
		if at == "" {
			at = "never"
		}
		line := fmt.Sprintf("  %-32s as of %s", it.Target, at)
		if it.Behind != nil {
			line += fmt.Sprintf(", behind %d snapshots, %d bytes", it.Behind.Snapshots, it.Behind.Written)
		}
		if it.Gone {
			line += " (no longer on the source)"
		}
		if it.Error != "" {
			line += "  ERROR: " + it.Error
		}
		fmt.Fprintln(c.Out, line)
	}
	if len(j.Status.Untracked) > 0 {
		fmt.Fprintf(c.Out, "  not taken: %v\n", j.Status.Untracked)
	}
	if j.BehindError != "" {
		fmt.Fprintf(c.Out, "  the source does not answer: %s\n", j.BehindError)
	}
}

func (c *CLI) sync(a args, sub string) error {
	need := func(n int) error {
		if len(a.pos) != n {
			return usageError{}
		}
		return nil
	}
	num := func(body map[string]any, flag, key string) error {
		if v, ok := a.flags[flag]; ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("--%s: a number", flag)
			}
			body[key] = n
		}
		return nil
	}
	printOne := func(b []byte) error {
		var j syncJob
		json.Unmarshal(b, &j)
		c.printSync(j)
		return nil
	}
	id := func() string { return "/v1/syncs/" + url.PathEscape(a.pos[1]) }
	switch sub {
	case "", "list":
		return c.get("/v1/syncs?behind=1", func(b []byte) error {
			var r struct {
				Syncs []syncJob `json:"syncs"`
			}
			json.Unmarshal(b, &r)
			if len(r.Syncs) == 0 {
				fmt.Fprintln(c.Out, "not keeping in sync from any keelNAS")
			}
			for _, j := range r.Syncs {
				c.printSync(j)
			}
			return nil
		})
	case "plan", "start":
		if err := need(2); err != nil {
			return err
		}
		body := map[string]any{"token": a.pos[1], "pool": a.flags["pool"], "adopt": a.flags["adopt"] != ""}
		if v := a.flags["items"]; v != "" {
			body["items"] = list(v)
		}
		if a.flags["no-follow"] != "" {
			body["follow"] = false
		}
		if err := num(body, "every", "every"); err != nil {
			return err
		}
		if err := num(body, "hour", "hour"); err != nil {
			return err
		}
		if sub == "start" {
			return c.call("POST", "/v1/syncs", body, printOne)
		}
		return c.call("POST", "/v1/sync/plan", body, func(b []byte) error {
			var p struct {
				OK     bool `json:"ok"`
				Source struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"source"`
				Estimate int64 `json:"estimate"`
				Free     int64 `json:"free"`
				Items    []struct {
					Source   string `json:"source"`
					Target   string `json:"target"`
					Mode     string `json:"mode"`
					Common   string `json:"common"`
					Drop     int    `json:"drop"`
					Estimate int64  `json:"estimate"`
				} `json:"items"`
				Problems []struct {
					Text string `json:"text"`
				} `json:"problems"`
				NotTaken []string `json:"not_taken"`
			}
			json.Unmarshal(b, &p)
			fmt.Fprintf(c.Out, "source %s (keelNAS %s): %d bytes to fetch, %d free here\n", p.Source.Name, p.Source.Version, p.Estimate, p.Free)
			for _, it := range p.Items {
				if it.Mode == "adopt" {
					fmt.Fprintf(c.Out, "  %s → %s: here already, goes on from %s (%d newer snapshots here go)\n", it.Source, it.Target, it.Common, it.Drop)
				} else {
					fmt.Fprintf(c.Out, "  %s → %s: new, %d bytes\n", it.Source, it.Target, it.Estimate)
				}
			}
			if len(p.NotTaken) > 0 {
				fmt.Fprintf(c.Out, "  not taken: %v\n", p.NotTaken)
			}
			for _, x := range p.Problems {
				fmt.Fprintf(c.Out, "  PROBLEM: %s\n", x.Text)
			}
			if p.OK {
				fmt.Fprintln(c.Out, "ok: keelnas sync start TOKEN … starts it")
			}
			return nil
		})
	case "run":
		if err := need(2); err != nil {
			return err
		}
		return c.call("POST", id()+"/run", nil, c.ok("sync "+a.pos[1]+" started"))
	case "pause", "resume":
		if err := need(2); err != nil {
			return err
		}
		return c.call("PUT", id(), map[string]any{"paused": sub == "pause"}, printOne)
	case "set":
		if err := need(2); err != nil {
			return err
		}
		body := map[string]any{}
		if err := num(body, "every", "every"); err != nil {
			return err
		}
		if err := num(body, "hour", "hour"); err != nil {
			return err
		}
		if v, ok := a.flags["follow"]; ok {
			body["follow"] = v == "on" || v == "1" || v == "yes"
		}
		_, h := a.flags["hourly"]
		_, d := a.flags["days"]
		_, m := a.flags["months"]
		if h || d || m {
			if !(h && d && m) {
				return fmt.Errorf("the keep rule is --hourly N --days N --months N together")
			}
			keep := map[string]any{}
			for _, k := range []string{"hourly", "days", "months"} {
				if err := num(keep, k, k); err != nil {
					return err
				}
			}
			body["keep"] = keep
		}
		return c.call("PUT", id(), body, printOne)
	case "add":
		if err := need(3); err != nil {
			return err
		}
		return c.call("POST", id()+"/items", map[string]any{"source": a.pos[2]}, printOne)
	case "drop":
		if err := need(3); err != nil {
			return err
		}
		p := id() + "/items?source=" + url.QueryEscape(a.pos[2])
		if a.flags["destroy"] != "" {
			p += "&destroy=1"
		}
		return c.call("DELETE", p, nil, printOne)
	case "promote":
		if err := need(2); err != nil {
			return err
		}
		return c.call("POST", id()+"/promote", map[string]any{"force": a.flags["force"] != "", "names": a.flags["names"] != ""}, func(b []byte) error {
			var r struct {
				Datasets int      `json:"datasets"`
				Notes    []string `json:"notes"`
				PW       []string `json:"passwords_needed"`
			}
			json.Unmarshal(b, &r)
			fmt.Fprintf(c.Out, "this keelNAS is the main one now: %d datasets\n", r.Datasets)
			for _, n := range r.Notes {
				fmt.Fprintln(c.Out, "  note:", n)
			}
			if len(r.PW) > 0 {
				fmt.Fprintf(c.Out, "  these users need a new password here: %v\n", r.PW)
			}
			return nil
		})
	case "stop":
		if err := need(2); err != nil {
			return err
		}
		p := id()
		if a.flags["destroy"] != "" {
			p += "?destroy=1"
		}
		return c.call("DELETE", p, nil, c.ok("sync "+a.pos[1]+" stopped"))
	case "served":
		return c.get("/v1/sync/served", func(b []byte) error {
			var r struct {
				Served []struct {
					Name     string `json:"name"`
					Token    string `json:"token"`
					At       string `json:"at"`
					Datasets int    `json:"datasets"`
				} `json:"served"`
			}
			json.Unmarshal(b, &r)
			if len(r.Served) == 0 {
				fmt.Fprintln(c.Out, "no keelNAS keeps itself in sync from this one")
			}
			for _, x := range r.Served {
				fmt.Fprintf(c.Out, "%s (token %s): last fetched %s, %d datasets\n", x.Name, x.Token, x.At, x.Datasets)
			}
			return nil
		})
	}
	return usageError{}
}
