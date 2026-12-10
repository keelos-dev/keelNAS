package nas

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

const generatedHeader = "# Written by keelnasd from /var/db/keelnas/state.json. Changes here are overwritten.\n"

// SharePath is where a share's dataset is mounted.
func SharePath(name string) string { return SharesRoot + "/" + name }

// LegacyDataset is the dataset the old form of a new share {"name","pool"} makes: <pool>/shares/<name>.
// A dataset's name is lower case and has no $ (ZFS does not take one): Folder01$ is in <pool>/shares/folder01.
func LegacyDataset(pool, name string) string {
	return pool + "/shares/" + strings.ToLower(strings.TrimSuffix(name, "$"))
}

func LUNDataset(l LUN) string { return l.Pool + "/luns/" + l.Name }

// IQN of a LUN's target.
func IQN(host, lun string) string { return "iqn.2026-10.dev.keelos:" + host + ":" + lun }

// SmbConfig is smb4.conf for the state (docs/04 section 5); paths: share name -> where its
// dataset is mounted ("" or missing = not mounted: the share is off).
func SmbConfig(st *State, paths map[string]string, guests map[string][]string) string {
	var b strings.Builder
	b.WriteString(generatedHeader)
	// multicast dns register = no: Samba is built with mDNSResponder (the port wants a zeroconf
	// choice for vfs_fruit, docs/05 section 11) but mdnsd does not run; without it smbd logs a
	// failed connect to /var/run/mdnsd at every start. macOS discovery is keelnasd's (not done).
	// interfaces: SMB3 multichannel (docs/04 section 5). Samba reads a NIC's speed and RSS only
	// on Linux (ethtool); on FreeBSD it reports every NIC as 1 Gbit/s without RSS, and Windows then
	// opens one connection only. The pattern is matched again each time a client asks for the
	// server's interfaces (smbd re-probes the kernel), so NICs added or readdressed later count
	// without a reload; the patterns leave lo0 out. vtnet: virtio; iavf: an Intel VF handed to the
	// guest. Measured on 10G with two VFs: +5-10% (docs/04 section 5).
	b.WriteString(`[global]
  server role = standalone server
  server string = keelNAS
  map to guest = Never
  restrict anonymous = 2
  server min protocol = SMB2
  disable netbios = yes
  multicast dns register = no
  smb ports = 445
  interfaces = "vtnet*;capability=RSS" "iavf*;capability=RSS"
  passdb backend = tdbsam:` + SambaDir + `/passdb.tdb
  private dir = ` + SambaDir + `
  load printers = no
  printcap name = /dev/null
`)
	shares := slices.Clone(st.Shares)
	slices.SortFunc(shares, func(a, b Share) int { return strings.Compare(a.Name, b.Name) })
	for _, sh := range shares {
		valid := smbNames(union(union(sh.RW, sh.RO), union(sh.Managers, guests[sh.Name])))
		path := paths[sh.Name]
		fmt.Fprintf(&b, "[%s]\n", sh.Name)
		if path == "" {
			// its dataset is not there or not mounted (apply says why)
			fmt.Fprintf(&b, "  # dataset %s is not mounted\n  path = /nonexistent\n  available = no\n", sh.Dataset)
			continue
		}
		fmt.Fprintf(&b, "  path = %s\n", path)
		if len(valid) == 0 {
			// nobody left (its users were removed): an empty "valid users" would let every user in
			b.WriteString("  available = no\n")
		} else {
			fmt.Fprintf(&b, "  valid users = %s\n", strings.Join(valid, " "))
		}
		// Who may write is the dataset's NFSv4 ACL (ShareACL, docs/06 section 8): the share's
		// root gives the read-write users modify rights and the read-only users read rights,
		// inherited by every file; the owner of a file can then grant or take away that one
		// file in Windows' security tab (vfs_zfsacl). So the share is writable for all of them.
		b.WriteString("  read only = no\n")
		// a folder somebody may not enter is not in his listing (docs/07; Windows calls it
		// access-based enumeration)
		b.WriteString("  hide unreadable = yes\n")
		// and a share somebody may not use is not in his list of the server's shares
		// (docs/13): Samba checks "valid users" for it
		b.WriteString("  access based share enum = yes\n")
		if sh.Audit {
			b.WriteString("  vfs objects = full_audit shadow_copy2 zfsacl\n")
			b.WriteString(auditSmb)
		} else {
			b.WriteString("  vfs objects = shadow_copy2 zfsacl\n")
		}
		b.WriteString("  nfs4:mode = special\n")
		b.WriteString("  nfs4:acedup = merge\n")
		// Windows' "previous versions" from the share's snapshots (docs/04 section 9.3).
		b.WriteString("  shadow:snapdir = .zfs/snapshot\n")
		b.WriteString("  shadow:format = " + SnapPrefix + "%Y%m%d-%H%M%S\n")
		b.WriteString("  shadow:sort = desc\n")
		b.WriteString("  shadow:localtime = no\n")
	}
	return b.String()
}

// CtlConfig is ctl.conf: one portal group, one target per LUN, no authentication yet.
func CtlConfig(st *State, host string) string {
	var b strings.Builder
	b.WriteString(generatedHeader)
	b.WriteString(`portal-group pg0 {
	discovery-auth-group no-authentication
	listen 0.0.0.0
}
`)
	luns := slices.Clone(st.LUNs)
	slices.SortFunc(luns, func(a, b LUN) int { return strings.Compare(a.Name, b.Name) })
	for _, l := range luns {
		fmt.Fprintf(&b, `
target %s {
	auth-group no-authentication
	portal-group pg0
	lun 0 {
		path /dev/zvol/%s
		serial "%s"
		device-id "keelNAS %s"
	}
}
`, IQN(host, l.Name), LUNDataset(l), lunSerial(l), l.Name)
	}
	return b.String()
}

