package cli

// keelnas move …: moving another keelNAS's data here (docs/09), and this keelNAS's tokens
// for being moved from.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

func (c *CLI) move(a args, sub string) error {
	need := func(n int) error {
		if len(a.pos) != n {
			return usageError{}
		}
		return nil
	}
	moveBody := func() (map[string]any, error) {
		body := map[string]any{"token": a.pos[1], "pool": a.flags["pool"], "snapshots": a.flags["snapshots"], "remap": a.flags["remap"] != ""}
		if v := a.flags["items"]; v != "" {
			var items []map[string]any
			if err := json.Unmarshal([]byte(v), &items); err != nil {
				return nil, fmt.Errorf("--items: a JSON list of {dataset, snapshots, pick, rename}: %v", err)
			}
			body["items"] = items
		}
		return body, nil
	}
	id := func() string { return url.PathEscape(a.pos[1]) }
	if ok, err := c.movePick(a, sub); ok {
		return err
	}
	switch sub {
	case "token", "tokens":
		op := ""
		if len(a.pos) > 1 {
			op = a.pos[1]
		}
		switch op {
		case "", "list":
			return c.get("/v1/move/tokens", c.printMoveTokens)
		case "add":
			return c.call("POST", "/v1/move/tokens", map[string]any{"host": a.flags["host"], "allow": a.flags["allow"]}, func(b []byte) error {
				var r struct {
					ID    string `json:"id"`
					Token string `json:"token"`
				}
				json.Unmarshal(b, &r)
				fmt.Fprintf(c.Out, "token %s (shown only now; paste it on the other keelNAS):\n%s\n", r.ID, r.Token)
				return nil
			})
		case "del", "delete", "rm":
			if err := need(3); err != nil {
				return err
			}
			return c.call("DELETE", "/v1/move/tokens/"+url.PathEscape(a.pos[2]), nil, c.ok("revoked token "+a.pos[2]))
		}
	case "pair":
		if err := need(2); err != nil {
			return err
		}
		return c.call("POST", "/v1/move/pair", map[string]any{"token": a.pos[1]}, c.printMovePair)
	case "plan", "start":
		if err := need(2); err != nil {
			return err
		}
		body, err := moveBody()
		if err != nil {
			return err
		}
		if sub == "plan" {
			return c.call("POST", "/v1/move/plan", body, c.printMovePlan)
		}
		return c.call("POST", "/v1/moves", body, c.printMove)
	case "keep":
		if err := need(2); err != nil {
			return err
		}
		body := map[string]any{}
		for _, k := range []string{"every", "hour"} {
			if v, ok := a.flags[k]; ok {
				n, err := strconv.Atoi(v)
				if err != nil {
					return fmt.Errorf("--%s: a number", k)
				}
				body[k] = n
			}
		}
		return c.call("POST", "/v1/moves/"+id()+"/keep", body, func(b []byte) error {
			var j syncJob
			json.Unmarshal(b, &j)
			c.printSync(j)
			return nil
		})
	case "", "list":
		return c.get("/v1/moves", c.printMoves)
	case "status":
		if err := need(2); err != nil {
			return err
		}
		return c.get("/v1/moves/"+id(), c.printMove)
	case "finish", "cancel":
		if err := need(2); err != nil {
			return err
		}
		return c.call("POST", "/v1/moves/"+id()+"/"+sub, map[string]any{}, c.printMove)
	case "continue":
		if err := need(2); err != nil {
			return err
		}
		return c.call("POST", "/v1/moves/"+id()+"/start", map[string]any{}, c.printMove)
	case "forget":
		if err := need(2); err != nil {
			return err
		}
		return c.call("DELETE", "/v1/moves/"+id(), nil, c.ok("forgot move "+a.pos[1]))
	}
	return usageError{}
}

