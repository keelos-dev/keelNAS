package cli

// keelnas move pick … / browse / select / check / changes / rerun / resend: mode 2 of a move
// (docs/09 §5, §6): picked folders and files of one share of another keelNAS.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// movePick handles the mode-2 subcommands; ok=false: not one of them.
func (c *CLI) movePick(a args, sub string) (bool, error) {
	need := func(n int) error {
		if len(a.pos) < n {
			return usageError{}
		}
		return nil
	}
	id := func() string { return url.PathEscape(a.pos[1]) }
	selBody := func() map[string]any {
		return map[string]any{"paths": a.pos[2:], "share": a.flags["share"], "pool": a.flags["pool"], "owner": a.flags["owner"]}
	}
	switch sub {
	case "pick":
		if err := need(3); err != nil || len(a.pos) != 3 {
			return true, usageError{}
		}
		return true, c.call("POST", "/v1/moves/pick", map[string]any{"token": a.pos[1], "dataset": a.pos[2]}, func(b []byte) error {
			var r struct {
				Move moveTask        `json:"move"`
				Tree json.RawMessage `json:"tree"`
			}
			if err := json.Unmarshal(b, &r); err != nil {
				return err
			}
			fmt.Fprintf(c.Out, "move %s: picking from %s on %s (snapshot %s)\n", r.Move.ID, r.Move.Pick.Dataset, r.Move.Source.Name, r.Move.Pick.Snap)
			if len(r.Tree) > 0 && string(r.Tree) != "null" {
				if err := c.printMoveTree(r.Tree); err != nil {
					return err
				}
			}
			fmt.Fprintf(c.Out, "next: keelnas move browse %s [PATH]; keelnas move select %s PATH… [--share S] [--owner U]\n", r.Move.ID, r.Move.ID)
			return nil
		})
	case "browse":
		if err := need(2); err != nil || len(a.pos) > 3 {
			return true, usageError{}
		}
		p := ""
		if len(a.pos) == 3 {
			p = a.pos[2]
		}
		return true, c.get("/v1/moves/"+id()+"/tree?path="+url.QueryEscape(p), c.printMoveTree)
	case "select", "pick-start":
		if err := need(3); err != nil {
			return true, err
		}
		if sub == "select" {
			return true, c.call("POST", "/v1/moves/"+id()+"/plan", selBody(), c.printPickPlan)
		}
		return true, c.call("POST", "/v1/moves/"+id()+"/start", selBody(), c.printMove)
	case "check", "rerun":
		if err := need(2); err != nil || len(a.pos) != 2 {
			return true, usageError{}
		}
		return true, c.call("POST", "/v1/moves/"+id()+"/"+sub, map[string]any{}, c.printMove)
	case "resend":
		if err := need(3); err != nil || len(a.pos) != 3 {
			return true, usageError{}
		}
		return true, c.call("POST", "/v1/moves/"+id()+"/resend", map[string]any{"path": a.pos[2]}, c.printMove)
	case "changes":
		if err := need(2); err != nil || len(a.pos) != 2 {
			return true, usageError{}
		}
		return true, c.get("/v1/moves/"+id()+"/changes", c.printChanges)
	}
	return false, nil
}

