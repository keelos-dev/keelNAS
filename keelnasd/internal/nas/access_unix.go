//go:build unix

package nas

import (
	"context"
	"os/exec"
	"syscall"
)

// accessCmd is exe _access with the account's credentials (uid, gid and exactly these groups),
// no environment.
func accessCmd(ctx context.Context, exe string, uid, gid int, groups []int) *exec.Cmd {
	c := exec.CommandContext(ctx, exe, "_access")
	c.Env = []string{}
	g := make([]uint32, len(groups))
	for i, x := range groups {
		g[i] = uint32(x)
	}
	c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: g}}
	return c
}