func (c *CLI) printMoveTokens(b []byte) error {
	var r struct {
		Tokens []struct {
			ID, Host, Allow, Created string
		} `json:"tokens"`
		Port      int    `json:"port"`
		Listening string `json:"listening"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	if r.Listening == "" {
		fmt.Fprintf(c.Out, "port %d: not listening (no token)\n", r.Port)
	} else {
		fmt.Fprintf(c.Out, "port %d: listening on %s\n", r.Port, r.Listening)
	}
	t := c.table()
	fmt.Fprintln(t, "ID\tHOST\tALLOW\tCREATED")
	for _, x := range r.Tokens {
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", x.ID, x.Host, dash(x.Allow), x.Created)
	}
	return t.Flush()
}

type moveDS struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Used      int64  `json:"used"`
	Share     string `json:"share"`
	LUN       string `json:"lun"`
	Snapshots []struct {
		Name string `json:"name"`
	} `json:"snapshots"`
}

func (c *CLI) printMovePair(b []byte) error {
	var r struct {
		Source struct {
			Name, Version, Host string
			Port                int
		} `json:"source"`
		Info struct {
			Datasets []moveDS `json:"datasets"`
		} `json:"info"`
		Default []string `json:"default"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "source %s (keelNAS %s) at %s:%d\n", r.Source.Name, r.Source.Version, r.Source.Host, r.Source.Port)
	t := c.table()
	fmt.Fprintln(t, "DATASET\tTYPE\tUSED\tSHARE/LUN\tSNAPSHOTS\tDEFAULT")
	for _, d := range r.Info.Datasets {
		def := false
		for _, x := range r.Default {
			def = def || x == d.Name
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%d\t%s\n", d.Name, d.Type, size(d.Used), dash(d.Share+d.LUN), len(d.Snapshots), yes(def))
	}
	return t.Flush()
}

type moveItem struct {
	Source   string   `json:"source"`
	Target   string   `json:"target"`
	Type     string   `json:"type"`
	Share    string   `json:"share"`
	LUN      string   `json:"lun"`
	Snaps    []string `json:"snaps"`
	Done     []string `json:"done"`
	Estimate int64    `json:"estimate"`
	Bytes    int64    `json:"bytes"`
	Remap    *struct {
		State                      string
		Files, Total, Owners, ACLs int64
		Redone                     int
	} `json:"remap"`
}

// moveRemap: the numbers a remap gives (docs/09 §11.9).
type moveRemap struct {
	Users, Groups []struct {
		Name     string
		From, To int
		New      bool
	}
}

func (c *CLI) printRemap(r *moveRemap, n int) error {
	if r == nil {
		return nil
	}
	if len(r.Users)+len(r.Groups) == 0 {
		fmt.Fprintln(c.Out, "remap: nothing to change, every number is the same here")
		return nil
	}
	fmt.Fprintf(c.Out, "remap at finish (%d file systems walked):\n", n)
	t := c.table()
	fmt.Fprintln(t, "NAME\tKIND\tTHERE\tHERE\t")
	for _, x := range r.Users {
		fmt.Fprintf(t, "%s\tuser\t%d\t%d\t%s\n", x.Name, x.From, x.To, map[bool]string{true: "new", false: "here"}[x.New])
	}
	for _, x := range r.Groups {
		fmt.Fprintf(t, "%s\tgroup\t%d\t%d\t%s\n", x.Name, x.From, x.To, map[bool]string{true: "new", false: "here"}[x.New])
	}
	return t.Flush()
}

func (c *CLI) itemRows(items []moveItem) error {
	t := c.table()
	fmt.Fprintln(t, "SOURCE\tHERE\tSHARE/LUN\tSNAPSHOTS\tDONE\tESTIMATE\tRECEIVED")
	for _, it := range items {
		fmt.Fprintf(t, "%s\t%s\t%s\t%d+end\t%d\t%s\t%s\n", it.Source, it.Target, dash(it.Share+it.LUN), len(it.Snaps), len(it.Done), size(it.Estimate), size(it.Bytes))
	}
	return t.Flush()
}

// moveMsg: a note or a check line of keelnasd ({code, args, text}); the command line prints the
// text (a plain string is taken too).
type moveMsg struct {
	Text string `json:"text"`
}

func (m *moveMsg) UnmarshalJSON(b []byte) error {
	if json.Unmarshal(b, &m.Text) == nil {
		return nil
	}
	var x struct {
		Text string `json:"text"`
	}
	err := json.Unmarshal(b, &x)
	m.Text = x.Text
	return err
}

func (c *CLI) printNotes(passwords []string, notes []moveMsg) {
	if len(passwords) > 0 {
		fmt.Fprintf(c.Out, "password must be set again: %s\n", strings.Join(passwords, ", "))
	}
	for _, n := range notes {
		fmt.Fprintln(c.Out, "note:", n.Text)
	}
}

func (c *CLI) printMovePlan(b []byte) error {
	var p struct {
		OK              bool       `json:"ok"`
		Pool            string     `json:"pool"`
		Free            int64      `json:"free"`
		Estimate        int64      `json:"estimate"`
		Need            int64      `json:"need"`
		Items           []moveItem `json:"items"`
		PasswordsNeeded []string   `json:"passwords_needed"`
		Notes           []moveMsg  `json:"notes"`
		Problems        []struct {
			Kind, Item, Text string
		} `json:"problems"`
		NotTaken      []string   `json:"not_taken"`
		Remap         *moveRemap `json:"remap"`
		RemapDatasets int        `json:"remap_datasets"`
		RemapPossible bool       `json:"remap_possible"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if err := c.itemRows(p.Items); err != nil {
		return err
	}
	if err := c.printRemap(p.Remap, p.RemapDatasets); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "into %s: about %s to send, %s needed, %s free\n", p.Pool, size(p.Estimate), size(p.Need), size(p.Free))
	if len(p.NotTaken) > 0 {
		fmt.Fprintf(c.Out, "not taken: %s\n", strings.Join(p.NotTaken, ", "))
	}
	c.printNotes(p.PasswordsNeeded, p.Notes)
	for _, x := range p.Problems {
		fmt.Fprintf(c.Out, "refused (%s): %s\n", x.Kind, x.Text)
	}
	if !p.OK {
		if p.RemapPossible && p.Remap == nil {
			fmt.Fprintln(c.Out, "with --remap the uid/gid problems go away: the owners are changed to the numbers here at finish")
		}
		return errors.New("the move cannot start")
	}
	fmt.Fprintln(c.Out, "ok: the move can start")
	return nil
}

type moveTask struct {
	ID   string `json:"id"`
	Mode string `json:"mode"`
	Pick *struct {
		Dataset    string     `json:"dataset"`
		Snap       string     `json:"snap"`
		Share      string     `json:"share"`
		Items      []pickItem `json:"items"`
		Check      *pickCheck `json:"check"`
		Runs       int        `json:"runs"`
		RerunBytes int64      `json:"rerun_bytes"`
		Snapshots  []string   `json:"snapshots"`
	} `json:"pick"`
	SourceSnaps *struct {
		Used  int64  `json:"used"`
		Count int    `json:"count"`
		Error string `json:"error"`
	} `json:"source_snaps"`
	State    string `json:"state"`
	Phase    string `json:"phase"`
	Error    string `json:"error"`
	Created  string `json:"created"`
	Finished string `json:"finished"`
	Source   struct {
		Name string `json:"name"`
		Host string `json:"host"`
	} `json:"source"`
	Pool            string     `json:"pool"`
	Items           []moveItem `json:"items"`
	Estimate        int64      `json:"estimate"`
	Bytes           int64      `json:"bytes"`
	PasswordsNeeded []string   `json:"passwords_needed"`
	Notes           []moveMsg  `json:"notes"`
	Remap           *moveRemap `json:"remap"`
}

func (c *CLI) printMove(b []byte) error {
	var m moveTask
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	into := m.Pool
	if m.Pick != nil {
		into = "share " + m.Pick.Share
		if m.Pick.Share == "" {
			into = "a share not chosen yet"
		}
	}
	fmt.Fprintf(c.Out, "move %s from %s (%s) into %s: %s %s, %s of %s\n", m.ID, m.Source.Name, m.Source.Host, into, m.State, m.Phase, size(m.Bytes), size(m.Estimate))
	if m.Error != "" {
		fmt.Fprintln(c.Out, "error:", m.Error)
	}
	if m.Pick != nil {
		c.printNotes(nil, m.Notes)
		return c.printPick(m)
	}
	if err := c.itemRows(m.Items); err != nil {
		return err
	}
	if m.Remap != nil {
		fs := 0
		for _, it := range m.Items {
			if it.Type == "filesystem" {
				fs++
			}
		}
		if err := c.printRemap(m.Remap, fs); err != nil {
			return err
		}
		for _, it := range m.Items {
			if r := it.Remap; r != nil {
				fmt.Fprintf(c.Out, "remap %s: %s, %d of about %d entries, %d owners and %d ACLs changed", it.Target, dash(r.State), r.Files, max(r.Total, r.Files), r.Owners, r.ACLs)
				if r.Redone > 0 {
					fmt.Fprintf(c.Out, " (walked again %d×)", r.Redone)
				}
				fmt.Fprintln(c.Out)
			}
		}
	}
	c.printNotes(m.PasswordsNeeded, m.Notes)
	if m.State == "received" {
		fmt.Fprintf(c.Out, "everything is here (read-only): keelnas move finish %s\n", m.ID)
		if m.Remap != nil {
			fmt.Fprintln(c.Out, "finish first remaps the owners (long with many files); the shares go live afterwards")
		}
	}
	return nil
}

func (c *CLI) printMoves(b []byte) error {
	var r struct {
		Moves []moveTask `json:"moves"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	t := c.table()
	fmt.Fprintln(t, "ID\tFROM\tINTO\tSTATE\tRECEIVED\tESTIMATE\tCREATED")
	for _, m := range r.Moves {
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", m.ID, m.Source.Name, m.Pool, m.State, size(m.Bytes), size(m.Estimate), m.Created)
	}
	return t.Flush()
}
