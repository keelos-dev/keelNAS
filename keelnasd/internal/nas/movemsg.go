package nas

// The messages of moving (docs/09 §11.7): plan problems and notes of both modes, task notes,
// check lines and some failures carry a stable code and its arguments next to the English
// text. The text is for the command line and the logs; the page has its own words for every
// code (nas.mv.msg.<code>, {0}, {1}… = args) and shows the text for a code it does not know.

import (
	"encoding/json"
	"fmt"
	"strings"
)

type moveMsg struct {
	Code string   `json:"code"`
	Args []string `json:"args"`
	Text string   `json:"text"`
}

// UnmarshalJSON also takes a plain string: the tasks file of a keelnasd from before the codes.
func (m *moveMsg) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*m = moveMsg{Args: []string{}, Text: s}
		return nil
	}
	type plain moveMsg
	return json.Unmarshal(b, (*plain)(m))
}

// mvErr is a failure with a code (the task's error_msg).
type mvErr struct{ moveMsg }

func (e *mvErr) Error() string { return e.Text }

func mvErrf(code string, args ...any) error { return &mvErr{mvMsg(code, args...)} }

// moveMsgs: every code and its English text; the arguments are %s only, in order (the page's
// words have {0}, {1}… in the same order; TestMoveMsgWords checks both).
var moveMsgs = map[string]string{
	// mode 1, the plan
	"item.unknown":      "the source has no dataset %s to take",
	"item.twice":        "%s is in the list twice",
	"item.rename":       "rename %s: lower-case letters, digits, - and _, a letter first, at most 32",
	"item.snapshots":    "snapshots: all, none or pick",
	"item.nothing":      "nothing to move",
	"snapshot.unknown":  "%s has no snapshot %s",
	"dataset.exists":    "dataset %s exists here: rename this item or leave it out",
	"share.exists":      "share %s exists here: rename this item or leave it out",
	"iscsi.exists":      "iSCSI target %s exists here (%s): rename this item or leave it out",
	"iscsi.volume":      "the LUN's volume would be %s, not %s",
	"uid.name":          "user %s is uid %s on the source and uid %s here (remap: the owners are changed to the numbers here after the move)",
	"uid.id":            "uid %s is %s on the source and %s here (remap: the owners are changed to the numbers here after the move)",
	"gid.name":          "group %s is gid %s on the source and gid %s here (remap: the owners are changed to the numbers here after the move)",
	"gid.id":            "gid %s is group %s on the source and %s here (remap: the owners are changed to the numbers here after the move)",
	"uid.kaname":        "keelAuth user %s is uid %s on the source and uid %s here: keelAuth users are never remapped (connect both keelNAS to the same keelAuth)",
	"uid.kaid":          "uid %s is keelAuth user %s on the source and %s here: keelAuth users are never remapped",
	"gid.kaname":        "keelAuth group %s is gid %s on the source and gid %s here: keelAuth groups are never remapped (connect both keelNAS to the same keelAuth)",
	"gid.kaid":          "gid %s is keelAuth group %s on the source and %s here: keelAuth groups are never remapped",
	"note.remap":        "finish first changes the owners and permission entries of %s file systems to the numbers here (before the shares go live; long on many files); the snapshots brought along keep the source's numbers, so older versions show the old owners' numbers",
	"space.all":         "not enough space on %s: %s to send, %s with the tenth kept free, %s free: %s missing",
	"note.keelauthuser": "keelAuth user %s (uid %s) is not on this keelNAS: connect it to the same keelAuth",
	"note.keelauthgrp":  "keelAuth group %s (gid %s) is not on this keelNAS: connect it to the same keelAuth",
	"note.unknownnames": "share %s names %s, unknown here: they get in only once they exist here",
	// mode 1, the task
	"task.exists":    "%s exists here already: not touched",
	"note.srckept":   "the source kept %s@%s: %s",
	"note.snapstays": "%s@%s stays here: %s",
	"note.dsstays":   "%s stays: %s",
	"note.apply":     "apply: %s",
	"remap.entries":  "remapping %s: %s entries could not be changed: %s",
	"remap.nosnap":   "remapping %s was cut off and its snapshot %s is gone: it cannot be walked again safely",
	// keeping in sync (syncdst.go)
	"sync.twice":    "this keelNAS keeps itself in sync from that source into this storage already (sync %s)",
	"sync.taken":    "%s is kept in sync by sync %s already",
	"sync.nocommon": "%s is here already and has no snapshot in common with the source: leave it out, or remove it here first",
	"sync.lun":      "%s is an iSCSI target here: remove the target here first",
	"sync.adopt":    "%s is here already: it can go on from %s, which rolls back what was changed here since and destroys %s newer snapshots here (confirm with adopt)",
	"note.kept":     "kept in sync from here on (sync %s)",
	// mode 2, the plan
	"pick.badpath":   "bad path %s: pick directories or files below the share's top",
	"pick.nothing":   "nothing picked",
	"pick.tree":      "%s: %s",
	"pick.unknown":   "the source snapshot has no %s",
	"pick.counting":  "the source is still counting the sizes: start when every picked directory has its size",
	"pick.sharebad":  "share %s: %s",
	"pick.sharename": "bad share name %s: lower-case letters, digits, - and _, a letter first, at most 32",
	"pick.nopool":    "no storage %s here for the new share",
	"pick.dsexists":  "dataset %s exists here: give the share another name",
	"pick.noowner":   "owner: the user here who gets the files whose owner has no user here",
	"pick.ownerbad":  "no user %s here",
	"pick.space":     "not enough space: %s picked, %s with 5%% kept free, %s free: %s missing",
	"pick.over":      "%s exists in share %s: what has the same name is overwritten",
	// mode 2, the task
	"pick.keep":       "do not change the files of these folders here before finish: a rerun overwrites or deletes them (the snapshot it takes first keeps them)",
	"pick.acl":        "%s permission entries for people who do not exist here were left out: %s",
	"pick.notdeleted": "not deleted %s: %s",
	// mode 2, the check (§6.1)
	"check.missing": "missing here: %s",
	"check.type":    "%s is a %s here, a %s on the source",
	"check.size":    "%s has %s bytes here, %s on the source",
}

// mvMsg makes a message; the arguments are printed as strings.
func mvMsg(code string, args ...any) moveMsg {
	f, ok := moveMsgs[code]
	if !ok {
		panic("move: no message " + code)
	}
	as := make([]string, len(args))
	ss := make([]any, len(args))
	for i, a := range args {
		as[i] = fmt.Sprint(a)
		ss[i] = as[i]
	}
	return moveMsg{Code: code, Args: as, Text: fmt.Sprintf(f, ss...)}
}

// problemTexts: the problems' texts, joined (a 409's error).
func problemTexts(l []moveProblem) string {
	var s []string
	for _, x := range l {
		s = append(s, x.Text)
	}
	return strings.Join(s, "; ")
}

// mkProblem makes a problem from a message.
func mkProblem(kind, item string, m moveMsg) moveProblem {
	return moveProblem{Kind: kind, Item: item, Code: m.Code, Args: m.Args, Text: m.Text}
}