// lunSerial is stable across reloads and reboots, so an initiator sees the same disk (CTL allows 16 bytes).
func lunSerial(l LUN) string {
	h := sha256.Sum256([]byte(l.Pool + "/" + l.Name))
	return "KN" + strings.ToUpper(hex.EncodeToString(h[:7]))
}

// smbNames writes a keelAuth group "@office" as Samba's "+office" (a Unix group, no NIS lookup).
func smbNames(a []string) []string {
	c := make([]string, len(a))
	for i, n := range a {
		if g, ok := strings.CutPrefix(n, "@"); ok {
			n = "+" + g
		}
		c[i] = n
	}
	return c
}

// The NFSv4 permission sets keelNAS writes, as getfacl prints them: modify is everything but
// write_acl and write_owner, read is read and traversal.
const (
	aclModify = "rwxpDdaARWc--s"
	// aclModifyIn: modify without "delete this one". For what a folder hands down when its
	// own existence is not its members' business: a file in it is still deleted or renamed
	// through the folder's "delete child", but the folder itself (and a folder in a root that
	// only managers change) is not.
	aclModifyIn = "rwxpD-aARWc--s"
	aclRead     = "r-x---a-R-c--s"
	aclFull     = "rwxpDdaARWcCos"
	aclNone     = "--------------"
)

// aclWho is a share's name ("alice", "@office") as an ACL principal ("user:alice",
// "group:office"); "" for a name that is not on the NAS (a keelAuth user or group with a problem).
func aclWho(st *State, name string) string {
	if g, ok := strings.CutPrefix(name, "@"); ok {
		if !st.GroupMade(g) {
			return ""
		}
		return "group:" + g
	}
	if !st.UserMade(name) {
		return ""
	}
	return "user:" + name
}

// aclTail: the owner of a file keeps full control of it, the group and everyone else get
// nothing; inherited by files and directories.
var aclTail = []string{"owner@:" + aclFull + ":fd-----:allow", "group@:" + aclNone + ":fd-----:allow", "everyone@:" + aclNone + ":fd-----:allow"}

// ShareACL is the NFSv4 ACL of a share's root directory, as getfacl -q prints it (so apply can
// see whether it is set): managers get everything, read-write users and groups modify,
// read-only ones read, all inherited by files and directories, then aclTail. With RootManagers
// the read-write ones only read the root itself and their modify rights start one level down
// (an entry for the root and an inherit-only one). guests are the names that are only in the
// list of a folder of the share (docs/07): they may see and pass the root, nothing more. A name
// that is not on the NAS is left out.
//
// A manager has everything but "change the permissions" and "take ownership" on the root
// itself, and everything from one level down (docs/15 section 8.3): the root's list is the
// share's, set in keelNAS and written again by every apply. What Windows' security tab put
// there would be lost at the next apply while what it handed down stayed, and who is only
// there is not let in by Samba ("valid users"). So Samba refuses the change.
func ShareACL(st *State, sh Share, guests []string) []string { return shareACL(st, sh, guests, true) }

func shareACL(st *State, sh Share, guests []string, root bool) []string {
	var acl []string
	done := map[string]bool{}
	add := func(name, perm, flags string) {
		if w := aclWho(st, name); w != "" {
			acl = append(acl, w+":"+perm+":"+flags+":allow")
		}
	}
	for _, n := range sorted(sh.Managers) {
		if root {
			add(n, aclModify, "-------")
			add(n, aclFull, "fdi----")
		} else {
			add(n, aclFull, "fd-----")
		}
		done[n] = true
	}
	for _, n := range sorted(sh.RW) {
		if done[n] {
			continue
		}
		done[n] = true
		if sh.RootManagers {
			add(n, aclRead, "-------")
			add(n, aclModifyIn, "fdi----")
		} else {
			add(n, aclModify, "fd-----")
		}
	}
	for _, n := range sorted(sh.RO) {
		if !done[n] {
			add(n, aclRead, "fd-----")
			done[n] = true
		}
	}
	for _, n := range sorted(guests) {
		if !done[n] {
			add(n, aclRead, "-------")
			done[n] = true
		}
	}
	return append(acl, aclTail...)
}

// FolderACL is the ACL of a folder with a list of its own (docs/07): the share's managers
// (always), the folder's read-write and read-only names, aclTail. Nothing of the share's own
// lists: who is not named here does not get in.
func FolderACL(st *State, sh Share, rw, ro []string) []string {
	acl := shareACL(st, Share{Managers: sh.Managers, RW: rw, RO: ro}, nil, false)
	for i, e := range acl { // its members do not delete or rename the folder itself
		acl[i] = strings.Replace(e, ":"+aclModify+":", ":"+aclModifyIn+":", 1)
	}
	return acl
}

// UserMade: the user exists on the NAS (local, or from keelAuth and made).
func (st *State) UserMade(name string) bool {
	for _, u := range st.Users {
		if u.Name == name {
			return true
		}
	}
	if st.Directory != nil {
		for _, u := range st.Directory.Users {
			if u.Name == name {
				return u.Problem == ""
			}
		}
	}
	return false
}

// GroupMade: the keelAuth group exists on the NAS.
func (st *State) GroupMade(name string) bool {
	if st.Directory != nil {
		for _, g := range st.Directory.Groups {
			if g.Name == name {
				return g.Problem == ""
			}
		}
	}
	return false
}

func sorted(a []string) []string {
	c := slices.Clone(a)
	slices.Sort(c)
	return c
}

func union(a, b []string) []string {
	c := append(slices.Clone(a), b...)
	slices.Sort(c)
	return slices.Compact(c)
}