func (c *CLI) printMoveTree(b []byte) error {
	var r struct {
		Path     string `json:"path"`
		Counting bool   `json:"counting"`
		Entries  []struct {
			Name      string `json:"name"`
			Dir       bool   `json:"dir"`
			Link      bool   `json:"link"`
			Size      int64  `json:"size"`
			TreeSize  *int64 `json:"tree_size"`
			TreeFiles *int64 `json:"tree_files"`
			Counting  bool   `json:"counting"`
			Mtime     string `json:"mtime"`
		} `json:"entries"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "/%s\n", r.Path)
	t := c.table()
	fmt.Fprintln(t, "NAME\tKIND\tSIZE\tFILES\tMODIFIED")
	for _, e := range r.Entries {
		kind, sz, files := "file", size(e.Size), "-"
		switch {
		case e.Link:
			kind = "link"
		case e.Dir:
			kind = "dir"
			switch {
			case e.Counting:
				sz, files = "counting…", "counting…"
			case e.TreeSize != nil:
				sz, files = size(*e.TreeSize), fmt.Sprint(*e.TreeFiles)
			}
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", e.Name, kind, sz, files, e.Mtime)
	}
	if err := t.Flush(); err != nil {
		return err
	}
	if r.Truncated {
		fmt.Fprintln(c.Out, "(more entries than shown)")
	}
	if r.Counting {
		fmt.Fprintln(c.Out, "the source is still counting the sizes")
	}
	return nil
}

type pickItem struct {
	Path    string `json:"path"`
	Dir     bool   `json:"dir"`
	Size    int64  `json:"size"`
	Files   int64  `json:"files"`
	Done    bool   `json:"done"`
	Bytes   int64  `json:"bytes"`
	Resumed int    `json:"resumed"`
}

func (c *CLI) pickRows(items []pickItem) error {
	t := c.table()
	fmt.Fprintln(t, "PATH\tSIZE\tFILES\tDONE\tRECEIVED")
	for _, it := range items {
		fmt.Fprintf(t, "%s\t%s\t%d\t%s\t%s\n", it.Path, size(it.Size), it.Files, yes(it.Done), size(it.Bytes))
	}
	return t.Flush()
}

func (c *CLI) printPickPlan(b []byte) error {
	var p struct {
		OK       bool       `json:"ok"`
		Share    string     `json:"share"`
		NewShare bool       `json:"new_share"`
		Owner    string     `json:"owner"`
		Items    []pickItem `json:"items"`
		Selected int64      `json:"selected"`
		Need     int64      `json:"need"`
		Free     int64      `json:"free"`
		Problems []struct {
			Kind, Item, Text string
		} `json:"problems"`
		Notes []moveMsg `json:"notes"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if err := c.pickRows(p.Items); err != nil {
		return err
	}
	share := "share " + p.Share
	if p.NewShare {
		share = "new share " + p.Share
	}
	fmt.Fprintf(c.Out, "into %s (owner for unknown owners: %s): %s picked, %s needed, %s free\n", share, dash(p.Owner), size(p.Selected), size(p.Need), size(p.Free))
	c.printNotes(nil, p.Notes)
	for _, x := range p.Problems {
		fmt.Fprintf(c.Out, "refused (%s): %s\n", x.Kind, x.Text)
	}
	if !p.OK {
		return errors.New("the move cannot start")
	}
	fmt.Fprintln(c.Out, "ok: start it with keelnas move pick-start ID with the same paths and flags")
	return nil
}

type changeClass struct {
	Count   int   `json:"count"`
	Bytes   int64 `json:"bytes"`
	More    bool  `json:"more"`
	Entries []struct {
		Path string `json:"path"`
		Type string `json:"type"`
		Size int64  `json:"size"`
		Now  string `json:"now"`
		Tree bool   `json:"tree"`
	} `json:"entries"`
}

func (c *CLI) printChanges(b []byte) error {
	var r struct {
		Same    bool `json:"same"`
		Changes struct {
			From     string      `json:"from"`
			Added    changeClass `json:"added"`
			Modified changeClass `json:"modified"`
			Deleted  changeClass `json:"deleted"`
			MovedOut changeClass `json:"moved_out"`
			Dropped  int         `json:"dropped"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	if r.Same {
		fmt.Fprintln(c.Out, "the source and this keelNAS are the same")
		return nil
	}
	ch := r.Changes
	for _, x := range []struct {
		name, note string
		cl         changeClass
	}{
		{"added", "", ch.Added},
		{"modified", "", ch.Modified},
		{"deleted", " (a rerun deletes these here)", ch.Deleted},
		{"moved out of the selection", " (still on the source, where it says; a rerun deletes them here)", ch.MovedOut},
	} {
		fmt.Fprintf(c.Out, "%s: %d, %s%s\n", x.name, x.cl.Count, size(x.cl.Bytes), x.note)
		for _, e := range x.cl.Entries {
			s := "  " + e.Path
			if e.Tree {
				s += "/ (with all it holds)"
			}
			if e.Now != "" {
				s += " -> now " + e.Now
			}
			fmt.Fprintln(c.Out, s)
		}
		if x.cl.More {
			fmt.Fprintln(c.Out, "  …")
		}
	}
	if ch.Dropped > 0 {
		fmt.Fprintf(c.Out, "%d only read (atime), not counted as modified\n", ch.Dropped)
	}
	fmt.Fprintln(c.Out, "keelnas move rerun ID: take these over; keelnas move finish ID: leave it as it is")
	return nil
}

type pickCheck struct {
	OK    bool `json:"ok"`
	Items []struct {
		Path          string    `json:"path"`
		OK            bool      `json:"ok"`
		SrcFiles      int64     `json:"src_files"`
		SrcBytes      int64     `json:"src_bytes"`
		DstFiles      int64     `json:"dst_files"`
		DstBytes      int64     `json:"dst_bytes"`
		Problems      int       `json:"problems"`
		First         []moveMsg `json:"first"`
		HereOnly      int64     `json:"here_only"`
		HereOnlyBytes int64     `json:"here_only_bytes"`
		HereOnlyFirst []string  `json:"here_only_first"`
	} `json:"items"`
}

func (c *CLI) printPick(m moveTask) error {
	p := m.Pick
	fmt.Fprintf(c.Out, "picked from %s (snapshot %s) into share %s, %d reruns (%s fetched by them)\n", p.Dataset, dash(p.Snap), dash(p.Share), p.Runs, size(p.RerunBytes))
	if sn := m.SourceSnaps; sn != nil {
		if sn.Error != "" {
			fmt.Fprintf(c.Out, "the source's move snapshots: %s when last asked; now: %s\n", size(sn.Used), sn.Error)
		} else {
			fmt.Fprintf(c.Out, "the source's move snapshots (%d) hold %s there\n", sn.Count, size(sn.Used))
		}
	}
	if err := c.pickRows(p.Items); err != nil {
		return err
	}
	if ck := p.Check; ck != nil {
		if ck.OK {
			fmt.Fprintln(c.Out, "check: everything here as on the source")
		}
		for _, it := range ck.Items {
			if it.HereOnly > 0 {
				fmt.Fprintf(c.Out, "check %s: %d files (%s) only here, not in the source's snapshot (no problem; a rerun keeps them): %s\n",
					it.Path, it.HereOnly, size(it.HereOnlyBytes), strings.Join(it.HereOnlyFirst, ", "))
			}
			if it.OK {
				continue
			}
			fmt.Fprintf(c.Out, "check %s: %d problems (%d files %s there, %d files %s here); resend: keelnas move resend %s %s\n",
				it.Path, it.Problems, it.SrcFiles, size(it.SrcBytes), it.DstFiles, size(it.DstBytes), m.ID, it.Path)
			for _, x := range it.First {
				fmt.Fprintln(c.Out, "  "+x.Text)
			}
		}
	}
	if m.State == "received" {
		fmt.Fprintf(c.Out, "next: keelnas move changes %s; rerun %s; finish %s\n", m.ID, m.ID, m.ID)
	}
	if len(p.Snapshots) > 0 {
		fmt.Fprintf(c.Out, "snapshots made here before reruns: %s\n", strings.Join(p.Snapshots, ", "))
	}
	return nil
}
