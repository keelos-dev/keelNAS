// keelNAS's page (docs/04 section 16): the contents of the keelNAS tab in keelOS's web. keelnasd
// serves this file (GET /v1/page, signed at build time); keel checks the signature and loads it
// as a module at v1/nas/<id>/page.js, so a keelNAS upgrade brings its own page and keel needs
// none. keel keeps the frame: the instance list, making, renaming, deleting and upgrading an
// instance, and what to show while it cannot be reached.
//
// The contract with keel (pageAPI below; raise it when this file needs more of keel):
//   ../../../app/api.js   api(method, path[, body]) (errors carry .status), html (htm bound to Preact)
//   ../../../app/i18n.js  t (keel's own words, the fallback), getLang
//   ../../../app/time.js  fmtTime
//   ../../../app/ui.js    ask, askText, Bar, Dialog, FormDialog, gib, Info, Spinner, toast
//   preact/hooks   through keel's import map
// and keel's style sheet. This file exports pageAPI, tabs, tabLabel(k) and the default
// component Page({ base, tab, here, admin, info, st, tick, bump }): base = the API of this
// instance (/v1/nas/<id>, forwarded to keelnasd), here = the hash prefix of its sub-tabs, info =
// keel's record of the instance, st = GET <base>/status, bump() = read everything again.
import { useEffect, useState } from "preact/hooks";
import { api, html } from "../../../app/api.js";
import { getLang, t as keelT } from "../../../app/i18n.js";
import { fmtTime } from "../../../app/time.js";
import { ask, askText, Bar, Dialog, FormDialog, gib, Info, Spinner, toast } from "../../../app/ui.js";

export const pageAPI = 1;

// The page's own words; a key not here is asked of keel.
const words = {
 "en": {
  "nas.make.market": "Get keelNAS in the market",
  "nas.what": "keelNAS is a small NAS in a virtual machine of this host: shared folders (SMB) and iSCSI, with snapshots and protected storage. It is managed here.",
  "nas.make.title": "Deploy a keelNAS",
  "nas.make.go": "Deploy and start",
  "nas.make.image": "keelNAS version",
  "nas.make.net": "Network",
  "nas.make.ram": "Memory (GiB)",
  "nas.make.data": "Data disk on this host's pool (GiB, 0: none)",
  "nas.make.note": "A 20 GiB system disk is made from the package. Disks and controllers of the host can be given to the guest afterwards, on its page.",
  "nas.waiting": "keelNAS is starting. It appears here by itself, usually within a minute.",
  "nas.thevm": "The virtual machine",
  "nas.forget": "Forget this keelNAS",
  "nas.forgetq": "Forget this keelNAS? The virtual machine and its data stay; this page no longer manages it.",
  "nas.edit": "Edit",
  "nas.editshare": "Who may use {0}",
  "nas.passwd": "Password",
  "nas.passwdof": "A new password for {0}",
  "nas.protectbtn": "Protect",
  "nas.protecttitle": "Protect {0}",
  "nas.protectnote": "The disk becomes the mirror of this storage. Everything on it is erased.",
  "scrub.every.auto": "Every 30 days",
  "nas.scrub.auto": "Every 30 days after the last check, at {0}",
  "nas.scrub.utc": "UTC",
  "nas.scrub.note": "A check reads all data on the storage and repairs what a mirror can repair. Shares stay available; they are slower while it runs. \"Every 30 days\" checks 30 days after the last check. Times are UTC: keelNAS has no time zone of its own.",
  "nas.scrub.nobytes": "took {0} (not watched: no speed)",
  "nas.scrub.left": "{0} left",
  "nas.scrub.lastnone": "Not checked yet.",
  "nas.scrub.superseded": "another scan took its place before its end was seen",
  "nas.dev.disk": "Disk",
  "nas.dev.state": "State",
  "nas.dev.size": "Size",
  "nas.attach.title": "Add a disk to {0}",
  "nas.attach.hint": "The disk becomes one more copy of the data (a mirror); the storage copies everything onto it, which shows here as a resilver. Everything on the disk is erased. It must be at least as large as the disks it mirrors.",
  "nas.detachq": "Take {0} out of {1}? The data stays on the other disk(s); with one disk left the storage has no second copy until a disk is added again.",
  "nas.replace": "Replace",
  "nas.replace.title": "Replace {0}",
  "nas.replace.hint": "The new disk takes the place of {0}: the storage copies the data onto it (a resilver) and then lets the old disk go. Everything on the new disk is erased; it must be at least as large.",
  "nas.replace.missing": "{0} (missing, was {1})",
  "nas.export": "Export",
  "nas.export.title": "Export {0}",
  "nas.export.note": "The storage leaves keelNAS with its data, for example to move its disks to another machine. Its shares and LUNs must be removed first. It can be imported again from \"Pools found on the disks\".",
  "nas.delete": "Delete",
  "nas.delete.title": "Delete {0}",
  "nas.delete.note": "Everything on this storage is destroyed and its disks are free again. This cannot be undone. Its shares and LUNs must be removed first.",
  "nas.confirmname": "Type the storage's name ({0}) to confirm",
  "nas.expand.note": "The storage can grow by {0}: its disks are bigger than it uses (a bigger disk replaced a smaller one).",
  "nas.expandq": "Grow {0} to the full size of its disks (zpool online -e)? Nothing is erased; it cannot be shrunk again.",
  "nas.expanded": "{0} is {1} now",
  "nas.labelclear": "Clear labels",
  "nas.labelclear.title": "Clear the ZFS labels on {0}",
  "nas.labelclear.note": "Disk {0} carries the label of pool {1}, which is not imported. Clearing it destroys what that pool had on this disk; afterwards the disk is free for storage.",
  "nas.labelclear.confirm": "Type {0} to confirm",
  "nas.devhelp": "Add: one more copy of the data (a single disk becomes a mirror). Detach: a disk leaves its mirror (never the last working one). Replace: a new disk takes the place of a missing, failing or smaller one.",
  "nas.pickdisks": "One disk, or two that hold the same.",
  "nas.keepnote": "0 = none of that kind. Snapshots taken by hand are never removed by themselves.",
  "nas.newuser": "New user",
  "nas.newlun": "New LUN",
  "nas.noshares": "No share yet.",
  "nas.noluns": "No LUN yet.",
  "nas.tab.overview": "Overview",
  "nas.tab.storage": "Storage",
  "nas.tab.shares": "Shares",
  "nas.tab.users": "Users",
  "nas.tab.iscsi": "iSCSI",
  "nas.alerts": "Needs attention",
  "nas.alert.pool_degraded": "{0} has a disk that is not working: the data is no longer protected. Replace the disk.",
  "nas.alert.pool_no_protection": "{0} is a single disk: if it fails, its data is gone. Add a second disk to protect it.",
  "nas.alert.pool_full": "{0} is almost full.",
  "nas.alert.disk_failing": "Disk {0} reports that it is failing. Replace it.",
  "nas.alert.scrub_errors": "The last check of {0} found errors that could not be repaired.",
  "nas.alert.apply_failed": "keelNAS could not apply its settings: {0}",
  "nas.alert.snapshot_failed": "A snapshot of {0} failed.",
  "nas.alert.name_conflict": "Another machine on the LAN answers the name {0}.",
  "nas.snaps": "Snapshots",
  "nas.snapsof": "Snapshots of {0}",
  "nas.snapnow": "Take one now",
  "nas.nosnaps": "No snapshot yet: one is taken every hour when something changed.",
  "nas.snaptime": "Time",
  "nas.snapclass": "Kind",
  "nas.class.hourly": "hourly",
  "nas.class.daily": "daily",
  "nas.class.weekly": "weekly",
  "nas.class.manual": "by hand",
  "nas.delsnapq": "Delete the snapshot of {0}?",
  "nas.snapnote": "In Windows: right-click a file or folder of the share, Properties, Previous Versions.",
  "nas.keep": "Automatic snapshot settings",
  "nas.keep.hourly": "Hourly",
  "nas.keep.daily": "Daily",
  "nas.keep.weekly": "Weekly",
  "nas.save": "Save",
  "nas.saved": "Saved",
  "nas.smartbad": "failing",
  "nas.none": "This host has no keelNAS.",
  "nas.down": "keelNAS does not answer.",
  "nas.retry": "Try again",
  "nas.healthy": "healthy",
  "nas.storage": "Storage",
  "nas.storagen": "Storage {0}",
  "nas.nostorage": "No storage yet.",
  "nas.nodisks": "No free disk: give the keelNAS guest a disk first.",
  "nas.disk.busy": "Disks keelNAS does not use",
  "nas.disk.foreign": "belongs to pool {0}, which is not imported: keelNAS never writes on it (import the pool to use its data)",
  "nas.disk.destroyed": "holds the destroyed pool {0}: its data could still be recovered, so keelNAS does not write on it",
  "nas.disk.inpool": "in pool {0}",
  "nas.disk.parts": "not empty: {0} partitions",
  "nas.disk.fs": "not empty: {0} file system",
  "nas.disk.data": "not empty: there is data at its start",
  "nas.disk.unknown": "could not be checked: not used",
  "nas.imp.found": "Pools found on the disks",
  "nas.imp.what": "These ZFS pools were made elsewhere and are not imported. keelNAS does not touch their disks; import one to use it, with its data.",
  "nas.imp.disks": "{0} disks",
  "nas.imp.raw": "raw",
  "nas.imp.lastby": "last used by another system ({0})",
  "nas.imp.btn": "Import",
  "nas.imp.go": "Import the pool",
  "nas.imp.title": "Import pool {0}",
  "nas.imp.note": "The pool and its data stay as they are (no upgrade, no setting changed). Its file systems are mounted below {0} inside keelNAS, so their own mount points cannot cover the system. keelNAS keeps a copy of its settings in the pool, as in every storage.",
  "nas.imp.taken": "keelNAS already has a pool named {0}: import this one under another name (the new name is written into the pool).",
  "nas.imp.name": "Name",
  "nas.imp.otherhost": "This pool was last used by another system ({0}). That system no longer uses these disks: take the pool over.",
  "nas.protected": "protected",
  "nas.unprotected": "not protected",
  "nas.onhost": "on the host's storage",
  "nas.addprotect": "Protect with {0} ({1})",
  "nas.protectq": "Add {0} to {1} as its mirror? Everything on {0} is erased.",
  "nas.newstorage": "New storage",
  "nas.mirror": "Protect the data: the two disks hold the same (recommended)",
  "nas.twoneedmirror": "Two disks without protection are not offered: make two storages instead.",
  "nas.make": "Make the storage",
  "nas.users": "Users",
  "nas.usersnote": "Who may open the shares. These are not logins to keelOS.",
  "nas.username": "User name",
  "nas.password": "Password",
  "nas.adduser": "Add the user",
  "nas.delete": "Delete",
  "nas.deluserq": "Delete the user {0}? It is taken out of every share.",
  "nas.shares": "Shares",
  "nas.share": "Share",
  "nas.address": "Address",
  "nas.rw": "Read and write",
  "nas.ro": "Read only",
  "nas.noaccess": "No access",
  "nas.acc.who": "Users and groups with access",
  "nas.acc.none": "Nobody yet: add a user or a group below.",
  "nas.acc.adduser": "Add a user…",
  "nas.acc.addgroup": "Add a group…",
  "nas.acc.remove": "Remove",
  "nas.acc.gone": "{0} (no longer exists)",
  "nas.imp.destroyed": "destroyed",
  "nas.imp.recover": "Recover",
  "nas.imp.recovertitle": "Recover pool {0}",
  "nas.imp.recovergo": "Recover the pool",
  "nas.imp.recovernote": "This pool was destroyed (zpool destroy), but its data is still on the disks as long as nothing has written on them. Recovering imports it again as it was when it was destroyed.",
  "nas.manager": "Manager",
  "nas.managernote": "A manager has full control of everything in the share, in every folder whatever its list says, and may change permissions in Windows (Properties, Security).",
  "nas.rootmanagers": "Only managers make, rename or delete folders in the share's root",
  "nas.folders": "Folders",
  "nas.foldersof": "Folders of {0}",
  "nas.folder": "Folder",
  "nas.fd.who": "Who may use it",
  "nas.fd.likeshare": "like the share",
  "nas.fd.plus": "like the share, and {0}",
  "nas.fd.mgronly": "managers only",
  "nas.fd.other": "more set in Windows",
  "nas.fd.new": "New folder",
  "nas.fd.make": "Make the folder",
  "nas.fd.namehint": "Any name Windows takes: not \\ / : * ? \" < > |, no space or dot at the end.",
  "nas.fd.mode.share": "Like the share: everybody who may use the share",
  "nas.fd.mode.own": "Only these (and the share's managers)",
  "nas.fd.note": "A folder with a list of its own lets in only who is named; everybody else does not even see it. What is inside follows the folder. These are the folder's real permissions: Windows shows the same ones under Properties, Security, and what is changed there shows here.",
  "nas.fd.othernote": "This folder has permissions set in Windows that are neither \"read and write\" nor \"read only\". Saving here replaces them.",
  "nas.fd.again": "Apply again",
  "nas.fd.againnote": "A file moved here from another folder keeps the permissions it had. \"Apply again\" gives every file the permissions of its folder.",
  "nas.fd.delq": "Delete the folder {0}? Only an empty folder is deleted.",
  "nas.fd.none": "No folder in this share yet.",
  "nas.fd.oldkeel": "Folders need a newer keelOS on this host.",
  "nas.acl.jobcount": "setting permissions: counting files…",
  "nas.acl.jobrun": "setting permissions: {0} of {1}",
  "nas.acl.jobfailed": "setting permissions failed: {0}",
  "nas.used": "Used",
  "nas.newshare": "New share",
  "nas.sharename": "Name",
  "nas.addshare": "Make the share",
  "nas.audit": "Access records",
  "nas.auditof": "Access records of {0}",
  "nas.audit.on": "Record who opens, changes, renames and deletes files (access records)",
  "nas.audit.note": "Records are kept on the share's storage (how long is set in the access records' window). Only looking at a folder is not recorded; opening the same file again within a minute counts once.",
  "nas.audit.badge": "recorded",
  "nas.audit.off": "Access records are off for this share: turn them on with Edit. Older records are still shown.",
  "nas.audit.from": "From",
  "nas.audit.to": "To",
  "nas.audit.user": "User",
  "nas.audit.act": "Action",
  "nas.audit.q": "Path contains",
  "nas.audit.all": "All",
  "nas.audit.search": "Search",
  "nas.audit.none": "No records.",
  "nas.audit.more": "Only the newest {0} are shown: narrow the search.",
  "nas.audit.time": "Time",
  "nas.audit.ip": "Computer",
  "nas.audit.path": "File",
  "nas.audit.a.connect": "Connected",
  "nas.audit.a.read": "Opened",
  "nas.audit.a.write": "Changed",
  "nas.audit.a.create": "Created",
  "nas.audit.a.rename": "Renamed",
  "nas.audit.a.delete": "Deleted",
  "nas.audit.a.mkdir": "New folder",
  "nas.audit.a.denied": "Refused",
  "nas.audit.a.acl": "Permissions changed",
  "nas.audit.a.access": "Looked at someone's access",
  "nas.ea": "Effective access",
  "nas.ea.title": "What one person can reach",
  "nas.ea.who": "User or group",
  "nas.ea.pick": "Pick a user or a group",
  "nas.ea.filter": "Filter: part of the account or the name",
  "nas.ea.all": "Also those who get into no share",
  "nas.ea.count": "{0} of {1}",
  "nas.ea.via": "Through the groups: {0}",
  "nas.ea.groupnote": "For a group: what its members get at least (each member may get more through other groups or their own name).",
  "nas.ea.disabled": "This account is disabled: it gets nowhere.",
  "nas.ea.note": "Read from the permissions on the disks, the way the system decides them when this person connects from Windows. Only folders are shown, never files. Old permissions in previous versions (snapshots) are not counted. Click a folder to open the level below it.",
  "nas.ea.mixed": "different below",
  "nas.ea.mixedhint": "Something is set of its own further down: open it to see",
  "nas.ea.none0": "No folders in it.",
  "nas.ea.loading": "Reading…",
  "nas.ea.a.rw": "Read and write",
  "nas.ea.a.ro": "Read only",
  "nas.ea.a.pass": "Pass through only",
  "nas.ea.a.none": "No access",
  "nas.ea.a.deny": "Denied",
  "nas.ea.w.everyone": "everyone",
  "nas.ea.w.owner": "the owner",
  "nas.ea.w.group": "the owning group",
  "nas.ea.y.deny": "denied to {0}",
  "nas.ea.y.pass": "set folder by folder",
  "nas.ea.y.here": "(set on this folder)",
  "nas.ea.y.from": "(inherited from {0})",
  "nas.ea.y.fromroot": "(inherited from the share's root)",
  "nas.ea.y.inh": "(inherited)",
  "nas.ea.y.no_entry": "No entry gives it",
  "nas.ea.y.not_in_share": "Not in this share's list",
  "nas.ea.y.disabled": "The account is disabled",
  "nas.ea.y.blocked": "Cannot pass {0}",
  "nas.ea.y.blockedroot": "Cannot pass the share's root",
  "nas.ea.y.unknown": "The system refuses it; the permissions do not say why",
  "nas.audit.keep": "Keep the records of all shares for",
  "nas.audit.keep.y": "{0} year(s)",
  "nas.audit.keep.d": "{0} days",
  "nas.audit.keep.never": "ever (never deleted)",
  "nas.audit.keep.save": "Save",
  "nas.audit.keep.shorterq": "Keep the records for {0} only? Everything before {1} is deleted for good, at the next 04:10 UTC. This is for all shares.",
  "nas.audit.keep.use": "The records of all shares take {0} ({1} day files, the first from {2}).",
  "nas.audit.keep.none": "No records yet.",
  "nas.audit.utc": "Dates are UTC days; times are shown in this browser's time zone.",
  "nas.sharenote": "Every share needs a user and a password: Windows refuses shares that are open to everybody.",
  "nas.sharesneed": "A share needs a storage and a user first.",
  "nas.delshareq": "Remove the share {0}? Its files stay on the storage.",
  "nas.size": "Size",
  "nas.lunname": "Name",
  "nas.namehint": "lower-case letters, digits, - and _; starts with a letter; up to 32 characters (e.g. lun0, backup-1)",
  "nas.sharenamehint": "letters, digits, - and _; starts with a letter; up to 32 characters. Upper and lower case are shown as typed (Scan and scan are the same share). A $ at the end hides the share from Windows' list (e.g. Private$).",
  "nas.sharerename": "Computers that use the share by its old name must connect again under the new one (changing only upper and lower case needs nothing). The files and the access records stay.",
  "nas.addlun": "Make the LUN",
  "nas.dellunq": "Remove the LUN {0}? Its data stays on the storage.",
  "nas.mem": "memory {0} free of {1}, cache {2}",
  "nas.dir.title": "Accounts from keelAuth",
  "nas.dir.what": "Connect this keelNAS to a keelAuth: its users and groups can then open the shares with their keelAuth password. Password changes, disabled and deleted accounts follow within seconds. The local users stay as they are.",
  "nas.dir.none": "There is no keelAuth on this host yet.",
  "nas.dir.toaccounts": "Accounts",
  "nas.dir.connect": "Connect to keelAuth",
  "nas.dir.connectgo": "Connect",
  "nas.dir.from": "Users and groups from {0}",
  "nas.dir.synced": "last checked {0}",
  "nas.dir.syncnow": "Sync now",
  "nas.dir.disconnect": "Disconnect",
  "nas.dir.disconnectq": "Disconnect from {0}",
  "nas.dir.whatbecomes": "What becomes of keelAuth's users on this keelNAS?",
  "nas.dir.keep": "Keep them as local users (those who can log in keep their password; a share's groups become their members)",
  "nas.dir.delete": "Delete them (they lose access to every share)",
  "nas.dir.nousers": "keelAuth has no users yet.",
  "nas.dir.display": "Name",
  "nas.dir.groups": "Groups",
  "nas.dir.state": "SMB",
  "nas.dir.ok": "can log in",
  "nas.dir.disabled": "disabled in keelAuth",
  "nas.dir.nopw": "no SMB password yet: set the password once more in keelAuth",
  "nas.dir.p.local_user": "not made: a local user has this name",
  "nas.dir.p.system_account": "not made: a system account has this name",
  "nas.dir.p.bad_uid": "not made: its user number cannot be used",
  "nas.dir.p.bad_name": "not made: the name cannot be used",
  "nas.dir.p.bad_gid": "not made: its group number cannot be used",
  "nas.dir.p.system_group": "not made: a system group has this name",
  "nas.dir.note": "Users and groups are changed in keelAuth (the Accounts tab), not here. Shares can name them; a group is written @name.",
  "nas.dir.userlabel": "{0} (keelAuth)",
  "nas.dir.grouplabel": "Group {0} (keelAuth)",
  "nas.ds.dataset": "Dataset",
  "nas.ds.auto": "Auto snapshots",
  "nas.ds.autohint": "Hourly, daily and weekly snapshots of this dataset (how many are kept: the button below the list). A shared dataset has them until switched off, any other one once switched on.",
  "nas.ds.autoon": "Auto snapshots of {0} on",
  "nas.ds.autooff": "Auto snapshots of {0} off",
  "nas.ds.notmounted": "(not mounted)",
  "nas.ds.sharedas": "shared as {0}",
  "nas.ds.share": "Share",
  "nas.ds.props": "Share settings",
  "nas.ds.browse": "Browse",
  "nas.ds.new": "New dataset",
  "nas.ds.newin": "New dataset in {0}",
  "nas.ds.make": "Make the dataset",
  "nas.ds.delq": "Delete the dataset {0} with all its files and snapshots? This cannot be undone.",
  "nas.ds.sharetitle": "Share {0}",
  "nas.ds.browsetitle": "Files in {0}",
  "nas.ds.empty": "Empty.",
  "nas.ds.trunc": "Only the first {0} entries are shown.",
  "nas.ds.name": "Name",
  "nas.ds.modified": "Modified",
  "nas.ds.link": "(link)",
  "nas.ds.readonly": "Only a look: files are changed through the share.",
  "nas.ds.ownercol": "Owner",
  "nas.ds.chown": "Change owner",
  "nas.ds.chowntitle": "Change the owner of {0}",
  "nas.ds.chownuser": "New owner",
  "nas.ds.chowngo": "Change the owner",
  "nas.ds.ownernowis": "Its files now belong to {0}.",
  "nas.ds.chownnote": "Every file and folder of this dataset is given to this user and the group keelnas: folders 2770, files 0660, as in a dataset keelNAS makes. The old owners and permissions are not kept. Datasets below it are left as they are. On a big dataset this takes a while; the progress shows here.",
  "nas.ds.needowner": "Its files do not belong to a keelNAS user: change the owner first.",
  "nas.ds.jobcount": "changing the owner: counting files…",
  "nas.ds.jobrun": "changing the owner: {0} of {1}",
  "nas.ds.jobfailed": "owner change failed: {0}",
  "nas.net.old": "This keelNAS is an older version without network settings. Make it again from the market to get them.",
  "nas.make.name": "Name",
  "nas.instances": "keelNAS on this host",
  "nas.ok": "running",
  "nas.alertsn": "{0} to look at",
  "nas.all": "All keelNAS",
  "nas.renameq": "New name:",
  "nas.rename": "Rename",
  "nas.deleteq": "Delete {0}? Its virtual machine and all its disks, the shared files with them, are deleted. This cannot be undone.",
  "nas.deleteinst": "Delete",
  "nas.off": "keelNAS is off: its virtual machine is not running.",
  "nas.start": "Start keelNAS",
  "nas.suspended": "keelNAS is suspended.",
  "nas.resume": "Resume keelNAS",
  "nas.missing": "The virtual machine of this keelNAS is gone (deleted).",
  "nas.tab.network": "Network",
  "nas.tab.backups": "Backup fetching",
  "nas.ar.open": "Search mail",
  "nas.ar.title": "Mail archive in the backups of {0}",
  "nas.ar.what": "keelMail's archive (every message, 30 days each) inside the copies kept here: up to a year back. Searches, views and downloads are recorded.",
  "nas.ar.audit": "Audit log",
  "nas.ar.noaudit": "Nothing yet.",
  "nas.ar.a.search": "search",
  "nas.ar.a.view": "view",
  "nas.ar.a.download": "download",
  "nas.ar.from_d": "From",
  "nas.ar.to_d": "To",
  "nas.ar.dir": "Direction",
  "nas.ar.dir.all": "all",
  "nas.ar.dir.in": "received",
  "nas.ar.dir.out": "sent",
  "nas.ar.dir.internal": "internal",
  "nas.ar.from": "Sender",
  "nas.ar.to": "Recipient",
  "nas.ar.subject": "Subject",
  "nas.ar.att": "Attachment",
  "nas.ar.body": "Text contains",
  "nas.ar.search": "Search",
  "nas.ar.searching": "Searching the copies…",
  "nas.ar.n": "{0} messages",
  "nas.ar.more": "the newest {0} shown: narrow the conditions",
  "nas.ar.missing": "{0} … {1} are not in a backup yet: search them on keelMail.",
  "nas.ar.time": "Time",
  "nas.ar.nosubject": "(no subject)",
  "nas.ar.copy": "From the copy",
  "nas.ar.eml": "Download (.eml)",
  "nas.bk.what": "keelNAS fetches the daily backups of other systems (keelMail, keelAuth, others that offer a pull token) every night with their read-only pull token and keeps them here, encrypted, by its own rules. Whoever breaks into such a system cannot delete them here.",
  "nas.bk.add": "Add a source",
  "nas.bk.addgo": "Check and add",
  "nas.bk.added": "{0} added: the first fetch is at its hour (or “Fetch now”)",
  "nas.bk.token": "Pull token",
  "nas.bk.tokenhint": "Made on the source: keelMail → Backup → Fetched by the backup machine → Make a pull token. keelNAS connects to the source now to check it.",
  "nas.bk.pool": "Storage",
  "nas.bk.hour": "Fetch at",
  "nas.bk.hourhint": "Every day at this hour (UTC: keelNAS has no time zone of its own; 17:00 UTC is 02:00 in Japan). After a failure it tries again every hour.",
  "nas.bk.newtoken": "New pull token (empty: keep)",
  "nas.bk.newtokenhint": "After a new token was made on the source.",
  "nas.bk.keep": "How long to keep",
  "nas.bk.keepd": "Daily copies to keep",
  "nas.bk.keepm": "Monthly copies to keep (the first of each month)",
  "nas.bk.keepnow": "Kept here: the newest {0} daily copies and the first of each of the last {1} months.",
  "nas.bk.source": "Source",
  "nas.bk.state": "State",
  "nas.bk.last": "Last fetched",
  "nas.bk.copies": "Copies",
  "nas.bk.oldest": "oldest {0}",
  "nas.bk.size": "Size",
  "nas.bk.running": "fetching",
  "nas.bk.paused": "paused",
  "nas.bk.failed": "failed",
  "nas.bk.ok": "ok",
  "nas.bk.never": "not yet",
  "nas.bk.now": "Fetch now",
  "nas.bk.fetching": "Fetching: it runs in the background",
  "nas.bk.pause": "Pause",
  "nas.bk.resume": "Resume",
  "nas.bk.delete": "Remove",
  "nas.bk.delq": "Stop fetching {0}?",
  "nas.bk.deldataq": "Also delete the copies kept here ({0})? Cancel keeps them.",
  "nas.bk.none": "No sources yet.",
  "nas.bk.nopool": "Make a storage first: the copies are kept on it.",
  "nas.bk.keyset": "The copies are encrypted with a key that is only on this keelNAS's system disk.",
  "nas.bk.keynone": "The encryption key is made with the first fetch.",
  "nas.bk.showkey": "Show the key",
  "nas.bk.lost": "The backup encryption key is not on this keelNAS (its system disk was replaced without it), so the copies in %s cannot be opened. Enter the saved key, or discard these copies and start again (the next fetch makes a new key).",
  "nas.bk.lostkey": "Enter the saved key",
  "nas.bk.lostreset": "Discard the copies and start again",
  "nas.bk.lostresetq": "Discard all backup copies in %s? They cannot be opened without the old key. The next fetch makes a new key and starts again with full copies.",
  "nas.bk.keyput": "The saved key (64 hex characters)",
  "nas.bk.keyok": "The key is back: the copies open again.",
  "nas.bk.key": "Backup encryption key",
  "nas.bk.keynote": "Keep it somewhere safe (a password manager, on paper). If this keelNAS's system disk is lost, the copies can only be opened with it.",
  "nas.bk.old": "This keelNAS is too old to fetch backups: upgrade it.",
  "nas.bk.max": "Largest copy to take (GiB)",
  "nas.bk.maxhint": "This source sends its files whole every time. A copy larger than this is not kept and the fetch fails: it keeps a source gone wrong from filling the storage.",
  "nas.bk.download": "Download",
  "nas.bk.dltitle": "Download a copy of {0}",
  "nas.bk.dlsnap": "Copy",
  "nas.bk.dlnote": "One .tar file with the source's files as they were in that copy. It is not encrypted: keep it somewhere safe.",
  "nas.bk.dlold": "This keelOS cannot pass a download through: upgrade keelOS.",
  "nas.tab.hardware": "Hardware",
  "nas.hw.what": "Every disk of this keelNAS with what SMART says now: health, temperature, power-on time, reallocated and pending sectors (wear and media errors on NVMe). The health mark opens everything the disk reports about itself. Read from the disks when the page opens and every minute while it is open; a sleeping disk is left asleep and shows the daily check's values.",
  "nas.hw.old": "This keelNAS is too old for the hardware page: upgrade it (overview, upgrade) to a version from 2026-10-14 or later.",
  "nas.hw.storage": "Storage",
  "nas.hw.virtual": "Virtual disks",
  "nas.hw.ndisks": "{0} disks",
  "nas.hw.system": "system",
  "nas.hw.standby": "standby",
  "nas.hw.standbytip": "the disk was asleep and was left so; these are the daily check's values",
  "nas.hw.readat": "read {0}",
  "nas.net": "LAN",
  "nas.net.mode": "Address from",
  "nas.net.dhcp": "DHCP (automatic)",
  "nas.net.static": "Fixed address",
  "nas.net.addr": "Address",
  "nas.net.gw": "Gateway",
  "nas.net.dns": "DNS servers",
  "nas.net.nic": "Network card",
  "nas.net.link": "connected",
  "nas.net.nolink": "no link",
  "nas.net.internal": "keelOS manages keelNAS over its own internal link ({0}), so a wrong setting here can always be corrected.",
  "nas.net.nointernal": "This keelNAS has no internal link to keelOS (it was made before there was one): keelOS reaches it over the LAN, and a wrong address cuts it off. Make it again from the market to get the link.",
  "nas.net.title": "keelNAS on the LAN",
  "nas.net.note": "The new setting takes effect a few seconds after saving. Computers that use the shares by the old address must use the new one.",
  "nas.net.saved": "Saved; keelNAS takes the new address in a few seconds.",
  "nas.names": "Names on the LAN",
  "nas.names.info": "Computers on the LAN find keelNAS under these names (\\\\NAME\\share) without a DNS server. A keelNAS that replaces an old file server can answer the old server\\'s name, so paths written into scanners, shortcuts and scripts keep working.",
  "nas.names.none": "keelNAS answers no name: computers reach it by its address.",
  "nas.names.ok": "answering",
  "nas.names.checking": "checking",
  "nas.names.taken": "{0} has this name; keelNAS answers it once that machine is off the LAN",
  "nas.names.both": "{0} answers this name too",
  "nas.names.title": "Names on the LAN",
  "nas.names.label": "Names",
  "nas.names.hint": "Separated by commas. Up to 15 letters, digits and hyphens each; upper and lower case are the same. Empty: no name.",
  "nas.names.saved": "Saved; keelNAS checks that nobody else has the names and then answers them.",
  "nas.hw.health": "Health",
  "nas.hw.h.tip": "everything this disk reports about itself (SMART, error log)",
  "nas.hw.realloc": "Reallocated/pending",
  "nas.hw.mediaerr": "Media errors",
  "nas.hw.h.mediatip": "the drive's own count of media and data integrity errors (NVMe health log): reads or writes whose data failed its check, counted over the drive's whole life",
  "nas.hw.disks": "Disks",
  "nas.hw.name": "Name",
  "nas.hw.model": "Model",
  "nas.hw.serial": "Serial number",
  "nas.hw.size": "Size",
  "nas.hw.temp": "Temp.",
  "nas.hw.hours": "Power-on",
  "nas.hw.wear": "Life used",
  "nas.hw.passed": "OK",
  "nas.hw.failed": "FAILING",
  "nas.hw.nosmart": "no SMART",
  "nas.hw.h.nvmelog": "NVMe health log (log page 2)",
  "nas.hw.h.title": "{0}: health details",
  "nas.hw.burning": "zeroing and reading back {0}%",
  "nas.hw.burnqueue": "zeroing and reading back: queued",
  "nas.hw.burnformat": "formatting (FORMAT UNIT, then zeroing and reading back) {0}%",
  "nas.tab.move": "Moving",
  "nas.tab.view": "keelView",
  "nas.kv.title": "Photos for keelView",
  "nas.kv.what": "keelView is a picture-frame app for the iPad. When this is on, keelNAS opens a small read-only port on the LAN (HTTPS, port {0}): an iPad that scanned the code below asks to be paired, you accept it here and choose the folder it may show. A paired device can read the photos of that one folder and nothing else; it can never change anything.",
  "nas.kv.old": "This keelNAS is too old for keelView: upgrade it.",
  "nas.kv.on": "Turn on",
  "nas.kv.off": "Turn off",
  "nas.kv.offq": "Turn the photo service off? The port is closed and no device gets photos; the paired devices stay and work again when it is on.",
  "nas.kv.onb": "on",
  "nas.kv.offb": "off",
  "nas.kv.listening": "listening on port {0}",
  "nas.kv.notlistening": "port {0} could not be opened (see the log); it is tried again every minute",
  "nas.kv.isoff": "The service is off: the port is closed.",
  "nas.kv.code": "The code",
  "nas.kv.codewhat": "Scan it with keelView. It only says where this keelNAS is and how to recognise it: it holds no secret and never changes, so it may stay on screen or be printed. Who gets in is decided below.",
  "nas.kv.nocode": "No code: {0}",
  "nas.kv.addrnote": "The code carries this keelNAS's address ({0}). If the address changes, paired devices have to scan again: give keelNAS a fixed address (Network).",
  "nas.kv.waiting": "Devices waiting to be accepted",
  "nas.kv.nowaiting": "None. A device appears here a moment after it scanned the code.",
  "nas.kv.name": "Device",
  "nas.kv.check": "Number",
  "nas.kv.from": "Address",
  "nas.kv.asked": "Asked",
  "nas.kv.checkhint": "Accept only when this number is the one on the iPad's screen.",
  "nas.kv.accept": "Accept",
  "nas.kv.deny": "Turn down",
  "nas.kv.accepttitle": "Accept {0}",
  "nas.kv.acceptnum": "The number on the iPad's screen must be",
  "nas.kv.share": "Share",
  "nas.kv.folder": "Folder it may show",
  "nas.kv.whole": "the whole share",
  "nas.kv.up": "Up",
  "nas.kv.nosub": "No folders below this one.",
  "nas.kv.nphotos": "{0} photos directly in this folder",
  "nas.kv.noshares": "There is no share yet: make one first (Shares).",
  "nas.kv.devices": "Paired devices",
  "nas.kv.nodevices": "None yet.",
  "nas.kv.paired": "Paired",
  "nas.kv.seen": "Last seen",
  "nas.kv.notseen": "not since keelNAS started",
  "nas.kv.remove": "Remove",
  "nas.kv.removeq": "Remove {0}? It gets no photos from now on; to use it again its code has to be scanned and accepted again.",
  "nas.mv.old": "This keelNAS is too old to move data: upgrade it.",
  "nas.mv.src": "Let another keelNAS fetch from here",
  "nas.mv.srcwhat": "A token lets another keelNAS read this one's datasets over the LAN and move them over to itself. It can only read; the one thing it changes here is a snapshot of its own, kept until its move ends. Revoke the token when the move is done.",
  "nas.mv.newtok": "New token",
  "nas.mv.make": "Make",
  "nas.mv.tokid": "Token",
  "nas.mv.host": "Address",
  "nas.mv.allow": "Allowed IP",
  "nas.mv.created": "Made",
  "nas.mv.any": "any",
  "nas.mv.revoke": "Revoke",
  "nas.mv.revokeq": "Revoke token {0}? It stops working at once; a move that uses it stops. With the last token the port closes.",
  "nas.mv.notok": "No tokens.",
  "nas.mv.openb": "open",
  "nas.mv.closedb": "closed",
  "nas.mv.listening": "Port {0} is listening, for the tokens below only.",
  "nas.mv.closed": "Port {0} opens only while there is a token.",
  "nas.mv.notlistening": "There is a token but port {0} is not listening: keelNAS tries again every minute.",
  "nas.mv.allowhint": "Only this address of the other keelNAS is let in. Empty: any address.",
  "nas.mv.hosthint": "The address the other keelNAS connects to. Empty: this keelNAS's LAN address.",
  "nas.mv.line": "The token",
  "nas.mv.lineonce": "This line is shown only now. Once this window is closed it cannot be shown again; if it is lost, revoke the token and make a new one.",
  "nas.mv.linewhere": "Paste it on the other keelNAS: Moving → Move from another keelNAS → New move.",
  "nas.mv.copy": "Copy",
  "nas.mv.copied": "Copied.",
  "nas.mv.copyhand": "This browser does not let the page copy: select the line and copy it by hand.",
  "nas.mv.dst": "Move from another keelNAS",
  "nas.mv.dstwhat": "This keelNAS fetches the data from the other one with a token made there (Moving → Let another keelNAS fetch from here). The other keelNAS only reads and keeps its data.",
  "nas.mv.new": "New move",
  "nas.mv.none": "No moves.",
  "nas.mv.nopool": "Make a storage first: the data needs a place here.",
  "nas.mv.source": "Source",
  "nas.mv.ds": "Datasets",
  "nas.mv.state": "State",
  "nas.mv.progress": "Received",
  "nas.mv.started": "Started",
  "nas.mv.ended": "ended",
  "nas.mv.details": "Details",
  "nas.mv.s.running": "running",
  "nas.mv.s.failed": "failed",
  "nas.mv.s.received": "received: waiting for Finish",
  "nas.mv.s.done": "finished",
  "nas.mv.s.cancelled": "cancelled",
  "nas.mv.p.snapshot": "snapshot on the source",
  "nas.mv.p.estimate": "estimating",
  "nas.mv.p.transfer": "receiving",
  "nas.mv.p.settings": "users and settings",
  "nas.mv.continue": "Continue",
  "nas.mv.cancel": "Cancel move…",
  "nas.mv.finish": "Finish…",
  "nas.mv.forget": "Forget",
  "nas.mv.cancelq": "Cancel the move from {0}?\n\nWhat was received here so far ({1}) is destroyed, and the source drops this move's snapshot. Users already made here stay.",
  "nas.mv.finishq": "Finish the move from {0}?\n\n· The received datasets become normal ones here (read-write).\n· Shares here go live: {1}\n· iSCSI targets go live: {2}\n· The source deletes this move's snapshot; its data stays there.\n\nStop using these shares and iSCSI targets on the source first.",
  "nas.mv.finishpw": "Afterwards these people must set a new password here: {0}",
  "nas.mv.finished": "The move is finished.",
  "nas.mv.viewtitle": "Move from {0}",
  "nas.mv.from": "On the source",
  "nas.mv.to": "Here",
  "nas.mv.what": "Kind",
  "nas.mv.size": "To send",
  "nas.mv.bytes": "Received",
  "nas.mv.of": "{0} of {1}",
  "nas.mv.snapsnote": "Snapshots: the picked ones and the current content (a snapshot taken on the source at the start).",
  "nas.mv.receivednote": "Everything is here, read-only and not shared yet. Finish makes it live.",
  "nas.mv.notes": "Notes",
  "nas.mv.pwlist": "These people must set a new password after the move (passwords do not move over): {0}",
  "nas.mv.token": "Token of the other keelNAS",
  "nas.mv.tokhint": "Made on the other keelNAS: Moving → Let another keelNAS fetch from here → New token. One line starting with kbk1.",
  "nas.mv.pair": "Connect",
  "nas.mv.other": "Another token",
  "nas.mv.pools": "Storage there",
  "nas.mv.poolfree": "{0} free of {1}",
  "nas.mv.shares": "Shares there",
  "nas.mv.mode": "Way",
  "nas.mv.m.all": "Move everything",
  "nas.mv.m.all.note": "The datasets with their history, shares, iSCSI volumes and users, as they are. Needs more free space here than what is sent.",
  "nas.mv.m.files": "Pick files",
  "nas.mv.m.files.note": "Tick folders and files; only their current content is copied.",
  "nas.mv.soon": "coming",
  "nas.mv.kind.share": "share {0}",
  "nas.mv.kind.lun": "iSCSI {0}",
  "nas.mv.kind.none": "not shared",
  "nas.mv.unshared": "Not shared there (left by another system, for example): moved only when ticked.",
  "nas.mv.rename": "New name",
  "nas.mv.renamehint": "New name: empty keeps the name. The share's or iSCSI target's name changes with it.",
  "nas.mv.snaps": "Snapshots",
  "nas.mv.sall": "All history",
  "nas.mv.snone": "Only the current content",
  "nas.mv.spick": "Pick",
  "nas.mv.snote": "The current content always moves: a snapshot is taken on the source when the move starts. Snapshots left out are not sent, nor the data only they hold.",
  "nas.mv.npicked": "{0} of {1} snapshots",
  "nas.mv.nsnaps": "{0} + current content",
  "nas.mv.pool": "Into",
  "nas.mv.check": "Check",
  "nas.mv.start": "Start",
  "nas.mv.stale": "The choice changed since the check: check again.",
  "nas.mv.est": "To send {0} · needed here with a tenth kept free {1} · free here {2}",
  "nas.mv.missing": "{0} missing",
  "nas.mv.prob.clash": "Already here (rename the item or leave it out)",
  "nas.mv.prob.uid": "User ids that are someone else here",
  "nas.mv.prob.gid": "Group ids that are another group here",
  "nas.mv.prob.space": "Not enough space",
  "nas.mv.prob.other": "Other problems",
  "nas.mv.okb": "ready",
  "nas.mv.ok": "Nothing in the way: the move can start.",
  "nas.mv.nottaken": "Not moved: {0}",
  "nas.mv.items": "Items",
  "nas.mv.s.selecting": "picking",
  "nas.mv.p.changes": "comparing with the source",
  "nas.mv.p.target snapshot": "snapshot here",
  "nas.mv.p.delete": "deleting here",
  "nas.mv.p.share": "making the share",
  "nas.mv.p.check": "checking",
  "nas.mv.f.sharethere": "Share there",
  "nas.mv.f.noshare": "The other keelNAS has nothing to pick files from.",
  "nas.mv.f.pickhint": "Pick one share. A snapshot of it is taken there now: the folders, their sizes and the files are all read from it, so what moves is the content of this moment; the share stays in use there.",
  "nas.mv.f.open": "Read its folders",
  "nas.mv.f.from": "From share {0} of {1}",
  "nas.mv.f.tickhint": "Tick folders and files; a ticked folder takes everything below it. The other keelNAS counts the folder sizes; until it is done the move cannot start.",
  "nas.mv.f.name": "Name",
  "nas.mv.f.size": "Size",
  "nas.mv.f.files": "Files",
  "nas.mv.f.modified": "Modified",
  "nas.mv.f.counting": "counting…",
  "nas.mv.f.included": "included: the folder above is ticked",
  "nas.mv.f.link": "(link)",
  "nas.mv.f.empty": "Empty folder.",
  "nas.mv.f.more": "Show {0} more ({1} not shown)",
  "nas.mv.f.trunc": "Only the first {0} entries of this folder are listed: tick the folder to take all of it.",
  "nas.mv.f.line": "Selected {0} · free here {1} · needed {2} (selected + 5 %)",
  "nas.mv.f.into": "Into share",
  "nas.mv.f.newshare": "a new share",
  "nas.mv.f.newname": "Name of the new share",
  "nas.mv.f.owner": "Owner of files whose owner is not a user here",
  "nas.mv.f.ownerhint": "A file keeps its owner when a user of the same name is here; the others get this user.",
  "nas.mv.f.choose": "– choose –",
  "nas.mv.f.keepopen": "The move waits in the list while you pick (Details opens this again). Cancel lets the other keelNAS delete its snapshot.",
  "nas.mv.f.est": "Selected {0} · needed here with 5 % kept free {1} · free here {2}",
  "nas.mv.f.tonew": "Into a new share {0}",
  "nas.mv.f.toold": "Into the share {0} that is here",
  "nas.mv.f.tohere": "share {0} here",
  "nas.mv.f.tonewhere": "share {0} here (new)",
  "nas.mv.f.ownerline": "files whose owner is not here: {0}",
  "nas.mv.f.item": "Ticked",
  "nas.mv.f.dir": "folder",
  "nas.mv.f.file": "file",
  "nas.mv.f.prob.counting": "Still counting",
  "nas.mv.f.prob.space": "Not enough space",
  "nas.mv.f.prob.share": "The share here",
  "nas.mv.f.prob.owner": "Owner",
  "nas.mv.f.prob.item": "Ticked items",
  "nas.mv.f.ok": "Nothing in the way: the files can be copied.",
  "nas.mv.f.over": "Already in share {0} here: what has the same name in these is overwritten.",
  "nas.mv.f.oversure": "Overwrite what has the same name",
  "nas.mv.f.overdone": "Already in share {0} before the move (same names overwritten): {1}",
  "nas.mv.f.st.done": "here",
  "nas.mv.f.st.now": "copying",
  "nas.mv.f.st.broken": "broken off: goes on from where it stopped",
  "nas.mv.f.st.wait": "waiting",
  "nas.mv.f.resumed": "went on {0}×",
  "nas.mv.f.rerunning": "Running again: {0}",
  "nas.mv.f.keepnote": "Do not change the files of these folders here before Finish: running again overwrites or deletes them (the snapshot it takes here first keeps them).",
  "nas.mv.f.check": "Check",
  "nas.mv.f.checked": "Checked {0}: every ticked item is here as in the source's snapshot.",
  "nas.mv.f.checkbad": "Checked {0}: some items differ from the source's snapshot.",
  "nas.mv.f.nf": "{0} files · {1}",
  "nas.mv.f.diff": "{0} differences",
  "nas.mv.f.andmore": "… and {0} more",
  "nas.mv.f.resend": "Resend this item",
  "nas.mv.f.changes": "Changed on the source since its snapshot",
  "nas.mv.f.same": "The source and here are the same.",
  "nas.mv.f.c.added": "Added",
  "nas.mv.f.c.modified": "Changed",
  "nas.mv.f.c.deleted": "Deleted",
  "nas.mv.f.c.moved_out": "Moved out of the ticked folders",
  "nas.mv.f.c.count": "{0} · {1}",
  "nas.mv.f.deletednote": "running again deletes these here",
  "nas.mv.f.movednote": "These are still on the source (where they are now is shown), only outside what was ticked. Running again deletes them here. To keep them, tick the folder they are in now and move it too, or leave it so and finish.",
  "nas.mv.f.now": "now {0}",
  "nas.mv.f.tree": "with everything below",
  "nas.mv.f.dropped": "{0} files reported as changed were only read (same status change time): left out.",
  "nas.mv.f.rerun": "Run again…",
  "nas.mv.f.recheck": "Check again",
  "nas.mv.f.finish": "Leave it so: finish…",
  "nas.mv.f.rerunq": "Run the move from {0} again?\n\n· A snapshot of share {1} is taken here first: what is overwritten or deleted can be found in it again.\n· {2} files and folders are fetched from the source ({3}).\n· {4} are deleted here.\n\nThen everything is checked again.",
  "nas.mv.f.finishq": "Finish the move from {0}?\n\nThe other keelNAS deletes this move's snapshot. The files here stay as they are, in share {1}; nothing more is fetched.",
  "nas.mv.f.cancelq": "Cancel the move from {0}?\n\nNothing more is fetched, and the other keelNAS deletes this move's snapshot. The files already copied here ({1}) stay in share {2}.",
  "nas.mv.f.dropq": "Stop picking files from {0}?\n\nThe other keelNAS deletes the snapshot taken for it. Nothing was copied.",
  "nas.mv.f.runs": "Run again {0}×",
  "nas.mv.f.heresnaps": "Snapshots taken here before running again (among the share's snapshots): {0}",
  "nas.mv.f.ckok": "same",
  "nas.mv.f.hereonly": "Only here, not in the source's snapshot: {0} files · {1}. They were here before (or were added here); that is no difference, and running again does not delete them.",
  "nas.mv.f.hereonlyn": "{0} only here",
  "nas.mv.f.srcsnap": "The source's snapshot of this move holds {0} there; it stays until Finish.",
  "nas.mv.f.srcsnapold": "The source's snapshot of this move held {0} there ({1}); the other keelNAS does not answer now.",
  "nas.mv.f.srcsnapunk": "How much the source's snapshot holds is not known: the other keelNAS does not answer.",
  "nas.mv.f.rerunbytes": "Fetched by running again: {0}",
  "nas.mv.msg.item.unknown": "The source has no dataset {0} to move.",
  "nas.mv.msg.item.twice": "{0} is in the list twice.",
  "nas.mv.msg.item.rename": "New name {0}: lower-case letters, digits, - and _, a letter first, at most 32.",
  "nas.mv.msg.item.snapshots": "Snapshots: all, none or picked.",
  "nas.mv.msg.item.nothing": "Nothing to move.",
  "nas.mv.msg.snapshot.unknown": "{0} has no snapshot {1}.",
  "nas.mv.msg.dataset.exists": "Dataset {0} is here already: rename this item or leave it out.",
  "nas.mv.msg.share.exists": "Share {0} is here already: rename this item or leave it out.",
  "nas.mv.msg.iscsi.exists": "iSCSI target {0} is here already ({1}): rename this item or leave it out.",
  "nas.mv.msg.iscsi.volume": "The iSCSI target's volume would be {0}, not {1}.",
  "nas.mv.msg.uid.name": "User {0} is uid {1} on the source and uid {2} here. Tick “remap the owners” to move anyway.",
  "nas.mv.msg.uid.id": "Uid {0} is {1} on the source and {2} here. Tick “remap the owners” to move anyway.",
  "nas.mv.msg.gid.name": "Group {0} is gid {1} on the source and gid {2} here. Tick “remap the owners” to move anyway.",
  "nas.mv.msg.gid.id": "Gid {0} is group {1} on the source and {2} here. Tick “remap the owners” to move anyway.",
  "nas.mv.msg.space.all": "Not enough space on {0}: {1} to send, {2} with a tenth kept free, {3} free: {4} missing.",
  "nas.mv.msg.note.keelauthuser": "keelAuth user {0} (uid {1}) is not on this keelNAS: connect it to the same keelAuth.",
  "nas.mv.msg.note.keelauthgrp": "keelAuth group {0} (gid {1}) is not on this keelNAS: connect it to the same keelAuth.",
  "nas.mv.msg.note.unknownnames": "Share {0} names {1}, unknown here: they get in only once they exist here.",
  "nas.mv.msg.task.exists": "{0} is here already: left as it is.",
  "nas.mv.msg.note.srckept": "The source kept {0}@{1}: {2}",
  "nas.mv.msg.note.snapstays": "{0}@{1} stays here: {2}",
  "nas.mv.msg.note.dsstays": "{0} stays: {1}",
  "nas.mv.msg.note.apply": "Applying the settings: {0}",
  "nas.mv.msg.sync.twice": "This keelNAS already keeps itself in sync from that one into this storage (sync {0}).",
  "nas.mv.msg.sync.taken": "{0} is already kept in sync by sync {1}.",
  "nas.mv.msg.sync.nocommon": "{0} is here already and has no snapshot in common with the source: leave it out, or remove it here first.",
  "nas.mv.msg.sync.lun": "{0} is an iSCSI target here: remove the target here first.",
  "nas.mv.msg.sync.adopt": "{0} is here already. It can go on from {1}: what was changed here since is rolled back and {2} newer snapshots here are destroyed. Tick the box below to allow it.",
  "nas.mv.msg.note.kept": "Kept in sync from here on (sync {0}).",
  "nas.sy.title": "Keep in sync: this keelNAS as another one's backup",
  "nas.sy.what": "This keelNAS fetches the other one's shares and snapshots on a schedule and keeps them read-only. Nothing of it is shared here. If the other keelNAS is lost, \"Make this the main one\" turns the copies into shares with the same names and lists.",
  "nas.sy.new": "Keep in sync…",
  "nas.sy.none": "Not keeping in sync from any keelNAS.",
  "nas.sy.source": "From",
  "nas.sy.schedule": "When",
  "nas.sy.daily": "Every day at {0}",
  "nas.sy.every": "Every {0} h",
  "nas.sy.hourly": "Every hour",
  "nas.sy.state": "State",
  "nas.sy.last": "Last complete",
  "nas.sy.never": "never",
  "nas.sy.running": "running, {0}",
  "nas.sy.ok": "in sync",
  "nas.sy.failed": "failed",
  "nas.sy.paused": "paused",
  "nas.sy.run": "Sync now",
  "nas.sy.settings": "Settings",
  "nas.sy.details": "Datasets",
  "nas.sy.promote": "Make this the main one…",
  "nas.sy.stop": "Stop…",
  "nas.sy.token": "Token line of the other keelNAS",
  "nas.sy.tokhint": "Made on the other keelNAS: Moving → Let another keelNAS fetch from here → New token. Keep the token there for as long as this sync runs.",
  "nas.sy.check": "Check",
  "nas.sy.start": "Start keeping in sync",
  "nas.sy.mode.new": "new: {0} to fetch",
  "nas.sy.mode.adopt": "here already: goes on from {0}",
  "nas.sy.adoptbox": "Roll the datasets that are here already back to the common snapshot (changes and newer snapshots here are lost; their shares here are removed)",
  "nas.sy.follow": "Shares made later on the other keelNAS join by themselves",
  "nas.sy.sched.day": "Once a day",
  "nas.sy.sched.n": "Every N hours",
  "nas.sy.schedhint": "Runs five minutes past the hour (UTC: 17:00 UTC is 02:00 in Japan); after a failure it tries again every hour. A storage check running at the same time only makes it slower.",
  "nas.sy.keep": "What stays here",
  "nas.sy.keep.hourly": "Hourly snapshots (newest)",
  "nas.sy.keep.days": "Daily and weekly snapshots (days)",
  "nas.sy.keep.months": "First snapshot of each month (months)",
  "nas.sy.keephint": "This is this keelNAS's own rule: it can keep more than the other one, and no sync changes it. Snapshots made by hand on the other keelNAS always stay.",
  "nas.sy.pausedbox": "Paused (no runs, no alerts)",
  "nas.sy.ds": "Dataset here",
  "nas.sy.point": "In sync as of",
  "nas.sy.behind": "Behind",
  "nas.sy.behindv": "{0} snapshots, {1}",
  "nas.sy.behind0": "nothing",
  "nas.sy.gone": "no longer on the source",
  "nas.sy.drop": "Leave out",
  "nas.sy.dropq": "Leave {0} out of the sync? Its copy here stays as it is (read-only). It is not taken again by itself.",
  "nas.sy.untracked": "Shares on the other keelNAS that are not in this sync:",
  "nas.sy.add": "Add",
  "nas.sy.nosrc": "The other keelNAS does not answer: {0}",
  "nas.sy.promotetitle": "Make this keelNAS the main one for {0}'s data",
  "nas.sy.promotewhat": "The copies become read-write shares of this keelNAS with the names and lists the other one had at the last sync; syncing stops. Do it only when the other keelNAS no longer serves these shares: first disconnect the users there, then \"Sync now\", then this. iSCSI targets must be switched off there first.",
  "nas.sy.force": "The other keelNAS is gone or cannot be brought up to date: take the copy as it is",
  "nas.sy.names": "Also answer to the other keelNAS's names on the network ({0})",
  "nas.sy.promotego": "Make this the main one",
  "nas.sy.promoted": "This keelNAS is the main one now: {0} datasets.",
  "nas.sy.stoptitle": "Stop keeping in sync from {0}",
  "nas.sy.stopwhat": "The copies stay here read-only with their snapshots, unless you tick the box.",
  "nas.sy.destroy": "Destroy the copies this sync made here",
  "nas.sy.stopgo": "Stop",
  "nas.sy.keepmove": "Keep in sync…",
  "nas.sy.keepmoveq": "Keep these datasets in sync from {0} instead of finishing the move? They stay read-only and are not shared here; this keelNAS fetches the changes every day (the schedule can be changed afterwards).",
  "nas.sy.served": "Backed up by",
  "nas.sy.servedrow": "{0}: last fetched {1}, {2} datasets",
  "nas.sy.old": "This keelNAS is too old to keep in sync: upgrade it.",
  "nas.mv.p.remapping": "remapping the owners",
  "nas.mv.remap": "After the move, give the files to the users here (remap the owners)",
  "nas.mv.remaphint": "The two keelNAS numbered their users on their own, so the same person has another number here. With this tick, Finish first changes the owner and the permission entries of every file to the numbers here, and only then do the shares go live.",
  "nas.mv.remapmap": "Owners after the move ({0} file systems are walked at Finish)",
  "nas.mv.remapname": "Name",
  "nas.mv.remapthere": "Number there",
  "nas.mv.remaphere": "Number here",
  "nas.mv.remapuser": "user",
  "nas.mv.remapgroup": "group",
  "nas.mv.remapnew": "made by the move",
  "nas.mv.remapold": "is here already",
  "nas.mv.remapnone": "Nothing to remap: every number is the same here.",
  "nas.mv.finishremap": "\n\nFirst the owners are changed to the numbers here ({0} file systems): with many files this can take long. The shares go live only afterwards.",
  "nas.mv.remapcol": "Owners",
  "nas.mv.remapprog": "Remapping the owners: {0} of about {1} entries",
  "nas.mv.rs.wait": "waiting",
  "nas.mv.rs.walking": "{0} of about {1}",
  "nas.mv.rs.done": "done: {0} entries, {1} owners and {2} permission lists changed",
  "nas.mv.rs.redone": "walked again after a cut-off: {0}×",
  "nas.mv.msg.uid.kaname": "keelAuth user {0} is uid {1} on the source and uid {2} here: keelAuth users are never remapped; connect both keelNAS to the same keelAuth.",
  "nas.mv.msg.uid.kaid": "Uid {0} is keelAuth user {1} on the source and {2} here: keelAuth users are never remapped.",
  "nas.mv.msg.gid.kaname": "keelAuth group {0} is gid {1} on the source and gid {2} here: keelAuth groups are never remapped; connect both keelNAS to the same keelAuth.",
  "nas.mv.msg.gid.kaid": "Gid {0} is keelAuth group {1} on the source and {2} here: keelAuth groups are never remapped.",
  "nas.mv.msg.note.remap": "Finish first changes the owners and permission entries in {0} file systems to the numbers here (before the shares go live; long with many files). The snapshots brought along keep the source's numbers: “Previous versions” shows the old owners' numbers.",
  "nas.mv.msg.remap.entries": "Remapping {0}: {1} entries could not be changed: {2}",
  "nas.mv.msg.remap.nosnap": "Remapping {0} was cut off and its snapshot {1} is gone: it cannot be walked again safely.",
  "nas.mv.msg.pick.badpath": "Bad path {0}: tick folders or files below the share's top.",
  "nas.mv.msg.pick.nothing": "Nothing ticked.",
  "nas.mv.msg.pick.tree": "{0}: {1}",
  "nas.mv.msg.pick.unknown": "The source's snapshot has no {0}.",
  "nas.mv.msg.pick.counting": "The other keelNAS is still counting the sizes: start when every ticked folder has its size.",
  "nas.mv.msg.pick.sharebad": "Share {0}: {1}",
  "nas.mv.msg.pick.sharename": "Bad share name {0}: letters, digits, - and _, a letter first, at most 32, and maybe a $ at the end.",
  "nas.mv.msg.pick.nopool": "No storage {0} here for the new share.",
  "nas.mv.msg.pick.dsexists": "Dataset {0} is here already: give the share another name.",
  "nas.mv.msg.pick.noowner": "Choose the user here who gets the files whose owner is not a user here.",
  "nas.mv.msg.pick.ownerbad": "There is no user {0} here.",
  "nas.mv.msg.pick.space": "Not enough space: {0} ticked, {1} with 5 % kept free, {2} free: {3} missing.",
  "nas.mv.msg.pick.over": "{0} is already in share {1}: what has the same name is overwritten.",
  "nas.mv.msg.pick.keep": "Do not change the files of these folders here before Finish: running again overwrites or deletes them (the snapshot it takes here first keeps them).",
  "nas.mv.msg.pick.acl": "{0} permission entries for people who are not on this keelNAS were left out: {1}",
  "nas.mv.msg.pick.notdeleted": "Not deleted {0}: {1}",
  "nas.mv.msg.check.missing": "missing here: {0}",
  "nas.mv.msg.check.type": "{0} is a {1} here, a {2} on the source",
  "nas.mv.msg.check.size": "{0} has {1} bytes here, {2} on the source"
 },
 "zh": {
  "nas.make.market": "到市场里获取 keelNAS",
  "nas.what": "keelNAS 是这台主机上一台虚拟机里的小 NAS：共享文件夹（SMB）和 iSCSI，带快照和有保护的存储。在这里管理。",
  "nas.make.title": "部署一台 keelNAS",
  "nas.make.go": "部署并启动",
  "nas.make.image": "keelNAS 版本",
  "nas.make.net": "网络",
  "nas.make.ram": "内存（GiB）",
  "nas.make.data": "数据盘，放在主机的池上（GiB，0 = 不要）",
  "nas.make.note": "系统盘 20 GiB，从包里生成。主机上的盘和控制器可以之后在这台虚拟机的页面上交给它。",
  "nas.waiting": "keelNAS 正在启动，好了以后这里会自己出现，一般不到一分钟。",
  "nas.thevm": "这台虚拟机",
  "nas.forget": "忘掉这台 keelNAS",
  "nas.forgetq": "忘掉这台 keelNAS？虚拟机和数据都留着，只是这个页面不再管它。",
  "nas.edit": "编辑",
  "nas.editshare": "谁能用 {0}",
  "nas.passwd": "改密码",
  "nas.passwdof": "{0} 的新密码",
  "nas.protectbtn": "加保护",
  "nas.protecttitle": "给{0}加保护",
  "nas.protectnote": "这块盘会成为这个存储的镜像。盘上原有的内容会被清掉。",
  "scrub.every.auto": "每 30 天",
  "nas.scrub.auto": "上次检查 30 天后，{0}",
  "nas.scrub.utc": "UTC",
  "nas.scrub.note": "检查会把存储上的数据全部读一遍，镜像能修的就修好。共享照常能用，只是检查时慢一些。\"每 30 天\"是上一次检查满 30 天后再查。时间是 UTC：keelNAS 没有自己的时区。",
  "nas.scrub.nobytes": "用了 {0}（没有记录速度）",
  "nas.scrub.left": "还要 {0}",
  "nas.scrub.lastnone": "还没检查过。",
  "nas.scrub.superseded": "还没看到结束，就被下一次扫描接替了",
  "nas.dev.disk": "盘",
  "nas.dev.state": "状态",
  "nas.dev.size": "大小",
  "nas.attach.title": "给 {0} 加一块盘",
  "nas.attach.hint": "这块盘成为数据的又一份副本（镜像）；存储会把数据全部复制上去，这里显示为 resilver。盘上原有的内容会被清掉。它不能比要镜像的盘小。",
  "nas.detachq": "把 {0} 从 {1} 里拿出来？数据还在别的盘上；只剩一块盘时，在再加一块盘之前存储没有第二份。",
  "nas.replace": "更换",
  "nas.replace.title": "更换 {0}",
  "nas.replace.hint": "新盘接替 {0}：存储把数据复制上去（resilver），完成后放掉旧盘。新盘上原有的内容会被清掉；它不能比旧盘小。",
  "nas.replace.missing": "{0}（不在了，原来是 {1}）",
  "nas.export": "导出",
  "nas.export.title": "导出 {0}",
  "nas.export.note": "存储连同数据离开 keelNAS，比如要把它的盘搬到另一台机器。要先删掉它上面的共享和 LUN。以后可以在\"盘上找到的池\"里重新导入。",
  "nas.delete": "删除",
  "nas.delete.title": "删除 {0}",
  "nas.delete.note": "这个存储上的一切都会被销毁，它的盘重新空出来。不能撤销。要先删掉它上面的共享和 LUN。",
  "nas.confirmname": "输入存储的名字（{0}）确认",
  "nas.expand.note": "这个存储还能大 {0}：它的盘比它用的大（大盘换了小盘）。",
  "nas.expandq": "把 {0} 扩到盘的全部大小（zpool online -e）？什么都不会被清掉；以后不能再缩小。",
  "nas.expanded": "{0} 现在是 {1}",
  "nas.labelclear": "清除标签",
  "nas.labelclear.title": "清除 {0} 上的 ZFS 标签",
  "nas.labelclear.note": "盘 {0} 上有池 {1} 的标签，这个池没有导入。清除后这个池在这块盘上的东西就没了；之后这块盘可以用来建存储。",
  "nas.labelclear.confirm": "输入 {0} 确认",
  "nas.devhelp": "加盘：数据多一份副本（单盘变镜像）。拿出：一块盘离开镜像（最后一块能用的盘不行）。更换：新盘接替不在了、坏了或者较小的盘。",
  "nas.pickdisks": "选一块盘，或者两块盘存同样的内容。",
  "nas.keepnote": "0 = 不做这一种。手动打的快照不会被自动删除。",
  "nas.newuser": "新建用户",
  "nas.newlun": "新建 LUN",
  "nas.noshares": "还没有共享。",
  "nas.noluns": "还没有 LUN。",
  "nas.tab.overview": "概览",
  "nas.tab.storage": "存储",
  "nas.tab.shares": "共享",
  "nas.tab.users": "用户",
  "nas.tab.iscsi": "iSCSI",
  "nas.alerts": "需要处理",
  "nas.alert.pool_degraded": "{0} 有一块盘不工作了：数据现在没有保护。请换盘。",
  "nas.alert.pool_no_protection": "{0} 只有一块盘：盘坏了数据就没了。加一块盘可以保护它。",
  "nas.alert.pool_full": "{0} 快满了。",
  "nas.alert.disk_failing": "盘 {0} 报告自己快坏了。请换掉。",
  "nas.alert.scrub_errors": "上一次检查 {0} 时发现了修不好的错误。",
  "nas.alert.apply_failed": "keelNAS 没能把设置落实：{0}",
  "nas.alert.snapshot_failed": "{0} 的快照没打成。",
  "nas.alert.name_conflict": "局域网上有另一台机器也在应答名字 {0}。",
  "nas.snaps": "快照",
  "nas.snapsof": "{0} 的快照",
  "nas.snapnow": "现在打一个",
  "nas.nosnaps": "还没有快照：有改动时每小时自动打一个。",
  "nas.snaptime": "时间",
  "nas.snapclass": "类型",
  "nas.class.hourly": "每小时",
  "nas.class.daily": "每天",
  "nas.class.weekly": "每周",
  "nas.class.manual": "手动",
  "nas.delsnapq": "删除 {0} 的这个快照？",
  "nas.snapnote": "在 Windows 里：右键点共享里的文件或文件夹，属性，以前的版本。",
  "nas.keep": "自动快照设定",
  "nas.keep.hourly": "每小时的",
  "nas.keep.daily": "每天的",
  "nas.keep.weekly": "每周的",
  "nas.save": "保存",
  "nas.saved": "已保存",
  "nas.smartbad": "快坏了",
  "nas.none": "这台主机上没有 keelNAS。",
  "nas.down": "keelNAS 没有应答。",
  "nas.retry": "再试一次",
  "nas.healthy": "正常",
  "nas.storage": "存储",
  "nas.storagen": "存储 {0}",
  "nas.nostorage": "还没有存储。",
  "nas.nodisks": "没有空闲的盘：先给 keelNAS 虚拟机加一块盘。",
  "nas.disk.busy": "keelNAS 不用的盘",
  "nas.disk.foreign": "属于没有导入的池 {0}：keelNAS 绝不往上写（要用里面的数据就导入这个池）",
  "nas.disk.destroyed": "上面有已销毁的池 {0}：数据还可能救回来，keelNAS 不往上写",
  "nas.disk.inpool": "在池 {0} 里",
  "nas.disk.parts": "不是空盘：有 {0} 分区",
  "nas.disk.fs": "不是空盘：有 {0} 文件系统",
  "nas.disk.data": "不是空盘：开头有数据",
  "nas.disk.unknown": "检查不了：不用",
  "nas.imp.found": "盘上找到的池",
  "nas.imp.what": "这些 ZFS 池是在别处建的，还没有导入。keelNAS 不碰它们的盘；要用就导入，数据原样保留。",
  "nas.imp.disks": "{0} 块盘",
  "nas.imp.raw": "原始容量",
  "nas.imp.lastby": "上次被另一个系统使用（{0}）",
  "nas.imp.btn": "导入",
  "nas.imp.go": "导入这个池",
  "nas.imp.title": "导入池 {0}",
  "nas.imp.note": "池和数据保持原样（不升级，不改任何设置）。它的文件系统挂在 keelNAS 里的 {0} 下面，原来的挂载点盖不住系统。和每个存储一样，keelNAS 会在池里存一份自己的设置。",
  "nas.imp.taken": "keelNAS 里已经有叫 {0} 的池：给这个池换个名字再导入（新名字会写进池里）。",
  "nas.imp.name": "名字",
  "nas.imp.otherhost": "这个池上次由另一个系统（{0}）使用。那个系统已经不再用这些盘：接管这个池。",
  "nas.protected": "有保护",
  "nas.unprotected": "没有保护",
  "nas.onhost": "在主机的存储上",
  "nas.addprotect": "用 {0}（{1}）加保护",
  "nas.protectq": "把 {0} 加进 {1} 做镜像？{0} 上原有的内容会被清掉。",
  "nas.newstorage": "新建存储",
  "nas.mirror": "保护数据：两块盘存同样的内容（推荐）",
  "nas.twoneedmirror": "不提供两块盘合在一起又没有保护的做法：请建两个存储。",
  "nas.make": "建立存储",
  "nas.users": "用户",
  "nas.usersnote": "谁能打开共享。这些不是 keelOS 的登录账号。",
  "nas.username": "用户名",
  "nas.password": "密码",
  "nas.adduser": "添加用户",
  "nas.delete": "删除",
  "nas.deluserq": "删除用户 {0}？它会从所有共享里去掉。",
  "nas.shares": "共享",
  "nas.share": "共享",
  "nas.address": "地址",
  "nas.rw": "可读写",
  "nas.ro": "只读",
  "nas.noaccess": "不能访问",
  "nas.acc.who": "有权限的用户和组",
  "nas.acc.none": "还没有人：在下面添加用户或组。",
  "nas.acc.adduser": "添加用户…",
  "nas.acc.addgroup": "添加组…",
  "nas.acc.remove": "移除",
  "nas.acc.gone": "{0}（已不存在）",
  "nas.imp.destroyed": "已销毁",
  "nas.imp.recover": "恢复",
  "nas.imp.recovertitle": "恢复池 {0}",
  "nas.imp.recovergo": "恢复这个池",
  "nas.imp.recovernote": "这个池被销毁了（zpool destroy），但只要磁盘没被写过，数据还在。恢复会把它按销毁时的样子重新导入。",
  "nas.manager": "管理",
  "nas.managernote": "管理的人对共享里的一切有完全控制，每个文件夹都进得去（不管它的名单怎么写），也能在 Windows 的“属性 → 安全”里改权限。",
  "nas.rootmanagers": "只有管理的人能在共享的根目录新建、改名、删除文件夹",
  "nas.folders": "文件夹",
  "nas.foldersof": "{0} 的文件夹",
  "nas.folder": "文件夹",
  "nas.fd.who": "谁能用",
  "nas.fd.likeshare": "和共享一样",
  "nas.fd.plus": "和共享一样，另加 {0}",
  "nas.fd.mgronly": "只有管理的人",
  "nas.fd.other": "另有在 Windows 里设的",
  "nas.fd.new": "新建文件夹",
  "nas.fd.make": "建立文件夹",
  "nas.fd.namehint": "Windows 接受的名字都行：不能有 \\ / : * ? \" < > |，不能以空格或点结尾。",
  "nas.fd.mode.share": "和共享一样：能用这个共享的人都能用",
  "nas.fd.mode.own": "只有这些人（和共享的管理的人）",
  "nas.fd.note": "单独设了名单的文件夹只有名单里的人进得去，其他人连看都看不到它。里面的东西跟着文件夹走。这就是文件夹真正的权限：Windows 的“属性 → 安全”里看到的是同一份，在那边改了这里也看得到。",
  "nas.fd.othernote": "这个文件夹有在 Windows 里设的、既不是“可读写”也不是“只读”的权限。在这里保存会把它们换掉。",
  "nas.fd.again": "重新套用",
  "nas.fd.againnote": "从别的文件夹移过来的文件带着原来的权限。“重新套用”让每个文件重新得到它所在文件夹的权限。",
  "nas.fd.delq": "删除文件夹 {0}？只删空的文件夹。",
  "nas.fd.none": "这个共享里还没有文件夹。",
  "nas.fd.oldkeel": "文件夹功能需要这台主机上更新的 keelOS。",
  "nas.acl.jobcount": "正在设权限：在数文件…",
  "nas.acl.jobrun": "正在设权限：{0} / {1}",
  "nas.acl.jobfailed": "设权限失败：{0}",
  "nas.used": "已用",
  "nas.newshare": "新建共享",
  "nas.sharename": "名字",
  "nas.addshare": "建立共享",
  "nas.audit": "访问记录",
  "nas.auditof": "{0} 的访问记录",
  "nas.audit.on": "记录谁打开、修改、改名、删除了哪些文件（访问记录）",
  "nas.audit.note": "记录保存在这个共享所在的存储上（保留多久在访问记录的窗口里设）。只是浏览文件夹不记录；一分钟内重复打开同一个文件只记一次。",
  "nas.audit.badge": "记录中",
  "nas.audit.off": "这个共享没有开访问记录：在「编辑」里打开。以前的记录仍然显示。",
  "nas.audit.from": "从",
  "nas.audit.to": "到",
  "nas.audit.user": "用户",
  "nas.audit.act": "操作",
  "nas.audit.q": "路径包含",
  "nas.audit.all": "全部",
  "nas.audit.search": "查询",
  "nas.audit.none": "没有记录。",
  "nas.audit.more": "只显示最新的 {0} 条：请缩小查询范围。",
  "nas.audit.time": "时间",
  "nas.audit.ip": "电脑",
  "nas.audit.path": "文件",
  "nas.audit.a.connect": "连接",
  "nas.audit.a.read": "打开",
  "nas.audit.a.write": "修改",
  "nas.audit.a.create": "新建",
  "nas.audit.a.rename": "改名",
  "nas.audit.a.delete": "删除",
  "nas.audit.a.mkdir": "新建文件夹",
  "nas.audit.a.denied": "被拒绝",
  "nas.audit.a.acl": "改权限",
  "nas.audit.a.access": "查看了某人的权限",
  "nas.ea": "实际权限",
  "nas.ea.title": "看某个人实际能进哪些文件夹",
  "nas.ea.who": "用户或组",
  "nas.ea.pick": "选一个用户或组",
  "nas.ea.filter": "筛选：账号或姓名的一部分",
  "nas.ea.all": "也列出哪个共享都进不去的",
  "nas.ea.count": "{0} / 共 {1}",
  "nas.ea.via": "通过的组：{0}",
  "nas.ea.groupnote": "选的是组：显示组里的人至少能做什么（个人还可能通过别的组或自己的名字得到更多）。",
  "nas.ea.disabled": "这个账号已停用：哪里都进不去。",
  "nas.ea.note": "按磁盘上的真实权限算，和这个人从 Windows 连上来时系统的判断一样。只列文件夹，不列文件。「以前的版本」（快照）里的旧权限不算在内。点文件夹展开下一层。",
  "nas.ea.mixed": "下面有不同",
  "nas.ea.mixedhint": "更下面有单独设的权限，点开看",
  "nas.ea.none0": "里面没有文件夹。",
  "nas.ea.loading": "读取中…",
  "nas.ea.a.rw": "读写",
  "nas.ea.a.ro": "只读",
  "nas.ea.a.pass": "只能路过",
  "nas.ea.a.none": "进不去",
  "nas.ea.a.deny": "被拒绝",
  "nas.ea.w.everyone": "所有人",
  "nas.ea.w.owner": "属主",
  "nas.ea.w.group": "属组",
  "nas.ea.y.deny": "拒绝 {0}",
  "nas.ea.y.pass": "个别设定",
  "nas.ea.y.here": "（直接写在这个文件夹上）",
  "nas.ea.y.from": "（继承自 {0}）",
  "nas.ea.y.fromroot": "（继承自共享的根）",
  "nas.ea.y.inh": "（继承来的）",
  "nas.ea.y.no_entry": "没有给他的条目",
  "nas.ea.y.not_in_share": "不在这个共享的名单里",
  "nas.ea.y.disabled": "账号已停用",
  "nas.ea.y.blocked": "过不去上面的 {0}",
  "nas.ea.y.blockedroot": "过不去共享的根",
  "nas.ea.y.unknown": "系统不让进，权限里看不出原因",
  "nas.audit.keep": "所有共享的记录保留",
  "nas.audit.keep.y": "{0} 年",
  "nas.audit.keep.d": "{0} 天",
  "nas.audit.keep.never": "永久（不删）",
  "nas.audit.keep.save": "保存",
  "nas.audit.keep.shorterq": "只保留 {0}？{1} 以前的记录会在下一个 04:10（UTC）被永久删除。对所有共享生效。",
  "nas.audit.keep.use": "所有共享的记录共占 {0}（{1} 个日文件，最早 {2}）。",
  "nas.audit.keep.none": "还没有记录。",
  "nas.audit.utc": "日期按 UTC 计；时间按这个浏览器的时区显示。",
  "nas.sharenote": "每个共享都要用户名和密码：Windows 不接受对所有人开放的共享。",
  "nas.sharesneed": "建共享之前先要有一个存储和一个用户。",
  "nas.delshareq": "去掉共享 {0}？里面的文件留在存储上。",
  "nas.size": "大小",
  "nas.lunname": "名字",
  "nas.namehint": "小写字母、数字、- 和 _，以字母开头，最多 32 个字符（例如 lun0、backup-1）",
  "nas.sharenamehint": "字母、数字、- 和 _，以字母开头，最多 32 个字符。大小写照输入的显示（Scan 和 scan 是同一个共享）。末尾加 $ 的共享不出现在 Windows 的共享列表里（例如 Private$）。",
  "nas.sharerename": "按旧名字使用这个共享的电脑要用新名字重新连接（只改大小写不用）。文件和访问记录都保留。",
  "nas.addlun": "建立 LUN",
  "nas.dellunq": "去掉 LUN {0}？数据留在存储上。",
  "nas.mem": "内存空闲 {0} / {1}，缓存 {2}",
  "nas.dir.title": "来自 keelAuth 的账号",
  "nas.dir.what": "把这台 keelNAS 接到一台 keelAuth：它的用户和组就能用 keelAuth 的密码打开共享。改密码、停用、删除几秒内跟上。本地用户照旧。",
  "nas.dir.none": "这台主机上还没有 keelAuth。",
  "nas.dir.toaccounts": "账号",
  "nas.dir.connect": "接到 keelAuth",
  "nas.dir.connectgo": "接上",
  "nas.dir.from": "用户和组来自 {0}",
  "nas.dir.synced": "上次检查 {0}",
  "nas.dir.syncnow": "现在同步",
  "nas.dir.disconnect": "断开",
  "nas.dir.disconnectq": "和 {0} 断开",
  "nas.dir.whatbecomes": "这台 keelNAS 上来自 keelAuth 的用户怎么办？",
  "nas.dir.keep": "转成本地用户（能登录的保留密码；共享里的组换成它的成员）",
  "nas.dir.delete": "删掉（所有共享都不能再用）",
  "nas.dir.nousers": "keelAuth 里还没有用户。",
  "nas.dir.display": "姓名",
  "nas.dir.groups": "组",
  "nas.dir.state": "SMB",
  "nas.dir.ok": "能登录",
  "nas.dir.disabled": "在 keelAuth 里停用了",
  "nas.dir.nopw": "还没有 SMB 密码：在 keelAuth 里再设一次密码",
  "nas.dir.p.local_user": "没有建：有同名的本地用户",
  "nas.dir.p.system_account": "没有建：有同名的系统账号",
  "nas.dir.p.bad_uid": "没有建：用户号不能用",
  "nas.dir.p.bad_name": "没有建：名字不能用",
  "nas.dir.p.bad_gid": "没有建：组号不能用",
  "nas.dir.p.system_group": "没有建：有同名的系统组",
  "nas.dir.note": "用户和组在 keelAuth（账号标签）里改，不在这里。共享可以选它们；组写成 @名字。",
  "nas.dir.userlabel": "{0}（keelAuth）",
  "nas.dir.grouplabel": "组 {0}（keelAuth）",
  "nas.ds.dataset": "数据集",
  "nas.ds.auto": "自动快照",
  "nas.ds.autohint": "这个数据集每小时、每天、每周自动打快照（保留几个：列表下面的按钮）。共享的数据集默认开，别的打勾才开。",
  "nas.ds.autoon": "{0} 的自动快照已打开",
  "nas.ds.autooff": "{0} 的自动快照已关闭",
  "nas.ds.notmounted": "（没挂载）",
  "nas.ds.sharedas": "共享为 {0}",
  "nas.ds.share": "共享",
  "nas.ds.props": "共享属性",
  "nas.ds.browse": "浏览",
  "nas.ds.new": "新建数据集",
  "nas.ds.newin": "在 {0} 里新建数据集",
  "nas.ds.make": "建数据集",
  "nas.ds.delq": "删除数据集 {0}，连同里面所有的文件和快照？删了不能恢复。",
  "nas.ds.sharetitle": "共享 {0}",
  "nas.ds.browsetitle": "{0} 里的文件",
  "nas.ds.empty": "空的。",
  "nas.ds.trunc": "只显示了前 {0} 项。",
  "nas.ds.name": "名字",
  "nas.ds.modified": "修改时间",
  "nas.ds.link": "（链接）",
  "nas.ds.readonly": "这里只能看：改文件请通过共享。",
  "nas.ds.ownercol": "属主",
  "nas.ds.chown": "改属主",
  "nas.ds.chowntitle": "改 {0} 的属主",
  "nas.ds.chownuser": "新的属主",
  "nas.ds.chowngo": "改属主",
  "nas.ds.ownernowis": "它的文件现在属于 {0}。",
  "nas.ds.chownnote": "这个数据集里的每个文件和目录都改成属于这个用户和 keelnas 组：目录 2770、文件 0660，和 keelNAS 建的数据集一样。原来的属主和权限不保留。下面的数据集不动。数据集大时要一些时间，进度显示在这里。",
  "nas.ds.needowner": "它的文件不属于 keelNAS 的用户：先改属主。",
  "nas.ds.jobcount": "正在改属主：在数文件…",
  "nas.ds.jobrun": "正在改属主：{0} / {1}",
  "nas.ds.jobfailed": "改属主失败：{0}",
  "nas.net.old": "这台 keelNAS 是旧版本，没有网络设置。从市场重新建一台就有了。",
  "nas.make.name": "名字",
  "nas.instances": "这台主机上的 keelNAS",
  "nas.ok": "运行中",
  "nas.alertsn": "{0} 项需要处理",
  "nas.all": "全部 keelNAS",
  "nas.renameq": "新名字：",
  "nas.rename": "改名",
  "nas.deleteq": "删除 {0}？它的虚拟机和所有磁盘都会删掉，共享里的文件也一起没了，不能恢复。",
  "nas.deleteinst": "删除",
  "nas.off": "keelNAS 已关机：它的虚拟机没有在运行。",
  "nas.start": "启动 keelNAS",
  "nas.suspended": "keelNAS 已挂起。",
  "nas.resume": "恢复 keelNAS",
  "nas.missing": "这台 keelNAS 的虚拟机已经不在了（被删除）。",
  "nas.tab.network": "网络",
  "nas.tab.backups": "备份取回",
  "nas.ar.open": "检索邮件",
  "nas.ar.title": "{0} 备份里的邮件留存",
  "nas.ar.what": "keelMail 的留存（每封邮件，各留 30 天）在这里保存的各份备份里：最多往前一年。检索、查看、下载都有记录。",
  "nas.ar.audit": "审计日志",
  "nas.ar.noaudit": "还没有。",
  "nas.ar.a.search": "检索",
  "nas.ar.a.view": "查看",
  "nas.ar.a.download": "下载",
  "nas.ar.from_d": "从",
  "nas.ar.to_d": "到",
  "nas.ar.dir": "方向",
  "nas.ar.dir.all": "全部",
  "nas.ar.dir.in": "收到",
  "nas.ar.dir.out": "发出",
  "nas.ar.dir.internal": "社内",
  "nas.ar.from": "发件人",
  "nas.ar.to": "收件人",
  "nas.ar.subject": "主题",
  "nas.ar.att": "附件",
  "nas.ar.body": "正文包含",
  "nas.ar.search": "检索",
  "nas.ar.searching": "正在检索各份备份…",
  "nas.ar.n": "{0} 封",
  "nas.ar.more": "只显示最新的 {0} 封：请缩小条件",
  "nas.ar.missing": "{0} … {1} 还不在备份里：请在 keelMail 上检索。",
  "nas.ar.time": "时间",
  "nas.ar.nosubject": "（无主题）",
  "nas.ar.copy": "来自备份",
  "nas.ar.eml": "下载（.eml）",
  "nas.bk.what": "keelNAS 每晚用其他系统（keelMail、keelAuth，以及别的提供取回令牌的系统）的只读取回令牌取它们每天的备份，加密存在这里，按自己的规则保留。有人攻进那些系统也删不掉这里的。",
  "nas.bk.add": "添加源",
  "nas.bk.addgo": "检查并添加",
  "nas.bk.added": "已添加 {0}：到点第一次取（或点“现在取”）",
  "nas.bk.token": "取回令牌",
  "nas.bk.tokenhint": "在源上做：keelMail → 备份 → 由备份机来取 → 做取回令牌。keelNAS 现在就连过去检查。",
  "nas.bk.pool": "存储",
  "nas.bk.hour": "取的时间",
  "nas.bk.hourhint": "每天这个钟点（UTC：keelNAS 没有自己的时区；17:00 UTC 是日本的 02:00）。失败后每小时再试。",
  "nas.bk.newtoken": "新的取回令牌（空：不变）",
  "nas.bk.newtokenhint": "源上重新做了令牌之后。",
  "nas.bk.keep": "保留多久",
  "nas.bk.keepd": "每天的留几份",
  "nas.bk.keepm": "每月的留几份（每月第一份）",
  "nas.bk.keepnow": "这里保留：最新 {0} 份每天的，和最近 {1} 个月每月的第一份。",
  "nas.bk.source": "源",
  "nas.bk.state": "状态",
  "nas.bk.last": "上次取到",
  "nas.bk.copies": "份数",
  "nas.bk.oldest": "最早 {0}",
  "nas.bk.size": "大小",
  "nas.bk.running": "正在取",
  "nas.bk.paused": "暂停",
  "nas.bk.failed": "失败",
  "nas.bk.ok": "正常",
  "nas.bk.never": "还没取",
  "nas.bk.now": "现在取",
  "nas.bk.fetching": "开始取：在后台进行",
  "nas.bk.pause": "暂停",
  "nas.bk.resume": "继续",
  "nas.bk.delete": "移除",
  "nas.bk.delq": "不再取 {0}？",
  "nas.bk.deldataq": "同时删除这里保存的备份（{0}）？取消就保留。",
  "nas.bk.none": "还没有源。",
  "nas.bk.nopool": "先建存储：备份放在上面。",
  "nas.bk.keyset": "备份用只在这台 keelNAS 系统盘上的钥匙加密。",
  "nas.bk.keynone": "加密钥匙在第一次取的时候生成。",
  "nas.bk.showkey": "显示钥匙",
  "nas.bk.lost": "这台 keelNAS 上没有备份的加密钥匙了（系统盘换过、钥匙没跟过来），%s 里的备份打不开。输入保存的钥匙，或者丢掉这些备份重新开始（下次取的时候生成新钥匙）。",
  "nas.bk.lostkey": "输入保存的钥匙",
  "nas.bk.lostreset": "丢掉备份、重新开始",
  "nas.bk.lostresetq": "丢掉 %s 里的全部备份？没有原来的钥匙打不开它们。下次取的时候生成新钥匙，从完整的一份重新开始。",
  "nas.bk.keyput": "保存的钥匙（64 个十六进制字符）",
  "nas.bk.keyok": "钥匙放回去了，备份又能打开了。",
  "nas.bk.key": "备份加密钥匙",
  "nas.bk.keynote": "存到安全的地方（密码管理器、纸上）。这台 keelNAS 的系统盘丢了，备份只能用它打开。",
  "nas.bk.old": "这台 keelNAS 太旧，不能取备份：请升级。",
  "nas.bk.max": "一份最大多少（GiB）",
  "nas.bk.maxhint": "这个源每次送来全部文件。一份超过这个大小就不留、这次取回算失败：源出了问题时不会把存储写满。",
  "nas.bk.download": "下载",
  "nas.bk.dltitle": "下载 {0} 的一份副本",
  "nas.bk.dlsnap": "哪一份",
  "nas.bk.dlnote": "一个 .tar 文件，里面是那一份里源的全部文件。它没有加密：请放在安全的地方。",
  "nas.bk.dlold": "这台 keelOS 还不能转发下载：请升级 keelOS。",
  "nas.tab.hardware": "硬件",
  "nas.hw.what": "这台 keelNAS 的每块盘和 SMART 现在的读数：健康、温度、通电时间、重映射和待映射扇区（NVMe 是寿命和介质错误）。点健康一格看这块盘报告的全部内容。打开页面时从盘上读，打开期间每分钟读一次；休眠的盘不唤醒，显示每日巡检时的值。",
  "nas.hw.old": "这台 keelNAS 太旧，没有硬件页：升级到 2026-10-14 以后的版本（概览里升级）。",
  "nas.hw.storage": "存储",
  "nas.hw.virtual": "虚拟盘",
  "nas.hw.ndisks": "{0} 块盘",
  "nas.hw.system": "系统",
  "nas.hw.standby": "待机",
  "nas.hw.standbytip": "盘在休眠，没有唤醒它；这是每日巡检时的值",
  "nas.hw.readat": "读于 {0}",
  "nas.net": "局域网",
  "nas.net.mode": "地址获取",
  "nas.net.dhcp": "DHCP（自动）",
  "nas.net.static": "固定地址",
  "nas.net.addr": "地址",
  "nas.net.gw": "网关",
  "nas.net.dns": "DNS 服务器",
  "nas.net.nic": "网卡",
  "nas.net.link": "已连接",
  "nas.net.nolink": "未连接",
  "nas.net.internal": "keelOS 通过自己的内部链路（{0}）管理 keelNAS，所以这里设错了也总能改回来。",
  "nas.net.nointernal": "这台 keelNAS 没有到 keelOS 的内部链路（是在有它之前建的）：keelOS 经局域网连它，地址设错就连不上了。从市场重新建一台就会有。",
  "nas.net.title": "keelNAS 的局域网设置",
  "nas.net.note": "保存几秒后生效。用旧地址访问共享的电脑需要改用新地址。",
  "nas.net.saved": "已保存，keelNAS 几秒后换成新地址。",
  "nas.names": "局域网上的名字",
  "nas.names.info": "局域网里的电脑不用 DNS 服务器，按这些名字就能找到 keelNAS（\\\\名字\\共享）。用 keelNAS 换掉老文件服务器时，让它应答老服务器的名字，写在复合机、快捷方式、脚本里的路径就都不用改。",
  "nas.names.none": "keelNAS 不应答任何名字：电脑按地址访问它。",
  "nas.names.ok": "应答中",
  "nas.names.checking": "检查中",
  "nas.names.taken": "{0} 占着这个名字；那台机器离开局域网后 keelNAS 自动接手",
  "nas.names.both": "{0} 也在应答这个名字",
  "nas.names.title": "局域网上的名字",
  "nas.names.label": "名字",
  "nas.names.hint": "用逗号隔开。每个最多 15 个字母、数字、连字符，不分大小写。留空：不应答名字。",
  "nas.names.saved": "已保存；keelNAS 先确认没有别的机器在用这些名字，然后开始应答。",
  "nas.hw.health": "健康",
  "nas.hw.h.tip": "点开看这块盘自己报告的全部信息（SMART、错误日志）",
  "nas.hw.realloc": "重映射/待映射",
  "nas.hw.mediaerr": "介质错误",
  "nas.hw.h.mediatip": "盘自己累计的“介质和数据完整性错误”次数（NVMe 健康日志）：读写时数据校验没通过的次数，出厂以来一直累加，不会清零",
  "nas.hw.disks": "磁盘",
  "nas.hw.name": "名称",
  "nas.hw.model": "型号",
  "nas.hw.serial": "序列号",
  "nas.hw.size": "容量",
  "nas.hw.temp": "温度",
  "nas.hw.hours": "通电",
  "nas.hw.wear": "寿命已用",
  "nas.hw.passed": "正常",
  "nas.hw.failed": "故障",
  "nas.hw.nosmart": "无 SMART",
  "nas.hw.h.nvmelog": "NVMe 健康日志（log page 2）",
  "nas.hw.h.title": "{0} 的健康详情",
  "nas.hw.burning": "清零并回读中 {0}%",
  "nas.hw.burnqueue": "清零并回读：排队中",
  "nas.hw.burnformat": "低级格式化中（FORMAT UNIT，之后清零并回读）{0}%",
  "nas.tab.move": "搬迁",
  "nas.tab.view": "keelView",
  "nas.kv.title": "给 keelView 的照片",
  "nas.kv.what": "keelView 是 iPad 上的相框 App。打开以后，keelNAS 在局域网上开一个只读的小端口（HTTPS，端口 {0}）：iPad 扫下面的码来申请配对，你在这里同意，并选它能看的目录。配对过的设备只能读那一个目录里的照片，别的都读不到，也永远改不了任何东西。",
  "nas.kv.old": "这台 keelNAS 太老，不支持 keelView：先升级。",
  "nas.kv.on": "打开",
  "nas.kv.off": "关闭",
  "nas.kv.offq": "关闭照片服务？端口会关上，所有设备都取不到照片；已配对的设备保留，再打开就能用。",
  "nas.kv.onb": "已打开",
  "nas.kv.offb": "已关闭",
  "nas.kv.listening": "在端口 {0} 上监听",
  "nas.kv.notlistening": "端口 {0} 打不开（见日志），每分钟重试",
  "nas.kv.isoff": "服务没有打开：端口是关着的。",
  "nas.kv.code": "二维码",
  "nas.kv.codewhat": "用 keelView 扫。码里只写这台 keelNAS 在哪、怎么认出它：没有秘密，也不会变，可以一直放在屏幕上或者打印出来。谁能进来在下面决定。",
  "nas.kv.nocode": "出不了码：{0}",
  "nas.kv.addrnote": "码里写的是这台 keelNAS 的地址（{0}）。地址变了，已配对的设备要重新扫码：请给 keelNAS 设固定地址（网络）。",
  "nas.kv.waiting": "等待同意的设备",
  "nas.kv.nowaiting": "没有。设备扫码以后片刻就出现在这里。",
  "nas.kv.name": "设备",
  "nas.kv.check": "数字",
  "nas.kv.from": "地址",
  "nas.kv.asked": "申请时间",
  "nas.kv.checkhint": "数字和 iPad 屏幕上的一致才同意。",
  "nas.kv.accept": "同意",
  "nas.kv.deny": "拒绝",
  "nas.kv.accepttitle": "同意 {0}",
  "nas.kv.acceptnum": "iPad 屏幕上的数字必须是",
  "nas.kv.share": "共享",
  "nas.kv.folder": "它能看的目录",
  "nas.kv.whole": "整个共享",
  "nas.kv.up": "上一级",
  "nas.kv.nosub": "下面没有目录了。",
  "nas.kv.nphotos": "这个目录里直接有 {0} 张照片",
  "nas.kv.noshares": "还没有共享：先建一个（共享）。",
  "nas.kv.devices": "已配对的设备",
  "nas.kv.nodevices": "还没有。",
  "nas.kv.paired": "配对时间",
  "nas.kv.seen": "最后一次来取",
  "nas.kv.notseen": "keelNAS 启动后还没来过",
  "nas.kv.remove": "移除",
  "nas.kv.removeq": "移除 {0}？它马上就取不到照片了；要再用得重新扫码、重新同意。",
  "nas.mv.old": "这台 keelNAS 太老，不能搬数据：先升级。",
  "nas.mv.src": "让另一台 keelNAS 来取",
  "nas.mv.srcwhat": "有了令牌，另一台 keelNAS 可以经局域网读这台的数据集，搬到它自己那里。它只能读；这里唯一会改的是它自己打的一个快照，搬完就删。搬完以后作废令牌。",
  "nas.mv.newtok": "新的令牌",
  "nas.mv.make": "生成",
  "nas.mv.tokid": "令牌",
  "nas.mv.host": "地址",
  "nas.mv.allow": "允许的来源 IP",
  "nas.mv.created": "建于",
  "nas.mv.any": "不限",
  "nas.mv.revoke": "作废",
  "nas.mv.revokeq": "作废令牌 {0}？马上失效，用它的搬迁会停下。最后一个令牌作废后端口关闭。",
  "nas.mv.notok": "没有令牌。",
  "nas.mv.openb": "开着",
  "nas.mv.closedb": "关着",
  "nas.mv.listening": "端口 {0} 在听，只认下面的令牌。",
  "nas.mv.closed": "端口 {0} 只在有令牌时才开。",
  "nas.mv.notlistening": "有令牌，但端口 {0} 没在听：keelNAS 每分钟再试一次。",
  "nas.mv.allowhint": "只放另一台 keelNAS 的这个地址进来。空着：不限。",
  "nas.mv.hosthint": "另一台 keelNAS 连过来用的地址。空着：这台 keelNAS 的局域网地址。",
  "nas.mv.line": "令牌",
  "nas.mv.lineonce": "这一行只显示这一次。关掉这个窗口以后就再也看不到；丢了就作废它，再建一个。",
  "nas.mv.linewhere": "贴到另一台 keelNAS 上：搬迁 → 从另一台 keelNAS 搬过来 → 开始搬迁。",
  "nas.mv.copy": "复制",
  "nas.mv.copied": "已复制。",
  "nas.mv.copyhand": "浏览器不让页面复制：选中这一行，手动复制。",
  "nas.mv.dst": "从另一台 keelNAS 搬过来",
  "nas.mv.dstwhat": "这台 keelNAS 用那边生成的令牌（搬迁 → 让另一台 keelNAS 来取）去取数据。那台只被读，数据照样在。",
  "nas.mv.new": "开始搬迁",
  "nas.mv.none": "没有搬迁任务。",
  "nas.mv.nopool": "先建存储：搬来的数据要放在上面。",
  "nas.mv.source": "源",
  "nas.mv.ds": "数据集",
  "nas.mv.state": "状态",
  "nas.mv.progress": "已收到",
  "nas.mv.started": "开始于",
  "nas.mv.ended": "结束于",
  "nas.mv.details": "详情",
  "nas.mv.s.running": "进行中",
  "nas.mv.s.failed": "失败",
  "nas.mv.s.received": "收完了，等“结束”",
  "nas.mv.s.done": "已结束",
  "nas.mv.s.cancelled": "已取消",
  "nas.mv.p.snapshot": "在源上打快照",
  "nas.mv.p.estimate": "试算",
  "nas.mv.p.transfer": "接收中",
  "nas.mv.p.settings": "用户和设置",
  "nas.mv.continue": "接着来",
  "nas.mv.cancel": "取消搬迁…",
  "nas.mv.finish": "结束…",
  "nas.mv.forget": "忘掉",
  "nas.mv.cancelq": "取消从 {0} 的搬迁？\n\n这里已经收到的（{1}）会被删掉，源上这次搬迁的快照也删掉。已经建好的用户留着。",
  "nas.mv.finishq": "结束从 {0} 的搬迁？\n\n· 收到的数据集在这里变成普通的（可读写）。\n· 这里开始提供共享：{1}\n· 开始提供 iSCSI 目标：{2}\n· 源上这次搬迁的快照删掉；源上的数据还在。\n\n先在源上停用这些共享和 iSCSI 目标。",
  "nas.mv.finishpw": "之后这些人要在这里重新设密码：{0}",
  "nas.mv.finished": "搬迁结束了。",
  "nas.mv.viewtitle": "从 {0} 搬过来",
  "nas.mv.from": "源上",
  "nas.mv.to": "这里",
  "nas.mv.what": "类型",
  "nas.mv.size": "要发的量",
  "nas.mv.bytes": "已收到",
  "nas.mv.of": "{0} / {1}",
  "nas.mv.snapsnote": "快照：挑的那些，加上现在的内容（开始时在源上打的那个快照）。",
  "nas.mv.receivednote": "都收到了，现在只读、还没有共享出去。点“结束”才开始用。",
  "nas.mv.notes": "备注",
  "nas.mv.pwlist": "搬完以后这些人要重新设密码（密码带不过来）：{0}",
  "nas.mv.token": "另一台 keelNAS 的令牌",
  "nas.mv.tokhint": "在另一台 keelNAS 上生成：搬迁 → 让另一台 keelNAS 来取 → 新的令牌。一行，以 kbk1. 开头。",
  "nas.mv.pair": "连接",
  "nas.mv.other": "换一个令牌",
  "nas.mv.pools": "那边的存储",
  "nas.mv.poolfree": "空闲 {0} / {1}",
  "nas.mv.shares": "那边的共享",
  "nas.mv.mode": "方式",
  "nas.mv.m.all": "全部搬过去",
  "nas.mv.m.all.note": "数据集连同历史、共享、iSCSI 卷和用户，原样搬过来。这里的空闲要比发的量大。",
  "nas.mv.m.files": "挑选文件",
  "nas.mv.m.files.note": "在目录树上勾选，只拷现在的内容。",
  "nas.mv.soon": "即将推出",
  "nas.mv.kind.share": "共享 {0}",
  "nas.mv.kind.lun": "iSCSI {0}",
  "nas.mv.kind.none": "没有共享",
  "nas.mv.unshared": "那边没有共享的（比如别的系统留下的）：勾上才搬。",
  "nas.mv.rename": "改名",
  "nas.mv.renamehint": "改名：空着就用原来的名字。共享或 iSCSI 目标的名字跟着改。",
  "nas.mv.snaps": "快照",
  "nas.mv.sall": "全部历史",
  "nas.mv.snone": "只要现在的内容",
  "nas.mv.spick": "自己挑",
  "nas.mv.snote": "现在的内容一定带：开始时在源上打一个快照。没勾的快照不发，只在它们里面的旧数据也不发。",
  "nas.mv.npicked": "{0} / {1} 个快照",
  "nas.mv.nsnaps": "{0} 个 + 现在的内容",
  "nas.mv.pool": "放到",
  "nas.mv.check": "检查",
  "nas.mv.start": "开始",
  "nas.mv.stale": "检查以后选的又变了：再检查一次。",
  "nas.mv.est": "要发 {0} · 加上留出的一成要 {1} · 这里空闲 {2}",
  "nas.mv.missing": "差 {0}",
  "nas.mv.prob.clash": "这里已经有了（给这一项改名或不带它）",
  "nas.mv.prob.uid": "用户 id 在这里是别人",
  "nas.mv.prob.gid": "组 id 在这里是别的组",
  "nas.mv.prob.space": "空间不够",
  "nas.mv.prob.other": "其他问题",
  "nas.mv.okb": "可以",
  "nas.mv.ok": "没有问题，可以开始。",
  "nas.mv.nottaken": "不带的：{0}",
  "nas.mv.items": "项",
  "nas.mv.s.selecting": "挑选中",
  "nas.mv.p.changes": "和源比较",
  "nas.mv.p.target snapshot": "在这里打快照",
  "nas.mv.p.delete": "在这里删除",
  "nas.mv.p.share": "建共享",
  "nas.mv.p.check": "检查",
  "nas.mv.f.sharethere": "那边的共享",
  "nas.mv.f.noshare": "那台 keelNAS 上没有可以挑文件的共享。",
  "nas.mv.f.pickhint": "选一个共享。马上在那边给它打一个快照：目录树、大小和文件都从这个快照读，搬过来的是这一刻的内容；那边的共享照常用。",
  "nas.mv.f.open": "读取目录",
  "nas.mv.f.from": "从 {1} 的共享 {0}",
  "nas.mv.f.tickhint": "勾选文件夹和文件；勾了文件夹就是它下面的全部。文件夹的大小由那台 keelNAS 统计，统计完之前不能开始。",
  "nas.mv.f.name": "名称",
  "nas.mv.f.size": "大小",
  "nas.mv.f.files": "文件数",
  "nas.mv.f.modified": "修改时间",
  "nas.mv.f.counting": "正在统计…",
  "nas.mv.f.included": "已包含：上层文件夹勾了",
  "nas.mv.f.link": "（链接）",
  "nas.mv.f.empty": "空文件夹。",
  "nas.mv.f.more": "再显示 {0} 项（还有 {1} 项没显示）",
  "nas.mv.f.trunc": "这个文件夹只列出了前 {0} 项：要全部就勾这个文件夹。",
  "nas.mv.f.line": "已选 {0} · 这里空闲 {1} · 需要 {2}（已选 × 1.05）",
  "nas.mv.f.into": "放到共享",
  "nas.mv.f.newshare": "新建共享",
  "nas.mv.f.newname": "新共享的名字",
  "nas.mv.f.owner": "属主在这里没有的文件归",
  "nas.mv.f.ownerhint": "文件的属主在这里有同名的用户就还是他的，没有的归这个用户。",
  "nas.mv.f.choose": "– 请选择 –",
  "nas.mv.f.keepopen": "挑选的时候任务在列表里等着（点“详情”回到这里）。取消后那台 keelNAS 删掉它的快照。",
  "nas.mv.f.est": "已选 {0} · 加上留出的 5 % 要 {1} · 这里空闲 {2}",
  "nas.mv.f.tonew": "放到新建的共享 {0}",
  "nas.mv.f.toold": "放到这里已有的共享 {0}",
  "nas.mv.f.tohere": "这里的共享 {0}",
  "nas.mv.f.tonewhere": "这里的共享 {0}（新建）",
  "nas.mv.f.ownerline": "属主在这里没有的归 {0}",
  "nas.mv.f.item": "勾选的",
  "nas.mv.f.dir": "文件夹",
  "nas.mv.f.file": "文件",
  "nas.mv.f.prob.counting": "还在统计",
  "nas.mv.f.prob.space": "空间不够",
  "nas.mv.f.prob.share": "这里的共享",
  "nas.mv.f.prob.owner": "属主",
  "nas.mv.f.prob.item": "勾选的项",
  "nas.mv.f.ok": "没有问题，可以开始拷贝。",
  "nas.mv.f.over": "这些在这里的共享 {0} 里已经有了：同名的会被覆盖。",
  "nas.mv.f.oversure": "覆盖同名的",
  "nas.mv.f.overdone": "搬之前共享 {0} 里就有的（同名的被覆盖）：{1}",
  "nas.mv.f.st.done": "已到",
  "nas.mv.f.st.now": "正在拷贝",
  "nas.mv.f.st.broken": "断了：从断的地方接着来",
  "nas.mv.f.st.wait": "等待",
  "nas.mv.f.resumed": "接着传了 {0} 次",
  "nas.mv.f.rerunning": "再跑一趟：{0}",
  "nas.mv.f.keepnote": "结束之前不要改这里这些文件夹里的文件：再跑一趟会把它们盖掉或删掉（它先在这里打的快照里还找得回来）。",
  "nas.mv.f.check": "检查",
  "nas.mv.f.checked": "{0} 检查过：勾选的每一项都和源上的快照一样。",
  "nas.mv.f.checkbad": "{0} 检查过：有的项和源上的快照不一样。",
  "nas.mv.f.nf": "{0} 个文件 · {1}",
  "nas.mv.f.diff": "{0} 处不一致",
  "nas.mv.f.andmore": "……还有 {0} 个",
  "nas.mv.f.resend": "重传这一项",
  "nas.mv.f.changes": "源上在快照之后变了的",
  "nas.mv.f.same": "源和目标一致。",
  "nas.mv.f.c.added": "新增的",
  "nas.mv.f.c.modified": "改过的",
  "nas.mv.f.c.deleted": "删掉的",
  "nas.mv.f.c.moved_out": "移出了勾选范围的",
  "nas.mv.f.c.count": "{0} 个 · {1}",
  "nas.mv.f.deletednote": "再跑一趟会从这里删除这些",
  "nas.mv.f.movednote": "这些在源上还在（后面写着现在的位置），只是不在勾选的范围里了。再跑一趟会从这里删除它们；要留着，就把它们现在所在的文件夹也勾上再搬一次，或者点“就这样，结束”。",
  "nas.mv.f.now": "现在在 {0}",
  "nas.mv.f.tree": "连同下面的全部",
  "nas.mv.f.dropped": "{0} 个报成改过的文件只是被读过（状态变更时间没变）：已去掉。",
  "nas.mv.f.rerun": "再跑一趟…",
  "nas.mv.f.recheck": "重新检查",
  "nas.mv.f.finish": "就这样，结束…",
  "nas.mv.f.rerunq": "从 {0} 再跑一趟？\n\n· 先在这里给共享 {1} 打一个快照：被盖掉、删掉的还能从里面找回来。\n· 从源上取 {2} 个文件和文件夹（{3}）。\n· 在这里删掉 {4} 个。\n\n然后再检查一遍。",
  "nas.mv.f.finishq": "结束从 {0} 的搬迁？\n\n那台 keelNAS 删掉这次搬迁的快照。这里的文件保持现状，在共享 {1} 里；不再取任何东西。",
  "nas.mv.f.cancelq": "取消从 {0} 的搬迁？\n\n不再取任何东西，那台 keelNAS 删掉这次搬迁的快照。已经拷到这里的文件（{1}）留在共享 {2} 里。",
  "nas.mv.f.dropq": "不从 {0} 挑文件了？\n\n那台 keelNAS 删掉为它打的快照。什么都还没拷。",
  "nas.mv.f.runs": "已经再跑了 {0} 趟",
  "nas.mv.f.heresnaps": "再跑之前在这里打的快照（在共享的快照里）：{0}",
  "nas.mv.f.ckok": "一致",
  "nas.mv.f.hereonly": "只在这里、源的快照里没有的：{0} 个文件 · {1}。这些是这里原来就有的（或者是在这里加的），不算不一致，再跑一趟也不会删它们。",
  "nas.mv.f.hereonlyn": "只在这里 {0} 个",
  "nas.mv.f.srcsnap": "这次搬迁在源上的快照占了 {0}，点“结束”之前一直留着。",
  "nas.mv.f.srcsnapold": "这次搬迁在源上的快照占了 {0}（{1} 时）；另一台 keelNAS 现在没有回应。",
  "nas.mv.f.srcsnapunk": "不知道源上的快照占了多少：另一台 keelNAS 没有回应。",
  "nas.mv.f.rerunbytes": "再跑一趟取过来的：{0}",
  "nas.mv.msg.item.unknown": "源上没有数据集 {0}。",
  "nas.mv.msg.item.twice": "{0} 在列表里出现了两次。",
  "nas.mv.msg.item.rename": "新名字 {0}：小写字母、数字、- 和 _，字母开头，最多 32 个。",
  "nas.mv.msg.item.snapshots": "快照：全部、不要或者自己挑。",
  "nas.mv.msg.item.nothing": "没有要搬的。",
  "nas.mv.msg.snapshot.unknown": "{0} 没有快照 {1}。",
  "nas.mv.msg.dataset.exists": "这里已经有数据集 {0}：给这一项改个名，或者不带它。",
  "nas.mv.msg.share.exists": "这里已经有共享 {0}：给这一项改个名，或者不带它。",
  "nas.mv.msg.iscsi.exists": "这里已经有 iSCSI 目标 {0}（{1}）：给这一项改个名，或者不带它。",
  "nas.mv.msg.iscsi.volume": "这个 iSCSI 目标的卷会是 {0}，不是 {1}。",
  "nas.mv.msg.uid.name": "用户 {0} 在源上是 uid {1}，在这里是 uid {2}。勾上“搬完后把属主对到这里的用户”就能搬。",
  "nas.mv.msg.uid.id": "uid {0} 在源上是 {1}，在这里是 {2}。勾上“搬完后把属主对到这里的用户”就能搬。",
  "nas.mv.msg.gid.name": "组 {0} 在源上是 gid {1}，在这里是 gid {2}。勾上“搬完后把属主对到这里的用户”就能搬。",
  "nas.mv.msg.gid.id": "gid {0} 在源上是组 {1}，在这里是 {2}。勾上“搬完后把属主对到这里的用户”就能搬。",
  "nas.mv.msg.space.all": "{0} 上空间不够：要发 {1}，留出一成要 {2}，空闲 {3}，差 {4}。",
  "nas.mv.msg.note.keelauthuser": "keelAuth 用户 {0}（uid {1}）不在这台 keelNAS 上：把它接到同一个 keelAuth。",
  "nas.mv.msg.note.keelauthgrp": "keelAuth 组 {0}（gid {1}）不在这台 keelNAS 上：把它接到同一个 keelAuth。",
  "nas.mv.msg.note.unknownnames": "共享 {0} 的名单里有 {1}，这里没有：等这里有了他们才能进。",
  "nas.mv.msg.task.exists": "这里已经有 {0}：没有动它。",
  "nas.mv.msg.note.srckept": "源上留下了 {0}@{1}：{2}",
  "nas.mv.msg.note.snapstays": "{0}@{1} 留在这里：{2}",
  "nas.mv.msg.note.dsstays": "{0} 留着：{1}",
  "nas.mv.msg.note.apply": "应用设置时：{0}",
  "nas.mv.msg.sync.twice": "这台 keelNAS 已经在把那一台同步到这个存储里了（同步 {0}）。",
  "nas.mv.msg.sync.taken": "{0} 已经在同步 {1} 里。",
  "nas.mv.msg.sync.nocommon": "这里已经有 {0}，和源没有共同的快照：不带它，或者先把这里的删掉。",
  "nas.mv.msg.sync.lun": "{0} 在这里是 iSCSI 目标：先把这里的目标删掉。",
  "nas.mv.msg.sync.adopt": "这里已经有 {0}。可以从 {1} 接着同步：这里在那以后改的内容回退，这里更新的 {2} 个快照删掉。勾上下面的框才做。",
  "nas.mv.msg.note.kept": "从这里起保持同步（同步 {0}）。",
  "nas.sy.title": "保持同步：这台 keelNAS 当另一台的备份",
  "nas.sy.what": "这台 keelNAS 按时间表把另一台的共享和快照取过来，只读保存。这里不把它们共享出去。那一台没了的时候，“转为主”把这些副本变成同名、同名单的共享。",
  "nas.sy.new": "新的同步…",
  "nas.sy.none": "没有在同步任何 keelNAS。",
  "nas.sy.source": "从",
  "nas.sy.schedule": "时间",
  "nas.sy.daily": "每天 {0}",
  "nas.sy.every": "每 {0} 小时",
  "nas.sy.hourly": "每小时",
  "nas.sy.state": "状态",
  "nas.sy.last": "上次完整同步",
  "nas.sy.never": "还没有",
  "nas.sy.running": "正在同步，{0}",
  "nas.sy.ok": "正常",
  "nas.sy.failed": "失败",
  "nas.sy.paused": "已暂停",
  "nas.sy.run": "立即同步",
  "nas.sy.settings": "设置",
  "nas.sy.details": "数据集",
  "nas.sy.promote": "转为主…",
  "nas.sy.stop": "停止同步…",
  "nas.sy.token": "另一台 keelNAS 的令牌",
  "nas.sy.tokhint": "在另一台 keelNAS 上生成：搬迁 → 让另一台 keelNAS 来取 → 新的令牌。同步期间那边的令牌要一直留着。",
  "nas.sy.check": "检查",
  "nas.sy.start": "开始同步",
  "nas.sy.mode.new": "新的：要取 {0}",
  "nas.sy.mode.adopt": "这里已有：从 {0} 接着来",
  "nas.sy.adoptbox": "把这里已有的数据集回退到共同的快照（这里以后改的内容和更新的快照丢掉；这里对应的共享删掉）",
  "nas.sy.follow": "那边以后新建的共享自动加入",
  "nas.sy.sched.day": "每天一次",
  "nas.sy.sched.n": "每 N 小时",
  "nas.sy.schedhint": "整点过 5 分开始（UTC：17:00 UTC 是日本的 02:00）；失败后每小时再试。和巡检同时跑只会慢一些，不会失败。",
  "nas.sy.keep": "这里保留",
  "nas.sy.keep.hourly": "每小时的快照（最新的几个）",
  "nas.sy.keep.days": "每天、每周的快照（天）",
  "nas.sy.keep.months": "每月第一个快照（月）",
  "nas.sy.keephint": "这是这台 keelNAS 自己的规则：可以比那一台留得久，同步不会改它。那边手动打的快照一直留着。",
  "nas.sy.pausedbox": "暂停（不同步，也不告警）",
  "nas.sy.ds": "这里的数据集",
  "nas.sy.point": "同步到",
  "nas.sy.behind": "落后",
  "nas.sy.behindv": "{0} 个快照，{1}",
  "nas.sy.behind0": "没有",
  "nas.sy.gone": "源上已经没有",
  "nas.sy.drop": "不再同步",
  "nas.sy.dropq": "不再同步 {0}？这里的副本原样留着（只读），以后不会自己再加进来。",
  "nas.sy.untracked": "那边有、这里没在同步的共享：",
  "nas.sy.add": "加入",
  "nas.sy.nosrc": "另一台 keelNAS 没有回答：{0}",
  "nas.sy.promotetitle": "把这台 keelNAS 转为 {0} 的数据的主",
  "nas.sy.promotewhat": "这些副本变成这台 keelNAS 上可读写的共享，名字和名单是上次同步时那边的；同步停止。只在那一台不再提供这些共享时做：先在那边断开用户，再“立即同步”，然后转。iSCSI 目标要先在那边停掉。",
  "nas.sy.force": "那一台已经没了、或者追不平了：就按现在这份转",
  "nas.sy.names": "同时接管那一台在局域网上的名字（{0}）",
  "nas.sy.promotego": "转为主",
  "nas.sy.promoted": "已转为主：{0} 个数据集。",
  "nas.sy.stoptitle": "停止从 {0} 同步",
  "nas.sy.stopwhat": "副本和快照留在这里（只读），除非勾上下面的框。",
  "nas.sy.destroy": "把这个同步在这里建的副本删掉",
  "nas.sy.stopgo": "停止同步",
  "nas.sy.keepmove": "保持同步…",
  "nas.sy.keepmoveq": "不结束搬迁，改为从 {0} 保持同步？数据集留在只读、这里不共享；这台 keelNAS 每天去取变化（时间表以后可以改）。",
  "nas.sy.served": "备份到",
  "nas.sy.servedrow": "{0}：上次来取 {1}，{2} 个数据集",
  "nas.sy.old": "这台 keelNAS 太老，不能保持同步：先升级。",
  "nas.mv.p.remapping": "改属主中",
  "nas.mv.remap": "搬完后把属主对到这里的用户",
  "nas.mv.remaphint": "两台 keelNAS 各自给用户编号，同一个人在这里的号不一样。勾上以后，“结束”时先把每个文件的属主和权限条目改成这里的号，改完才开始提供共享。",
  "nas.mv.remapmap": "搬完后的属主（“结束”时要走一遍 {0} 个文件系统）",
  "nas.mv.remapname": "名字",
  "nas.mv.remapthere": "那边的号",
  "nas.mv.remaphere": "这里的号",
  "nas.mv.remapuser": "用户",
  "nas.mv.remapgroup": "组",
  "nas.mv.remapnew": "搬的时候新建",
  "nas.mv.remapold": "这里已有",
  "nas.mv.remapnone": "没有要改的：每个号在这里都一样。",
  "nas.mv.finishremap": "\n\n先把属主改成这里的号（{0} 个文件系统）：文件多的时候要很久。改完才开始提供共享。",
  "nas.mv.remapcol": "属主",
  "nas.mv.remapprog": "改属主：{0} / 约 {1} 个条目",
  "nas.mv.rs.wait": "等着",
  "nas.mv.rs.walking": "{0} / 约 {1}",
  "nas.mv.rs.done": "完成：{0} 个条目，改了 {1} 个属主、{2} 份权限",
  "nas.mv.rs.redone": "中断后回滚重走：{0} 次",
  "nas.mv.msg.uid.kaname": "keelAuth 用户 {0} 在源上是 uid {1}，在这里是 uid {2}：keelAuth 的用户不改号；把两台 keelNAS 接到同一个 keelAuth。",
  "nas.mv.msg.uid.kaid": "uid {0} 在源上是 keelAuth 用户 {1}，在这里是 {2}：keelAuth 的用户不改号。",
  "nas.mv.msg.gid.kaname": "keelAuth 组 {0} 在源上是 gid {1}，在这里是 gid {2}：keelAuth 的组不改号；把两台 keelNAS 接到同一个 keelAuth。",
  "nas.mv.msg.gid.kaid": "gid {0} 在源上是 keelAuth 组 {1}，在这里是 {2}：keelAuth 的组不改号。",
  "nas.mv.msg.note.remap": "“结束”时先把 {0} 个文件系统里的属主和权限条目改成这里的号（在提供共享之前；文件多时要很久）。带过来的快照还是源上的号：“以前的版本”里看到的是原来的属主号。",
  "nas.mv.msg.remap.entries": "改 {0} 的属主：{1} 个条目改不了：{2}",
  "nas.mv.msg.remap.nosnap": "改 {0} 的属主中断了，而它的快照 {1} 没了：没法安全地重走。",
  "nas.mv.msg.pick.badpath": "路径 {0} 不对：勾共享顶层下面的文件夹或文件。",
  "nas.mv.msg.pick.nothing": "什么都没勾。",
  "nas.mv.msg.pick.tree": "{0}：{1}",
  "nas.mv.msg.pick.unknown": "源的快照里没有 {0}。",
  "nas.mv.msg.pick.counting": "另一台 keelNAS 还在统计大小：勾的文件夹都有了大小才能开始。",
  "nas.mv.msg.pick.sharebad": "共享 {0}：{1}",
  "nas.mv.msg.pick.sharename": "共享名 {0} 不对：字母、数字、- 和 _，字母开头，最多 32 个，末尾可以有一个 $。",
  "nas.mv.msg.pick.nopool": "这里没有给新共享用的存储 {0}。",
  "nas.mv.msg.pick.dsexists": "这里已经有数据集 {0}：给共享换个名字。",
  "nas.mv.msg.pick.noowner": "选一个这里的用户：属主在这里没有的文件归他。",
  "nas.mv.msg.pick.ownerbad": "这里没有用户 {0}。",
  "nas.mv.msg.pick.space": "空间不够：勾了 {0}，留出 5 % 要 {1}，空闲 {2}，差 {3}。",
  "nas.mv.msg.pick.over": "{0} 在共享 {1} 里已经有了：同名的会被覆盖。",
  "nas.mv.msg.pick.keep": "结束之前不要改这里这些文件夹里的文件：再跑一趟会覆盖或删除它们（它先在这里打的快照里留着）。",
  "nas.mv.msg.pick.acl": "权限名单里有 {0} 条是这台 keelNAS 上没有的人，没有带过来：{1}",
  "nas.mv.msg.pick.notdeleted": "没有删掉 {0}：{1}",
  "nas.mv.msg.check.missing": "这里没有：{0}",
  "nas.mv.msg.check.type": "{0} 在这里是 {1}，在源上是 {2}",
  "nas.mv.msg.check.size": "{0} 在这里 {1} 字节，在源上 {2} 字节"
 },
 "ja": {
  "nas.make.market": "マーケットで keelNAS を入手",
  "nas.what": "keelNAS は、このホストの仮想マシンで動く小さな NAS です。共有フォルダー（SMB）と iSCSI、スナップショット、保護されたストレージ。ここで管理します。",
  "nas.make.title": "keelNAS をデプロイ",
  "nas.make.go": "デプロイして起動",
  "nas.make.image": "keelNAS のバージョン",
  "nas.make.net": "ネットワーク",
  "nas.make.ram": "メモリ（GiB）",
  "nas.make.data": "データディスク（ホストのプール上、GiB、0 = なし）",
  "nas.make.note": "システムディスクは 20 GiB で、パッケージから作成します。ホストのディスクやコントローラーは、あとで仮想マシンのページから渡せます。",
  "nas.waiting": "keelNAS を起動しています。準備ができると自動で表示されます（通常 1 分以内）。",
  "nas.thevm": "仮想マシン",
  "nas.forget": "この keelNAS を解除",
  "nas.forgetq": "この keelNAS を解除しますか？仮想マシンとデータは残り、このページから管理しなくなります。",
  "nas.edit": "編集",
  "nas.editshare": "{0} を使えるユーザー",
  "nas.passwd": "パスワード変更",
  "nas.passwdof": "{0} の新しいパスワード",
  "nas.protectbtn": "保護する",
  "nas.protecttitle": "{0} を保護",
  "nas.protectnote": "このディスクがストレージのミラーになります。ディスクの内容は消去されます。",
  "scrub.every.auto": "30 日ごと",
  "nas.scrub.auto": "前回のチェックから 30 日後、{0}",
  "nas.scrub.utc": "UTC",
  "nas.scrub.note": "チェックはストレージ上の全データを読み、ミラーで直せるものを修復します。共有は使えますが、実行中は遅くなります。「30 日ごと」は前回のチェックから 30 日後に行います。時刻は UTC です（keelNAS には独自のタイムゾーンがありません）。",
  "nas.scrub.nobytes": "{0} かかりました（速度の記録なし）",
  "nas.scrub.left": "残り {0}",
  "nas.scrub.lastnone": "まだチェックしていません。",
  "nas.scrub.superseded": "終了を確認する前に次のスキャンに置き換わりました",
  "nas.dev.disk": "ディスク",
  "nas.dev.state": "状態",
  "nas.dev.size": "サイズ",
  "nas.attach.title": "{0} にディスクを追加",
  "nas.attach.hint": "ディスクはデータのもう一つのコピー（ミラー）になります。データがすべてコピーされ、ここに resilver として表示されます。ディスクの内容は消去されます。ミラーするディスク以上の大きさが必要です。",
  "nas.detachq": "{0} を {1} から外しますか？データは他のディスクに残ります。ディスクが一つになると、再び追加するまで二つ目のコピーはありません。",
  "nas.replace": "交換",
  "nas.replace.title": "{0} を交換",
  "nas.replace.hint": "新しいディスクが {0} の代わりになります。データがコピーされ（resilver）、終わると古いディスクは外れます。新しいディスクの内容は消去されます。同じ大きさ以上が必要です。",
  "nas.replace.missing": "{0}（見つからない、以前は {1}）",
  "nas.export": "エクスポート",
  "nas.export.title": "{0} をエクスポート",
  "nas.export.note": "ストレージをデータごと keelNAS から外します（ディスクを別のマシンに移すときなど）。先に共有と LUN を削除してください。「ディスク上で見つかったプール」から再びインポートできます。",
  "nas.delete": "削除",
  "nas.delete.title": "{0} を削除",
  "nas.delete.note": "このストレージ上のすべてが破棄され、ディスクは空きに戻ります。元に戻せません。先に共有と LUN を削除してください。",
  "nas.confirmname": "確認のためストレージ名（{0}）を入力",
  "nas.expand.note": "このストレージは {0} 大きくできます：ディスクが使用分より大きいです（小さいディスクを大きいものに交換した）。",
  "nas.expandq": "{0} をディスクの全容量まで拡張しますか（zpool online -e）？何も消去されません。元に縮小はできません。",
  "nas.expanded": "{0} は {1} になりました",
  "nas.labelclear": "ラベルを消去",
  "nas.labelclear.title": "{0} の ZFS ラベルを消去",
  "nas.labelclear.note": "ディスク {0} にはインポートされていないプール {1} のラベルがあります。消去するとそのプールのこのディスク上のデータは失われ、ディスクはストレージに使えるようになります。",
  "nas.labelclear.confirm": "確認のため {0} を入力",
  "nas.devhelp": "追加：データのコピーを一つ増やします（単一ディスクがミラーになります）。外す：ディスクをミラーから外します（最後に動いているディスクは不可）。交換：見つからない・故障・小さいディスクを新しいディスクに置き換えます。",
  "nas.pickdisks": "1 台、または同じ内容を保存する 2 台を選びます。",
  "nas.keepnote": "0 = その種類は作成しません。手動のスナップショットは自動では削除されません。",
  "nas.newuser": "ユーザーを作成",
  "nas.newlun": "LUN を作成",
  "nas.noshares": "共有はまだありません。",
  "nas.noluns": "LUN はまだありません。",
  "nas.tab.overview": "概要",
  "nas.tab.storage": "ストレージ",
  "nas.tab.shares": "共有",
  "nas.tab.users": "ユーザー",
  "nas.tab.iscsi": "iSCSI",
  "nas.alerts": "対応が必要",
  "nas.alert.pool_degraded": "{0} のディスクが 1 台動いていません。データは保護されていません。ディスクを交換してください。",
  "nas.alert.pool_no_protection": "{0} はディスク 1 台です。故障するとデータは失われます。2 台目を追加すると保護できます。",
  "nas.alert.pool_full": "{0} の空きがほとんどありません。",
  "nas.alert.disk_failing": "ディスク {0} が故障の兆候を報告しています。交換してください。",
  "nas.alert.scrub_errors": "{0} の前回の検査で修復できないエラーが見つかりました。",
  "nas.alert.apply_failed": "keelNAS が設定を反映できませんでした：{0}",
  "nas.alert.snapshot_failed": "{0} のスナップショットに失敗しました。",
  "nas.alert.name_conflict": "LAN 上の別の機器も名前 {0} に応答しています。",
  "nas.snaps": "スナップショット",
  "nas.snapsof": "{0} のスナップショット",
  "nas.snapnow": "今すぐ作成",
  "nas.nosnaps": "スナップショットはまだありません。変更があれば 1 時間ごとに自動で作成されます。",
  "nas.snaptime": "時刻",
  "nas.snapclass": "種類",
  "nas.class.hourly": "毎時",
  "nas.class.daily": "毎日",
  "nas.class.weekly": "毎週",
  "nas.class.manual": "手動",
  "nas.delsnapq": "{0} のこのスナップショットを削除しますか？",
  "nas.snapnote": "Windows では、共有内のファイルやフォルダーを右クリックし、プロパティ、以前のバージョン。",
  "nas.keep": "自動スナップショット設定",
  "nas.keep.hourly": "毎時",
  "nas.keep.daily": "毎日",
  "nas.keep.weekly": "毎週",
  "nas.save": "保存",
  "nas.saved": "保存しました",
  "nas.smartbad": "故障の兆候",
  "nas.none": "このホストに keelNAS はありません。",
  "nas.down": "keelNAS が応答しません。",
  "nas.retry": "再試行",
  "nas.healthy": "正常",
  "nas.storage": "ストレージ",
  "nas.storagen": "ストレージ {0}",
  "nas.nostorage": "ストレージはまだありません。",
  "nas.nodisks": "空きディスクがありません。先に keelNAS のゲストにディスクを追加してください。",
  "nas.disk.busy": "keelNAS が使わないディスク",
  "nas.disk.foreign": "インポートされていないプール {0} のディスク：keelNAS は書き込みません（データを使うにはプールをインポート）",
  "nas.disk.destroyed": "破棄されたプール {0} があります：データを復旧できる可能性があるため、keelNAS は書き込みません",
  "nas.disk.inpool": "プール {0} に属します",
  "nas.disk.parts": "空ではありません：{0} パーティションがあります",
  "nas.disk.fs": "空ではありません：{0} ファイルシステムがあります",
  "nas.disk.data": "空ではありません：先頭にデータがあります",
  "nas.disk.unknown": "確認できません：使いません",
  "nas.imp.found": "ディスク上のプール",
  "nas.imp.what": "ほかの場所で作られ、インポートされていない ZFS プールです。keelNAS はそのディスクに触れません。データごと使うにはインポートします。",
  "nas.imp.disks": "ディスク {0} 台",
  "nas.imp.raw": "（物理容量）",
  "nas.imp.lastby": "最後に別のシステム（{0}）で使われました",
  "nas.imp.btn": "インポート",
  "nas.imp.go": "プールをインポート",
  "nas.imp.title": "プール {0} のインポート",
  "nas.imp.note": "プールとデータはそのままです（アップグレードも設定変更もしません）。ファイルシステムは keelNAS 内の {0} の下にマウントされ、元のマウントポイントがシステムを覆うことはありません。ほかのストレージと同様、keelNAS は設定のコピーをプールに保存します。",
  "nas.imp.taken": "keelNAS には {0} という名前のプールがすでにあります：別の名前でインポートしてください（新しい名前はプールに書き込まれます）。",
  "nas.imp.name": "名前",
  "nas.imp.otherhost": "このプールは最後に別のシステム（{0}）で使われました。そのシステムはもうこれらのディスクを使っていません：プールを引き継ぎます。",
  "nas.protected": "保護あり",
  "nas.unprotected": "保護なし",
  "nas.onhost": "ホストのストレージ上",
  "nas.addprotect": "{0}（{1}）で保護する",
  "nas.protectq": "{0} を {1} のミラーとして追加しますか？{0} の内容は消去されます。",
  "nas.newstorage": "ストレージを作成",
  "nas.mirror": "データを保護する：2 台のディスクに同じ内容を保存（推奨）",
  "nas.twoneedmirror": "保護なしで 2 台をまとめることはできません。ストレージを 2 つ作成してください。",
  "nas.make": "ストレージを作成",
  "nas.users": "ユーザー",
  "nas.usersnote": "共有を開けるユーザーです。keelOS のログインアカウントではありません。",
  "nas.username": "ユーザー名",
  "nas.password": "パスワード",
  "nas.adduser": "ユーザーを追加",
  "nas.delete": "削除",
  "nas.deluserq": "ユーザー {0} を削除しますか？すべての共有から外されます。",
  "nas.shares": "共有",
  "nas.share": "共有",
  "nas.address": "アドレス",
  "nas.rw": "読み書き",
  "nas.ro": "読み取り専用",
  "nas.noaccess": "アクセス不可",
  "nas.acc.who": "アクセスできるユーザーとグループ",
  "nas.acc.none": "まだ誰もいません：下でユーザーかグループを追加してください。",
  "nas.acc.adduser": "ユーザーを追加…",
  "nas.acc.addgroup": "グループを追加…",
  "nas.acc.remove": "削除",
  "nas.acc.gone": "{0}（存在しません）",
  "nas.imp.destroyed": "破棄済み",
  "nas.imp.recover": "復旧",
  "nas.imp.recovertitle": "プール {0} の復旧",
  "nas.imp.recovergo": "プールを復旧",
  "nas.imp.recovernote": "このプールは破棄されました（zpool destroy）が、ディスクに書き込みがなければデータは残っています。復旧すると、破棄した時点の状態で再びインポートします。",
  "nas.manager": "管理者",
  "nas.managernote": "管理者は共有内のすべてをフルコントロールでき、リストに関係なくどのフォルダーにも入れます。Windows の「プロパティ → セキュリティ」でアクセス許可も変更できます。",
  "nas.rootmanagers": "共有のルートでフォルダーを作成・名前変更・削除できるのは管理者だけにする",
  "nas.folders": "フォルダー",
  "nas.foldersof": "{0} のフォルダー",
  "nas.folder": "フォルダー",
  "nas.fd.who": "使えるユーザー",
  "nas.fd.likeshare": "共有と同じ",
  "nas.fd.plus": "共有と同じ、加えて {0}",
  "nas.fd.mgronly": "管理者のみ",
  "nas.fd.other": "Windows で設定された項目あり",
  "nas.fd.new": "フォルダーを作成",
  "nas.fd.make": "フォルダーを作成",
  "nas.fd.namehint": "Windows で使える名前：\\ / : * ? \" < > | は使えません。末尾の空白とピリオドも不可。",
  "nas.fd.mode.share": "共有と同じ：この共有を使える全員",
  "nas.fd.mode.own": "次のユーザーだけ（と共有の管理者）",
  "nas.fd.note": "独自のリストを持つフォルダーには、リストにある人だけが入れます。ほかの人にはフォルダー自体が見えません。中身はフォルダーに従います。これはフォルダーの実際のアクセス許可です。Windows の「プロパティ → セキュリティ」に同じものが表示され、そこで変更した内容もここに表示されます。",
  "nas.fd.othernote": "このフォルダーには、Windows で設定された「読み書き」でも「読み取り専用」でもないアクセス許可があります。ここで保存すると置き換えられます。",
  "nas.fd.again": "再適用",
  "nas.fd.againnote": "ほかのフォルダーから移動したファイルは元のアクセス許可のままです。「再適用」で、すべてのファイルにそのフォルダーのアクセス許可を設定し直します。",
  "nas.fd.delq": "フォルダー {0} を削除しますか？空のフォルダーだけ削除できます。",
  "nas.fd.none": "この共有にはまだフォルダーがありません。",
  "nas.fd.oldkeel": "フォルダー機能には、このホストの keelOS の更新が必要です。",
  "nas.acl.jobcount": "アクセス許可を設定中：ファイルを数えています…",
  "nas.acl.jobrun": "アクセス許可を設定中：{0} / {1}",
  "nas.acl.jobfailed": "アクセス許可の設定に失敗しました：{0}",
  "nas.used": "使用量",
  "nas.newshare": "共有を作成",
  "nas.sharename": "名前",
  "nas.addshare": "共有を作成",
  "nas.audit": "アクセス記録",
  "nas.auditof": "{0} のアクセス記録",
  "nas.audit.on": "誰がどのファイルを開いた・変更した・名前変更した・削除したかを記録する（アクセス記録）",
  "nas.audit.note": "記録はこの共有のストレージに保存されます（保存期間はアクセス記録の画面で設定）。フォルダーを見ただけでは記録しません。1 分以内に同じファイルを開き直しても 1 回と数えます。",
  "nas.audit.badge": "記録中",
  "nas.audit.off": "この共有はアクセス記録がオフです（「編集」でオン）。以前の記録は表示されます。",
  "nas.audit.from": "開始",
  "nas.audit.to": "終了",
  "nas.audit.user": "ユーザー",
  "nas.audit.act": "操作",
  "nas.audit.q": "パスに含む",
  "nas.audit.all": "すべて",
  "nas.audit.search": "検索",
  "nas.audit.none": "記録はありません。",
  "nas.audit.more": "新しい {0} 件だけ表示しています。条件を絞ってください。",
  "nas.audit.time": "日時",
  "nas.audit.ip": "コンピューター",
  "nas.audit.path": "ファイル",
  "nas.audit.a.connect": "接続",
  "nas.audit.a.read": "開いた",
  "nas.audit.a.write": "変更",
  "nas.audit.a.create": "作成",
  "nas.audit.a.rename": "名前変更",
  "nas.audit.a.delete": "削除",
  "nas.audit.a.mkdir": "フォルダー作成",
  "nas.audit.a.denied": "拒否",
  "nas.audit.a.acl": "権限の変更",
  "nas.audit.a.access": "他人のアクセス権を表示",
  "nas.ea": "実際のアクセス権",
  "nas.ea.title": "ある人が実際に入れるフォルダー",
  "nas.ea.who": "ユーザーまたはグループ",
  "nas.ea.pick": "ユーザーかグループを選んでください",
  "nas.ea.filter": "絞り込み：アカウントか名前の一部",
  "nas.ea.all": "どの共有にも入れない人も表示",
  "nas.ea.count": "{0} / 全 {1}",
  "nas.ea.via": "経由するグループ：{0}",
  "nas.ea.groupnote": "グループの場合：メンバーが少なくともできること（個人は他のグループや自分の名前でさらに権限を持つことがあります）。",
  "nas.ea.disabled": "このアカウントは無効です。どこにも入れません。",
  "nas.ea.note": "ディスク上の実際の権限から、この人が Windows から接続したときにシステムが判断するとおりに表示します。フォルダーだけを表示し、ファイルは表示しません。「以前のバージョン」（スナップショット）の古い権限は含みません。フォルダーをクリックすると下の階層を開きます。",
  "nas.ea.mixed": "下で異なる",
  "nas.ea.mixedhint": "さらに下に個別の権限があります。開いて確認してください",
  "nas.ea.none0": "フォルダーはありません。",
  "nas.ea.loading": "読み込み中…",
  "nas.ea.a.rw": "読み書き",
  "nas.ea.a.ro": "読み取りのみ",
  "nas.ea.a.pass": "通過のみ",
  "nas.ea.a.none": "アクセス不可",
  "nas.ea.a.deny": "拒否",
  "nas.ea.w.everyone": "全員",
  "nas.ea.w.owner": "所有者",
  "nas.ea.w.group": "所有グループ",
  "nas.ea.y.deny": "{0} を拒否",
  "nas.ea.y.pass": "個別設定",
  "nas.ea.y.here": "（このフォルダーに直接設定）",
  "nas.ea.y.from": "（{0} から継承）",
  "nas.ea.y.fromroot": "（共有のルートから継承）",
  "nas.ea.y.inh": "（継承）",
  "nas.ea.y.no_entry": "許可するエントリがありません",
  "nas.ea.y.not_in_share": "この共有の一覧にありません",
  "nas.ea.y.disabled": "アカウントが無効です",
  "nas.ea.y.blocked": "上の {0} を通過できません",
  "nas.ea.y.blockedroot": "共有のルートを通過できません",
  "nas.ea.y.unknown": "システムが拒否していますが、権限からは理由がわかりません",
  "nas.audit.keep": "すべての共有の記録の保存期間",
  "nas.audit.keep.y": "{0} 年",
  "nas.audit.keep.d": "{0} 日",
  "nas.audit.keep.never": "無期限（削除しない）",
  "nas.audit.keep.save": "保存",
  "nas.audit.keep.shorterq": "保存期間を {0} にしますか？{1} より前の記録は次の 04:10（UTC）に完全に削除されます。すべての共有が対象です。",
  "nas.audit.keep.use": "すべての共有の記録は {0} です（日ごとのファイル {1} 個、最初は {2}）。",
  "nas.audit.keep.none": "記録はまだありません。",
  "nas.audit.utc": "日付は UTC の日、時刻はこのブラウザーのタイムゾーンで表示します。",
  "nas.sharenote": "共有にはユーザー名とパスワードが必要です。Windows は誰でも開ける共有を拒否します。",
  "nas.sharesneed": "共有を作る前に、ストレージとユーザーが必要です。",
  "nas.delshareq": "共有 {0} を外しますか？ファイルはストレージに残ります。",
  "nas.size": "サイズ",
  "nas.lunname": "名前",
  "nas.namehint": "英小文字・数字・- と _、先頭は英字、32 文字まで（例：lun0、backup-1）",
  "nas.sharenamehint": "英数字・- と _、先頭は英字、32 文字まで。大文字と小文字は入力どおりに表示されます（Scan と scan は同じ共有）。末尾に $ を付けると Windows の共有一覧に表示されません（例：Private$）。",
  "nas.sharerename": "古い名前でこの共有を使っているコンピューターは、新しい名前で接続し直してください（大文字・小文字だけの変更なら不要）。ファイルとアクセス記録は残ります。",
  "nas.addlun": "LUN を作成",
  "nas.dellunq": "LUN {0} を外しますか？データはストレージに残ります。",
  "nas.mem": "メモリ空き {0} / {1}、キャッシュ {2}",
  "nas.dir.title": "keelAuth のアカウント",
  "nas.dir.what": "この keelNAS を keelAuth につなぐと、そのユーザーとグループが keelAuth のパスワードで共有を開けます。パスワードの変更、無効化、削除は数秒で反映されます。ローカルユーザーはそのままです。",
  "nas.dir.none": "このホストにはまだ keelAuth がありません。",
  "nas.dir.toaccounts": "アカウント",
  "nas.dir.connect": "keelAuth につなぐ",
  "nas.dir.connectgo": "つなぐ",
  "nas.dir.from": "ユーザーとグループは {0} から",
  "nas.dir.synced": "最終確認 {0}",
  "nas.dir.syncnow": "今すぐ同期",
  "nas.dir.disconnect": "切断",
  "nas.dir.disconnectq": "{0} から切断",
  "nas.dir.whatbecomes": "この keelNAS にある keelAuth のユーザーをどうしますか？",
  "nas.dir.keep": "ローカルユーザーとして残す（ログインできる人はパスワードもそのまま。共有のグループはそのメンバーに置き換え）",
  "nas.dir.delete": "削除する（どの共有も使えなくなります）",
  "nas.dir.nousers": "keelAuth にはまだユーザーがいません。",
  "nas.dir.display": "名前",
  "nas.dir.groups": "グループ",
  "nas.dir.state": "SMB",
  "nas.dir.ok": "ログイン可",
  "nas.dir.disabled": "keelAuth で無効",
  "nas.dir.nopw": "SMB パスワードがまだありません：keelAuth でもう一度パスワードを設定してください",
  "nas.dir.p.local_user": "作成せず：同名のローカルユーザーがいます",
  "nas.dir.p.system_account": "作成せず：同名のシステムアカウントがあります",
  "nas.dir.p.bad_uid": "作成せず：ユーザー番号が使えません",
  "nas.dir.p.bad_name": "作成せず：名前が使えません",
  "nas.dir.p.bad_gid": "作成せず：グループ番号が使えません",
  "nas.dir.p.system_group": "作成せず：同名のシステムグループがあります",
  "nas.dir.note": "ユーザーとグループは keelAuth（アカウントタブ）で変更します。共有で選べます。グループは @名前 と書きます。",
  "nas.dir.userlabel": "{0}（keelAuth）",
  "nas.dir.grouplabel": "グループ {0}（keelAuth）",
  "nas.ds.dataset": "データセット",
  "nas.ds.auto": "自動スナップショット",
  "nas.ds.autohint": "このデータセットのスナップショットを毎時・毎日・毎週自動で作成します（保存数は一覧の下のボタンで設定）。共有されているデータセットは既定でオン、それ以外はチェックするとオンになります。",
  "nas.ds.autoon": "{0} の自動スナップショットをオンにしました",
  "nas.ds.autooff": "{0} の自動スナップショットをオフにしました",
  "nas.ds.notmounted": "（マウントされていません）",
  "nas.ds.sharedas": "{0} として共有",
  "nas.ds.share": "共有",
  "nas.ds.props": "共有の設定",
  "nas.ds.browse": "閲覧",
  "nas.ds.new": "新しいデータセット",
  "nas.ds.newin": "{0} に新しいデータセット",
  "nas.ds.make": "データセットを作成",
  "nas.ds.delq": "データセット {0} を、中のファイルとスナップショットごと削除しますか？元に戻せません。",
  "nas.ds.sharetitle": "{0} を共有",
  "nas.ds.browsetitle": "{0} のファイル",
  "nas.ds.empty": "空です。",
  "nas.ds.trunc": "最初の {0} 件だけを表示しています。",
  "nas.ds.name": "名前",
  "nas.ds.modified": "更新日時",
  "nas.ds.link": "（リンク）",
  "nas.ds.readonly": "見るだけです。ファイルは共有から変更してください。",
  "nas.ds.ownercol": "所有者",
  "nas.ds.chown": "所有者を変更",
  "nas.ds.chowntitle": "{0} の所有者を変更",
  "nas.ds.chownuser": "新しい所有者",
  "nas.ds.chowngo": "所有者を変更",
  "nas.ds.ownernowis": "ファイルは現在 {0} のものです。",
  "nas.ds.chownnote": "このデータセットのすべてのファイルとフォルダーを、このユーザーと keelnas グループのものにします（フォルダー 2770、ファイル 0660、keelNAS が作るデータセットと同じ）。元の所有者と権限は残りません。下のデータセットはそのままです。大きなデータセットでは時間がかかり、進み具合はここに表示されます。",
  "nas.ds.needowner": "ファイルが keelNAS のユーザーのものではありません。先に所有者を変更してください。",
  "nas.ds.jobcount": "所有者を変更中：ファイルを数えています…",
  "nas.ds.jobrun": "所有者を変更中：{0} / {1}",
  "nas.ds.jobfailed": "所有者の変更に失敗しました：{0}",
  "nas.net.old": "この keelNAS は古いバージョンで、ネットワーク設定がありません。マーケットから作り直すと使えます。",
  "nas.make.name": "名前",
  "nas.instances": "このホストの keelNAS",
  "nas.ok": "実行中",
  "nas.alertsn": "{0} 件の要対応",
  "nas.all": "すべての keelNAS",
  "nas.renameq": "新しい名前：",
  "nas.rename": "名前を変更",
  "nas.deleteq": "{0} を削除しますか？仮想マシンとすべてのディスク、共有内のファイルも削除され、元に戻せません。",
  "nas.deleteinst": "削除",
  "nas.off": "keelNAS は停止しています：仮想マシンが動いていません。",
  "nas.start": "keelNAS を起動",
  "nas.suspended": "keelNAS は一時停止中です。",
  "nas.resume": "keelNAS を再開",
  "nas.missing": "この keelNAS の仮想マシンはありません（削除済み）。",
  "nas.tab.network": "ネットワーク",
  "nas.tab.backups": "バックアップ取得",
  "nas.ar.open": "メール検索",
  "nas.ar.title": "{0} のバックアップ内のメールアーカイブ",
  "nas.ar.what": "ここに保管しているバックアップに含まれる keelMail のアーカイブ（全メール、各 30 日分）を検索します：最大 1 年前まで。検索・閲覧・ダウンロードは記録されます。",
  "nas.ar.audit": "監査ログ",
  "nas.ar.noaudit": "まだありません。",
  "nas.ar.a.search": "検索",
  "nas.ar.a.view": "閲覧",
  "nas.ar.a.download": "ダウンロード",
  "nas.ar.from_d": "開始日",
  "nas.ar.to_d": "終了日",
  "nas.ar.dir": "方向",
  "nas.ar.dir.all": "すべて",
  "nas.ar.dir.in": "受信",
  "nas.ar.dir.out": "送信",
  "nas.ar.dir.internal": "社内",
  "nas.ar.from": "差出人",
  "nas.ar.to": "宛先",
  "nas.ar.subject": "件名",
  "nas.ar.att": "添付",
  "nas.ar.body": "本文に含む",
  "nas.ar.search": "検索",
  "nas.ar.searching": "バックアップを検索中…",
  "nas.ar.n": "{0} 通",
  "nas.ar.more": "最新の {0} 通だけ表示：条件を絞ってください",
  "nas.ar.missing": "{0} 〜 {1} はまだバックアップにありません：keelMail で検索してください。",
  "nas.ar.time": "日時",
  "nas.ar.nosubject": "（件名なし）",
  "nas.ar.copy": "取得元のコピー",
  "nas.ar.eml": "ダウンロード（.eml）",
  "nas.bk.what": "keelNAS は他のシステム（keelMail、keelAuth、ほかに取得キーを出せるもの）の毎日のバックアップを、読み取り専用の取得キーで毎晩取りに行き、ここに暗号化して自分のルールで保管します。それらのシステムに侵入されても、ここのデータは消せません。",
  "nas.bk.add": "取得元を追加",
  "nas.bk.addgo": "確認して追加",
  "nas.bk.added": "{0} を追加しました：指定時刻に初回取得します（または「今すぐ取得」）",
  "nas.bk.token": "取得キー",
  "nas.bk.tokenhint": "取得元で作ります：keelMail → バックアップ → バックアップ機による取得 → 取得キーを作成。keelNAS が今すぐ接続して確認します。",
  "nas.bk.pool": "ストレージ",
  "nas.bk.hour": "取得時刻",
  "nas.bk.hourhint": "毎日この時刻（UTC：keelNAS は独自のタイムゾーンを持ちません。17:00 UTC は日本の 02:00）。失敗したら 1 時間ごとに再試行します。",
  "nas.bk.newtoken": "新しい取得キー（空欄：変更しない）",
  "nas.bk.newtokenhint": "取得元でキーを作り直したとき。",
  "nas.bk.keep": "保管期間",
  "nas.bk.keepd": "毎日のコピーの保管数",
  "nas.bk.keepm": "毎月のコピーの保管数（各月の最初のもの）",
  "nas.bk.keepnow": "ここでの保管：最新 {0} 日分と、直近 {1} か月の各月最初の 1 つ。",
  "nas.bk.source": "取得元",
  "nas.bk.state": "状態",
  "nas.bk.last": "前回の取得",
  "nas.bk.copies": "コピー数",
  "nas.bk.oldest": "最古 {0}",
  "nas.bk.size": "サイズ",
  "nas.bk.running": "取得中",
  "nas.bk.paused": "停止中",
  "nas.bk.failed": "失敗",
  "nas.bk.ok": "正常",
  "nas.bk.never": "未取得",
  "nas.bk.now": "今すぐ取得",
  "nas.bk.fetching": "取得を開始しました（バックグラウンド）",
  "nas.bk.pause": "一時停止",
  "nas.bk.resume": "再開",
  "nas.bk.delete": "削除",
  "nas.bk.delq": "{0} の取得をやめますか？",
  "nas.bk.deldataq": "ここに保管しているコピー（{0}）も削除しますか？キャンセルで残します。",
  "nas.bk.none": "取得元はまだありません。",
  "nas.bk.nopool": "先にストレージを作ってください：コピーはそこに保管します。",
  "nas.bk.keyset": "コピーはこの keelNAS のシステムディスクにだけある鍵で暗号化されています。",
  "nas.bk.keynone": "暗号化の鍵は初回取得時に作られます。",
  "nas.bk.showkey": "鍵を表示",
  "nas.bk.lost": "この keelNAS にバックアップの暗号化鍵がありません（システムディスクが鍵なしで入れ替わりました）。%s のコピーは開けません。保存した鍵を入力するか、コピーを破棄してやり直してください（次の取得で新しい鍵が作られます）。",
  "nas.bk.lostkey": "保存した鍵を入力",
  "nas.bk.lostreset": "コピーを破棄してやり直す",
  "nas.bk.lostresetq": "%s のバックアップコピーをすべて破棄しますか？元の鍵がなければ開けません。次の取得で新しい鍵を作り、完全なコピーからやり直します。",
  "nas.bk.keyput": "保存した鍵（16 進 64 文字）",
  "nas.bk.keyok": "鍵を戻しました。コピーをまた開けます。",
  "nas.bk.key": "バックアップの暗号化鍵",
  "nas.bk.keynote": "安全な場所（パスワード管理ツール、紙）に保管してください。この keelNAS のシステムディスクを失った場合、コピーはこの鍵でしか開けません。",
  "nas.bk.old": "この keelNAS は古いためバックアップを取得できません：アップグレードしてください。",
  "nas.bk.max": "1 回分の上限（GiB）",
  "nas.bk.maxhint": "この取得元は毎回すべてのファイルを送ります。これより大きい場合は保存せず、取得は失敗になります（取得元の異常でストレージが一杯になるのを防ぎます）。",
  "nas.bk.download": "ダウンロード",
  "nas.bk.dltitle": "{0} のバックアップをダウンロード",
  "nas.bk.dlsnap": "どの回",
  "nas.bk.dlnote": "その回の取得元のファイルをまとめた .tar ファイルです。暗号化されていません。安全な場所に保管してください。",
  "nas.bk.dlold": "この keelOS はダウンロードを中継できません：keelOS をアップグレードしてください。",
  "nas.tab.hardware": "ハードウェア",
  "nas.hw.what": "この keelNAS の各ディスクと SMART の現在の値：状態、温度、通電時間、代替処理済み／保留セクタ（NVMe は寿命とメディアエラー）。状態の欄を押すとディスクが報告する内容を全部見られます。ページを開いたときにディスクから読み、開いている間は毎分読み直します。スリープ中のディスクは起こさず、日次点検時の値を表示します。",
  "nas.hw.old": "この keelNAS は古く、ハードウェアページがありません。2026-10-14 以降の版に更新してください（概要から）。",
  "nas.hw.storage": "ストレージ",
  "nas.hw.virtual": "仮想ディスク",
  "nas.hw.ndisks": "ディスク {0} 台",
  "nas.hw.system": "システム",
  "nas.hw.standby": "スタンバイ",
  "nas.hw.standbytip": "ディスクはスリープ中で起こしていません。日次点検時の値です",
  "nas.hw.readat": "{0} に読み取り",
  "nas.net": "LAN",
  "nas.net.mode": "アドレスの取得",
  "nas.net.dhcp": "DHCP（自動）",
  "nas.net.static": "固定アドレス",
  "nas.net.addr": "アドレス",
  "nas.net.gw": "ゲートウェイ",
  "nas.net.dns": "DNS サーバー",
  "nas.net.nic": "ネットワークカード",
  "nas.net.link": "接続中",
  "nas.net.nolink": "未接続",
  "nas.net.internal": "keelOS は専用の内部リンク（{0}）で keelNAS を管理するため、ここで設定を誤っても必ず元に戻せます。",
  "nas.net.nointernal": "この keelNAS には keelOS への内部リンクがありません（導入前に作成されたため）。keelOS は LAN 経由で接続しており、アドレスを誤ると接続できなくなります。マーケットから作り直すとリンクが付きます。",
  "nas.net.title": "keelNAS の LAN 設定",
  "nas.net.note": "保存の数秒後に反映されます。旧アドレスで共有を使っているコンピューターは新しいアドレスに変更してください。",
  "nas.net.saved": "保存しました。keelNAS は数秒後に新しいアドレスになります。",
  "nas.names": "LAN 上の名前",
  "nas.names.info": "LAN 内のコンピューターは DNS サーバーなしで、この名前で keelNAS を見つけられます（\\\\名前\\共有）。古いファイルサーバーを keelNAS に置き換えるとき、古いサーバーの名前に応答させれば、複合機・ショートカット・スクリプトに書かれたパスをそのまま使えます。",
  "nas.names.none": "keelNAS はどの名前にも応答しません。コンピューターはアドレスで接続します。",
  "nas.names.ok": "応答中",
  "nas.names.checking": "確認中",
  "nas.names.taken": "{0} がこの名前を使っています。その機器が LAN からなくなると keelNAS が引き継ぎます",
  "nas.names.both": "{0} もこの名前に応答しています",
  "nas.names.title": "LAN 上の名前",
  "nas.names.label": "名前",
  "nas.names.hint": "コンマで区切ります。それぞれ英数字とハイフンで 15 文字まで、大文字と小文字は区別しません。空欄：名前に応答しません。",
  "nas.names.saved": "保存しました。keelNAS はほかの機器がこの名前を使っていないことを確認してから応答を始めます。",
  "nas.hw.health": "状態",
  "nas.hw.h.tip": "このディスクが報告するすべての情報（SMART、エラーログ）を表示",
  "nas.hw.realloc": "代替処理済/保留",
  "nas.hw.mediaerr": "メディアエラー",
  "nas.hw.h.mediatip": "ディスクが累積している「メディアおよびデータ整合性エラー」の回数（NVMe ヘルスログ）。読み書き時にデータの検証に失敗した回数で、出荷時からの累計です",
  "nas.hw.disks": "ディスク",
  "nas.hw.name": "名前",
  "nas.hw.model": "モデル",
  "nas.hw.serial": "シリアル番号",
  "nas.hw.size": "容量",
  "nas.hw.temp": "温度",
  "nas.hw.hours": "通電時間",
  "nas.hw.wear": "寿命消費",
  "nas.hw.passed": "正常",
  "nas.hw.failed": "異常",
  "nas.hw.nosmart": "SMART なし",
  "nas.hw.h.nvmelog": "NVMe ヘルスログ（log page 2）",
  "nas.hw.h.title": "{0} の状態の詳細",
  "nas.hw.burning": "ゼロ書き込み・読み戻し中 {0}%",
  "nas.hw.burnqueue": "ゼロ書き込み・読み戻し：待機中",
  "nas.hw.burnformat": "フォーマット中（FORMAT UNIT、その後ゼロ書き込み・読み戻し）{0}%",
  "nas.tab.move": "移行",
  "nas.tab.view": "keelView",
  "nas.kv.title": "keelView 用の写真",
  "nas.kv.what": "keelView は iPad のフォトフレームアプリです。オンにすると、keelNAS は LAN 上に読み取り専用の小さなポート（HTTPS、ポート {0}）を開きます。下のコードを読み取った iPad がペアリングを申請し、ここで承認して、表示してよいフォルダを選びます。ペアリングした機器はそのフォルダの写真だけを読めます。変更は一切できません。",
  "nas.kv.old": "この keelNAS は古いため keelView に対応していません：アップグレードしてください。",
  "nas.kv.on": "オンにする",
  "nas.kv.off": "オフにする",
  "nas.kv.offq": "写真サービスをオフにしますか？ポートが閉じ、どの機器も写真を取得できなくなります。ペアリング済みの機器は残り、オンに戻せばまた使えます。",
  "nas.kv.onb": "オン",
  "nas.kv.offb": "オフ",
  "nas.kv.listening": "ポート {0} で待ち受け中",
  "nas.kv.notlistening": "ポート {0} を開けません（ログ参照）。1 分ごとに再試行します",
  "nas.kv.isoff": "サービスはオフです：ポートは閉じています。",
  "nas.kv.code": "コード",
  "nas.kv.codewhat": "keelView で読み取ります。この keelNAS の場所と見分け方だけが書かれています。秘密は含まれず、変わることもないので、表示したままでも印刷しても構いません。誰を入れるかは下で決めます。",
  "nas.kv.nocode": "コードを出せません：{0}",
  "nas.kv.addrnote": "コードにはこの keelNAS のアドレス（{0}）が書かれています。アドレスが変わると、ペアリング済みの機器は読み取り直しが必要です：keelNAS に固定アドレスを設定してください（ネットワーク）。",
  "nas.kv.waiting": "承認待ちの機器",
  "nas.kv.nowaiting": "ありません。コードを読み取った機器はすぐここに現れます。",
  "nas.kv.name": "機器",
  "nas.kv.check": "番号",
  "nas.kv.from": "アドレス",
  "nas.kv.asked": "申請時刻",
  "nas.kv.checkhint": "番号が iPad の画面と同じときだけ承認してください。",
  "nas.kv.accept": "承認",
  "nas.kv.deny": "断る",
  "nas.kv.accepttitle": "{0} を承認",
  "nas.kv.acceptnum": "iPad の画面の番号が次と同じであること",
  "nas.kv.share": "共有",
  "nas.kv.folder": "表示してよいフォルダ",
  "nas.kv.whole": "共有全体",
  "nas.kv.up": "上へ",
  "nas.kv.nosub": "この下にフォルダはありません。",
  "nas.kv.nphotos": "このフォルダ直下の写真：{0} 枚",
  "nas.kv.noshares": "共有がまだありません：先に作成してください（共有）。",
  "nas.kv.devices": "ペアリング済みの機器",
  "nas.kv.nodevices": "まだありません。",
  "nas.kv.paired": "ペアリング時刻",
  "nas.kv.seen": "最終アクセス",
  "nas.kv.notseen": "keelNAS の起動後はまだ",
  "nas.kv.remove": "削除",
  "nas.kv.removeq": "{0} を削除しますか？すぐに写真を取得できなくなります。再び使うにはコードの読み取りと承認がもう一度必要です。",
  "nas.mv.old": "この keelNAS は古いためデータを移せません：アップグレードしてください。",
  "nas.mv.src": "別の keelNAS に取りに来させる",
  "nas.mv.srcwhat": "トークンがあると、別の keelNAS が LAN 経由でこの keelNAS のデータセットを読み、自分の側へ移せます。読むだけで、ここで変わるのは移行が終わるまで残す専用のスナップショット 1 つだけです。移行が終わったらトークンを無効にしてください。",
  "nas.mv.newtok": "新しいトークン",
  "nas.mv.make": "作成",
  "nas.mv.tokid": "トークン",
  "nas.mv.host": "アドレス",
  "nas.mv.allow": "許可する IP",
  "nas.mv.created": "作成",
  "nas.mv.any": "制限なし",
  "nas.mv.revoke": "無効にする",
  "nas.mv.revokeq": "トークン {0} を無効にしますか？すぐに使えなくなり、これを使う移行は止まります。最後のトークンを無効にするとポートが閉じます。",
  "nas.mv.notok": "トークンはありません。",
  "nas.mv.openb": "開いている",
  "nas.mv.closedb": "閉じている",
  "nas.mv.listening": "ポート {0} で待ち受け中です（下のトークンのみ）。",
  "nas.mv.closed": "ポート {0} はトークンがある間だけ開きます。",
  "nas.mv.notlistening": "トークンはありますがポート {0} が待ち受けていません：keelNAS が毎分やり直します。",
  "nas.mv.allowhint": "別の keelNAS のこのアドレスだけを通します。空欄：制限なし。",
  "nas.mv.hosthint": "別の keelNAS が接続するアドレス。空欄：この keelNAS の LAN アドレス。",
  "nas.mv.line": "トークン",
  "nas.mv.lineonce": "この行は今だけ表示されます。このウィンドウを閉じると二度と表示できません。なくしたらトークンを無効にして作り直してください。",
  "nas.mv.linewhere": "別の keelNAS で貼り付けます：移行 → 別の keelNAS から移す → 移行を始める。",
  "nas.mv.copy": "コピー",
  "nas.mv.copied": "コピーしました。",
  "nas.mv.copyhand": "このブラウザではページからコピーできません：行を選択して手でコピーしてください。",
  "nas.mv.dst": "別の keelNAS から移す",
  "nas.mv.dstwhat": "向こうで作ったトークン（移行 → 別の keelNAS に取りに来させる）で、この keelNAS がデータを取りに行きます。向こうは読まれるだけで、データはそのまま残ります。",
  "nas.mv.new": "移行を始める",
  "nas.mv.none": "移行はありません。",
  "nas.mv.nopool": "先にストレージを作ってください：データの置き場所が必要です。",
  "nas.mv.source": "移行元",
  "nas.mv.ds": "データセット",
  "nas.mv.state": "状態",
  "nas.mv.progress": "受信済み",
  "nas.mv.started": "開始",
  "nas.mv.ended": "終了",
  "nas.mv.details": "詳細",
  "nas.mv.s.running": "実行中",
  "nas.mv.s.failed": "失敗",
  "nas.mv.s.received": "受信済み：「完了」待ち",
  "nas.mv.s.done": "完了",
  "nas.mv.s.cancelled": "取り消し",
  "nas.mv.p.snapshot": "移行元でスナップショット",
  "nas.mv.p.estimate": "見積もり中",
  "nas.mv.p.transfer": "受信中",
  "nas.mv.p.settings": "ユーザーと設定",
  "nas.mv.continue": "続行",
  "nas.mv.cancel": "移行を取り消す…",
  "nas.mv.finish": "完了…",
  "nas.mv.forget": "消去",
  "nas.mv.cancelq": "{0} からの移行を取り消しますか？\n\nここで受信済みのもの（{1}）は削除され、移行元でもこの移行用のスナップショットが削除されます。作成済みのユーザーは残ります。",
  "nas.mv.finishq": "{0} からの移行を完了しますか？\n\n· 受信したデータセットは通常のもの（読み書き可）になります。\n· ここで共有を公開：{1}\n· iSCSI ターゲットを公開：{2}\n· 移行元のこの移行用スナップショットを削除します（移行元のデータは残ります）。\n\n先に移行元でこれらの共有と iSCSI ターゲットの利用を止めてください。",
  "nas.mv.finishpw": "その後、次の人はここでパスワードを設定し直す必要があります：{0}",
  "nas.mv.finished": "移行が完了しました。",
  "nas.mv.viewtitle": "{0} からの移行",
  "nas.mv.from": "移行元",
  "nas.mv.to": "移行先",
  "nas.mv.what": "種類",
  "nas.mv.size": "送信量",
  "nas.mv.bytes": "受信済み",
  "nas.mv.of": "{0} / {1}",
  "nas.mv.snapsnote": "スナップショット：選んだものと現在の内容（開始時に移行元で作成したもの）。",
  "nas.mv.receivednote": "すべて受信しました。今は読み取り専用で、まだ公開していません。「完了」で使い始めます。",
  "nas.mv.notes": "メモ",
  "nas.mv.pwlist": "移行後、次の人はパスワードを設定し直す必要があります（パスワードは移せません）：{0}",
  "nas.mv.token": "別の keelNAS のトークン",
  "nas.mv.tokhint": "別の keelNAS で作成：移行 → 別の keelNAS に取りに来させる → 新しいトークン。kbk1. で始まる 1 行です。",
  "nas.mv.pair": "接続",
  "nas.mv.other": "別のトークン",
  "nas.mv.pools": "移行元のストレージ",
  "nas.mv.poolfree": "空き {0} / {1}",
  "nas.mv.shares": "移行元の共有",
  "nas.mv.mode": "方法",
  "nas.mv.m.all": "すべて移す",
  "nas.mv.m.all.note": "データセットを履歴・共有・iSCSI ボリューム・ユーザーごとそのまま移します。送る量より多い空きが必要です。",
  "nas.mv.m.files": "ファイルを選ぶ",
  "nas.mv.m.files.note": "フォルダーとファイルを選び、現在の内容だけをコピーします。",
  "nas.mv.soon": "近日対応",
  "nas.mv.kind.share": "共有 {0}",
  "nas.mv.kind.lun": "iSCSI {0}",
  "nas.mv.kind.none": "共有なし",
  "nas.mv.unshared": "移行元で共有されていないもの（他のシステムが残したものなど）：チェックしたときだけ移します。",
  "nas.mv.rename": "新しい名前",
  "nas.mv.renamehint": "新しい名前：空欄なら同じ名前。共有や iSCSI ターゲットの名前も一緒に変わります。",
  "nas.mv.snaps": "スナップショット",
  "nas.mv.sall": "すべての履歴",
  "nas.mv.snone": "現在の内容だけ",
  "nas.mv.spick": "自分で選ぶ",
  "nas.mv.snote": "現在の内容は必ず移します（開始時に移行元でスナップショットを作成）。外したスナップショットと、それだけが持つ古いデータは送りません。",
  "nas.mv.npicked": "スナップショット {0} / {1}",
  "nas.mv.nsnaps": "{0} 個 + 現在の内容",
  "nas.mv.pool": "移行先",
  "nas.mv.check": "確認",
  "nas.mv.start": "開始",
  "nas.mv.stale": "確認の後で選択が変わりました：もう一度確認してください。",
  "nas.mv.est": "送信量 {0} · 1 割の余裕を含めた必要量 {1} · ここの空き {2}",
  "nas.mv.missing": "{0} 不足",
  "nas.mv.prob.clash": "ここに既にあります（名前を変えるか外してください）",
  "nas.mv.prob.uid": "ここで別の人が使っているユーザー ID",
  "nas.mv.prob.gid": "ここで別のグループが使っているグループ ID",
  "nas.mv.prob.space": "容量不足",
  "nas.mv.prob.other": "その他の問題",
  "nas.mv.okb": "OK",
  "nas.mv.ok": "問題ありません：移行を開始できます。",
  "nas.mv.nottaken": "移さないもの：{0}",
  "nas.mv.items": "項目",
  "nas.mv.s.selecting": "選択中",
  "nas.mv.p.changes": "移行元と比較中",
  "nas.mv.p.target snapshot": "ここでスナップショット",
  "nas.mv.p.delete": "ここで削除中",
  "nas.mv.p.share": "共有を作成中",
  "nas.mv.p.check": "確認中",
  "nas.mv.f.sharethere": "移行元の共有",
  "nas.mv.f.noshare": "移行元の keelNAS にはファイルを選べる共有がありません。",
  "nas.mv.f.pickhint": "共有を 1 つ選びます。向こうで今スナップショットを作成し、フォルダー・サイズ・ファイルはすべてそこから読みます。移るのはこの時点の内容で、向こうの共有はそのまま使えます。",
  "nas.mv.f.open": "フォルダーを読む",
  "nas.mv.f.from": "{1} の共有 {0} から",
  "nas.mv.f.tickhint": "フォルダーとファイルにチェックを付けます。フォルダーにチェックするとその下のすべてが対象です。フォルダーのサイズは向こうの keelNAS が数えます。数え終わるまで開始できません。",
  "nas.mv.f.name": "名前",
  "nas.mv.f.size": "サイズ",
  "nas.mv.f.files": "ファイル数",
  "nas.mv.f.modified": "更新日時",
  "nas.mv.f.counting": "集計中…",
  "nas.mv.f.included": "含まれています：上のフォルダーにチェック済み",
  "nas.mv.f.link": "（リンク）",
  "nas.mv.f.empty": "空のフォルダーです。",
  "nas.mv.f.more": "さらに {0} 件表示（未表示 {1} 件）",
  "nas.mv.f.trunc": "このフォルダーは最初の {0} 件だけ表示しています：すべて移すにはフォルダーにチェックしてください。",
  "nas.mv.f.line": "選択 {0} · ここの空き {1} · 必要 {2}（選択 × 1.05）",
  "nas.mv.f.into": "移行先の共有",
  "nas.mv.f.newshare": "新しい共有",
  "nas.mv.f.newname": "新しい共有の名前",
  "nas.mv.f.owner": "所有者がここにいないファイルの所有者",
  "nas.mv.f.ownerhint": "同じ名前のユーザーがここにいればファイルの所有者はそのまま、いなければこのユーザーになります。",
  "nas.mv.f.choose": "– 選択 –",
  "nas.mv.f.keepopen": "選んでいる間、移行は一覧で待っています（「詳細」でここに戻れます）。取り消すと向こうの keelNAS がスナップショットを削除します。",
  "nas.mv.f.est": "選択 {0} · 5 % の余裕を含めた必要量 {1} · ここの空き {2}",
  "nas.mv.f.tonew": "新しい共有 {0} へ",
  "nas.mv.f.toold": "ここにある共有 {0} へ",
  "nas.mv.f.tohere": "ここの共有 {0}",
  "nas.mv.f.tonewhere": "ここの共有 {0}（新規）",
  "nas.mv.f.ownerline": "所有者がいないファイル：{0}",
  "nas.mv.f.item": "選択したもの",
  "nas.mv.f.dir": "フォルダー",
  "nas.mv.f.file": "ファイル",
  "nas.mv.f.prob.counting": "まだ集計中",
  "nas.mv.f.prob.space": "容量不足",
  "nas.mv.f.prob.share": "ここの共有",
  "nas.mv.f.prob.owner": "所有者",
  "nas.mv.f.prob.item": "選択したもの",
  "nas.mv.f.ok": "問題ありません：コピーを開始できます。",
  "nas.mv.f.over": "ここの共有 {0} に既にあります：同じ名前のものは上書きされます。",
  "nas.mv.f.oversure": "同じ名前のものを上書きする",
  "nas.mv.f.overdone": "移行前から共有 {0} にあったもの（同名は上書き）：{1}",
  "nas.mv.f.st.done": "完了",
  "nas.mv.f.st.now": "コピー中",
  "nas.mv.f.st.broken": "中断：止まったところから続けます",
  "nas.mv.f.st.wait": "待機中",
  "nas.mv.f.resumed": "{0} 回再開",
  "nas.mv.f.rerunning": "もう一度実行中：{0}",
  "nas.mv.f.keepnote": "完了するまで、ここでこれらのフォルダーのファイルを変更しないでください：もう一度実行すると上書きまたは削除されます（先にここで作るスナップショットには残ります）。",
  "nas.mv.f.check": "確認",
  "nas.mv.f.checked": "{0} に確認：選択したものはすべて移行元のスナップショットと同じです。",
  "nas.mv.f.checkbad": "{0} に確認：移行元のスナップショットと違うものがあります。",
  "nas.mv.f.nf": "{0} ファイル · {1}",
  "nas.mv.f.diff": "{0} 件の違い",
  "nas.mv.f.andmore": "…ほか {0} 件",
  "nas.mv.f.resend": "この項目を再送",
  "nas.mv.f.changes": "スナップショット以降に移行元で変わったもの",
  "nas.mv.f.same": "移行元とここは同じです。",
  "nas.mv.f.c.added": "追加",
  "nas.mv.f.c.modified": "変更",
  "nas.mv.f.c.deleted": "削除",
  "nas.mv.f.c.moved_out": "選択範囲の外へ移動",
  "nas.mv.f.c.count": "{0} 件 · {1}",
  "nas.mv.f.deletednote": "もう一度実行するとここから削除されます",
  "nas.mv.f.movednote": "これらは移行元にまだあります（今の場所を表示）。選択範囲の外に移っただけです。もう一度実行するとここから削除されます。残すには、今あるフォルダーも選んでもう一度移すか、このまま完了してください。",
  "nas.mv.f.now": "現在 {0}",
  "nas.mv.f.tree": "その下すべて",
  "nas.mv.f.dropped": "変更と報告された {0} 件のファイルは読まれただけでした（状態変更時刻が同じ）：除外しました。",
  "nas.mv.f.rerun": "もう一度実行…",
  "nas.mv.f.recheck": "もう一度確認",
  "nas.mv.f.finish": "このまま完了…",
  "nas.mv.f.rerunq": "{0} からの移行をもう一度実行しますか？\n\n· まずここで共有 {1} のスナップショットを作成します：上書き・削除されたものはそこから戻せます。\n· 移行元から {2} 件のファイルとフォルダーを取得します（{3}）。\n· ここで {4} 件を削除します。\n\nその後もう一度確認します。",
  "nas.mv.f.finishq": "{0} からの移行を完了しますか？\n\n向こうの keelNAS がこの移行用のスナップショットを削除します。ここのファイルは共有 {1} にそのまま残り、これ以上は取得しません。",
  "nas.mv.f.cancelq": "{0} からの移行を取り消しますか？\n\nこれ以上は取得せず、向こうの keelNAS がこの移行用のスナップショットを削除します。ここにコピー済みのファイル（{1}）は共有 {2} に残ります。",
  "nas.mv.f.dropq": "{0} からのファイル選択をやめますか？\n\n向こうの keelNAS がそのためのスナップショットを削除します。まだ何もコピーしていません。",
  "nas.mv.f.runs": "もう一度実行 {0} 回",
  "nas.mv.f.heresnaps": "もう一度実行する前にここで作成したスナップショット（共有のスナップショット内）：{0}",
  "nas.mv.f.ckok": "一致",
  "nas.mv.f.hereonly": "ここにだけあって移行元のスナップショットにないもの：{0} 個のファイル · {1}。もともとここにあった（またはここで追加された）もので、相違ではありません。もう一度実行しても削除されません。",
  "nas.mv.f.hereonlyn": "ここだけ {0} 個",
  "nas.mv.f.srcsnap": "この移行のスナップショットは移行元で {0} を使っています。「終了」まで残ります。",
  "nas.mv.f.srcsnapold": "この移行のスナップショットは移行元で {0} を使っていました（{1} 時点）。いま相手の keelNAS が応答しません。",
  "nas.mv.f.srcsnapunk": "移行元のスナップショットの使用量はわかりません：相手の keelNAS が応答しません。",
  "nas.mv.f.rerunbytes": "もう一度実行して取得した量：{0}",
  "nas.mv.msg.item.unknown": "移行元にデータセット {0} がありません。",
  "nas.mv.msg.item.twice": "{0} がリストに二度あります。",
  "nas.mv.msg.item.rename": "新しい名前 {0}：小文字、数字、- と _、先頭は文字、32 文字まで。",
  "nas.mv.msg.item.snapshots": "スナップショット：すべて、なし、または選択。",
  "nas.mv.msg.item.nothing": "移行するものがありません。",
  "nas.mv.msg.snapshot.unknown": "{0} にスナップショット {1} がありません。",
  "nas.mv.msg.dataset.exists": "データセット {0} はここに既にあります：名前を変えるか、この項目を外してください。",
  "nas.mv.msg.share.exists": "共有 {0} はここに既にあります：名前を変えるか、この項目を外してください。",
  "nas.mv.msg.iscsi.exists": "iSCSI ターゲット {0} はここに既にあります（{1}）：名前を変えるか、この項目を外してください。",
  "nas.mv.msg.iscsi.volume": "この iSCSI ターゲットのボリュームは {1} ではなく {0} になります。",
  "nas.mv.msg.uid.name": "ユーザー {0} は移行元で uid {1}、ここで uid {2} です。「所有者を合わせる」をチェックすれば移行できます。",
  "nas.mv.msg.uid.id": "uid {0} は移行元で {1}、ここで {2} です。「所有者を合わせる」をチェックすれば移行できます。",
  "nas.mv.msg.gid.name": "グループ {0} は移行元で gid {1}、ここで gid {2} です。「所有者を合わせる」をチェックすれば移行できます。",
  "nas.mv.msg.gid.id": "gid {0} は移行元でグループ {1}、ここで {2} です。「所有者を合わせる」をチェックすれば移行できます。",
  "nas.mv.msg.space.all": "{0} の容量が足りません：送るのは {1}、1 割の余裕を含めて {2}、空き {3}、不足 {4}。",
  "nas.mv.msg.note.keelauthuser": "keelAuth ユーザー {0}（uid {1}）はこの keelNAS にいません：同じ keelAuth に接続してください。",
  "nas.mv.msg.note.keelauthgrp": "keelAuth グループ {0}（gid {1}）はこの keelNAS にありません：同じ keelAuth に接続してください。",
  "nas.mv.msg.note.unknownnames": "共有 {0} の名簿にある {1} はここにいません：ここにできてから入れるようになります。",
  "nas.mv.msg.task.exists": "{0} はここに既にあります：そのままにしました。",
  "nas.mv.msg.note.srckept": "移行元に {0}@{1} が残りました：{2}",
  "nas.mv.msg.note.snapstays": "{0}@{1} はここに残ります：{2}",
  "nas.mv.msg.note.dsstays": "{0} は残ります：{1}",
  "nas.mv.msg.note.apply": "設定の適用：{0}",
  "nas.mv.msg.sync.twice": "この keelNAS はすでにその keelNAS をこのストレージへ同期しています（同期 {0}）。",
  "nas.mv.msg.sync.taken": "{0} はすでに同期 {1} に入っています。",
  "nas.mv.msg.sync.nocommon": "{0} はすでにここにあり、ソースと共通のスナップショットがありません。外すか、先にここのものを削除してください。",
  "nas.mv.msg.sync.lun": "{0} はここで iSCSI ターゲットです。先にここのターゲットを削除してください。",
  "nas.mv.msg.sync.adopt": "{0} はすでにここにあります。{1} から続けられます。それ以降ここで変更した内容は巻き戻され、ここの新しいスナップショット {2} 個は削除されます。下のチェックで許可してください。",
  "nas.mv.msg.note.kept": "ここから同期を続けます（同期 {0}）。",
  "nas.sy.title": "同期を保つ：この keelNAS を別の keelNAS のバックアップにする",
  "nas.sy.what": "この keelNAS は別の keelNAS の共有とスナップショットを予定どおり取得し、読み取り専用で保管します。ここでは共有しません。相手が失われたとき、「メインにする」でコピーを同じ名前・同じ一覧の共有にします。",
  "nas.sy.new": "同期を追加…",
  "nas.sy.none": "同期している keelNAS はありません。",
  "nas.sy.source": "同期元",
  "nas.sy.schedule": "予定",
  "nas.sy.daily": "毎日 {0}",
  "nas.sy.every": "{0} 時間ごと",
  "nas.sy.hourly": "毎時",
  "nas.sy.state": "状態",
  "nas.sy.last": "前回の完了",
  "nas.sy.never": "まだ",
  "nas.sy.running": "同期中、{0}",
  "nas.sy.ok": "正常",
  "nas.sy.failed": "失敗",
  "nas.sy.paused": "一時停止",
  "nas.sy.run": "今すぐ同期",
  "nas.sy.settings": "設定",
  "nas.sy.details": "データセット",
  "nas.sy.promote": "メインにする…",
  "nas.sy.stop": "同期をやめる…",
  "nas.sy.token": "相手の keelNAS のトークン",
  "nas.sy.tokhint": "相手の keelNAS で作成：移行 → 別の keelNAS に取得させる → 新しいトークン。同期している間、そのトークンは残しておいてください。",
  "nas.sy.check": "確認",
  "nas.sy.start": "同期を開始",
  "nas.sy.mode.new": "新規：{0} を取得",
  "nas.sy.mode.adopt": "既にあり：{0} から継続",
  "nas.sy.adoptbox": "既にあるデータセットを共通スナップショットまで巻き戻す（以降の変更と新しいスナップショットは失われ、ここの共有は削除されます）",
  "nas.sy.follow": "相手で後から作った共有も自動で加える",
  "nas.sy.sched.day": "1 日 1 回",
  "nas.sy.sched.n": "N 時間ごと",
  "nas.sy.schedhint": "毎時 5 分に始まります（UTC：17:00 UTC は日本の 02:00）。失敗したら 1 時間ごとに再試行します。ストレージの検査と重なっても遅くなるだけです。",
  "nas.sy.keep": "ここに残すもの",
  "nas.sy.keep.hourly": "毎時スナップショット（新しい順）",
  "nas.sy.keep.days": "日次・週次スナップショット（日数）",
  "nas.sy.keep.months": "各月最初のスナップショット（月数）",
  "nas.sy.keephint": "これはこの keelNAS 自身の規則です。相手より長く残せ、同期では変わりません。相手で手動で作ったスナップショットは常に残ります。",
  "nas.sy.pausedbox": "一時停止（同期も警告もしない）",
  "nas.sy.ds": "ここのデータセット",
  "nas.sy.point": "同期時点",
  "nas.sy.behind": "遅れ",
  "nas.sy.behindv": "スナップショット {0} 個、{1}",
  "nas.sy.behind0": "なし",
  "nas.sy.gone": "同期元にはもうない",
  "nas.sy.drop": "外す",
  "nas.sy.dropq": "{0} を同期から外しますか？ここのコピーはそのまま（読み取り専用）残り、自動では戻りません。",
  "nas.sy.untracked": "相手にあって同期していない共有：",
  "nas.sy.add": "加える",
  "nas.sy.nosrc": "相手の keelNAS が応答しません：{0}",
  "nas.sy.promotetitle": "この keelNAS を {0} のデータのメインにする",
  "nas.sy.promotewhat": "コピーはこの keelNAS の読み書きできる共有になり、名前と一覧は前回同期時の相手のものです。同期は止まります。相手がこれらの共有を提供しなくなったときだけ行ってください。先に相手で利用者を切断し、「今すぐ同期」してから実行します。iSCSI ターゲットは先に相手で止めてください。",
  "nas.sy.force": "相手が失われた、または追いつけない：今のコピーのまま切り替える",
  "nas.sy.names": "相手のネットワーク上の名前も引き継ぐ（{0}）",
  "nas.sy.promotego": "メインにする",
  "nas.sy.promoted": "メインになりました：データセット {0} 個。",
  "nas.sy.stoptitle": "{0} からの同期をやめる",
  "nas.sy.stopwhat": "チェックしない限り、コピーとスナップショットは読み取り専用でここに残ります。",
  "nas.sy.destroy": "この同期がここに作ったコピーを削除する",
  "nas.sy.stopgo": "やめる",
  "nas.sy.keepmove": "同期を保つ…",
  "nas.sy.keepmoveq": "移行を終了せず、{0} から同期を保ちますか？データセットは読み取り専用のままで、ここでは共有されません。この keelNAS が毎日変更を取得します（予定は後で変更できます）。",
  "nas.sy.served": "バックアップ先",
  "nas.sy.servedrow": "{0}：前回の取得 {1}、データセット {2} 個",
  "nas.sy.old": "この keelNAS は古く、同期を保てません。アップグレードしてください。",
  "nas.mv.p.remapping": "所有者を変更中",
  "nas.mv.remap": "移行後に所有者をここのユーザーに合わせる",
  "nas.mv.remaphint": "2 台の keelNAS はそれぞれ独自にユーザー番号を付けるため、同じ人でもここでは番号が違います。チェックすると「完了」の時にまず全ファイルの所有者とアクセス権エントリをここの番号に変え、その後で共有を公開します。",
  "nas.mv.remapmap": "移行後の所有者（「完了」時に {0} 個のファイルシステムを走査）",
  "nas.mv.remapname": "名前",
  "nas.mv.remapthere": "移行元の番号",
  "nas.mv.remaphere": "ここの番号",
  "nas.mv.remapuser": "ユーザー",
  "nas.mv.remapgroup": "グループ",
  "nas.mv.remapnew": "移行で作成",
  "nas.mv.remapold": "ここに既存",
  "nas.mv.remapnone": "変更するものはありません：番号はすべてここと同じです。",
  "nas.mv.finishremap": "\n\nまず所有者をここの番号に変えます（{0} 個のファイルシステム）：ファイルが多いと時間がかかります。共有の公開はその後です。",
  "nas.mv.remapcol": "所有者",
  "nas.mv.remapprog": "所有者を変更中：{0} / 約 {1} 項目",
  "nas.mv.rs.wait": "待機中",
  "nas.mv.rs.walking": "{0} / 約 {1}",
  "nas.mv.rs.done": "完了：{0} 項目、所有者 {1} 件・アクセス権 {2} 件を変更",
  "nas.mv.rs.redone": "中断後にロールバックしてやり直し：{0} 回",
  "nas.mv.msg.uid.kaname": "keelAuth ユーザー {0} は移行元で uid {1}、ここで uid {2} です：keelAuth のユーザーは番号を変えません。両方の keelNAS を同じ keelAuth に接続してください。",
  "nas.mv.msg.uid.kaid": "uid {0} は移行元で keelAuth ユーザー {1}、ここで {2} です：keelAuth のユーザーは番号を変えません。",
  "nas.mv.msg.gid.kaname": "keelAuth グループ {0} は移行元で gid {1}、ここで gid {2} です：keelAuth のグループは番号を変えません。両方の keelNAS を同じ keelAuth に接続してください。",
  "nas.mv.msg.gid.kaid": "gid {0} は移行元で keelAuth グループ {1}、ここで {2} です：keelAuth のグループは番号を変えません。",
  "nas.mv.msg.note.remap": "「完了」時にまず {0} 個のファイルシステムの所有者とアクセス権エントリをここの番号に変えます（共有の公開前。ファイルが多いと時間がかかります）。持ってきたスナップショットは移行元の番号のままです：「以前のバージョン」では元の所有者の番号が見えます。",
  "nas.mv.msg.remap.entries": "{0} の所有者変更：{1} 項目を変更できませんでした：{2}",
  "nas.mv.msg.remap.nosnap": "{0} の所有者変更が中断され、そのスナップショット {1} がありません：安全にやり直せません。",
  "nas.mv.msg.pick.badpath": "パス {0} が正しくありません：共有の最上位より下のフォルダーかファイルを選んでください。",
  "nas.mv.msg.pick.nothing": "何も選ばれていません。",
  "nas.mv.msg.pick.tree": "{0}：{1}",
  "nas.mv.msg.pick.unknown": "移行元のスナップショットに {0} がありません。",
  "nas.mv.msg.pick.counting": "相手の keelNAS がまだサイズを数えています：選んだフォルダーすべてにサイズが出てから開始してください。",
  "nas.mv.msg.pick.sharebad": "共有 {0}：{1}",
  "nas.mv.msg.pick.sharename": "共有名 {0} が正しくありません：英数字、- と _、先頭は英字、32 文字まで、末尾に $ を付けられます。",
  "nas.mv.msg.pick.nopool": "新しい共有のためのストレージ {0} がここにありません。",
  "nas.mv.msg.pick.dsexists": "データセット {0} はここに既にあります：共有に別の名前を付けてください。",
  "nas.mv.msg.pick.noowner": "所有者がここにいないファイルを受け取る、ここのユーザーを選んでください。",
  "nas.mv.msg.pick.ownerbad": "ここにユーザー {0} はいません。",
  "nas.mv.msg.pick.space": "容量が足りません：選択 {0}、5 % の余裕を含めて {1}、空き {2}、不足 {3}。",
  "nas.mv.msg.pick.over": "{0} は共有 {1} に既にあります：同じ名前のものは上書きされます。",
  "nas.mv.msg.pick.keep": "終了するまで、ここのこれらのフォルダーのファイルを変更しないでください：もう一度実行すると上書きまたは削除されます（先にここで取るスナップショットに残ります）。",
  "nas.mv.msg.pick.acl": "この keelNAS にいない人のアクセス権 {0} 件は持ってきませんでした：{1}",
  "nas.mv.msg.pick.notdeleted": "{0} を削除できませんでした：{1}",
  "nas.mv.msg.check.missing": "ここにない：{0}",
  "nas.mv.msg.check.type": "{0} はここでは {1}、移行元では {2}",
  "nas.mv.msg.check.size": "{0} はここで {1} バイト、移行元で {2} バイト"
 }
};
function t(k, ...a) {
  const s = (words[getLang()] || words.en)[k] ?? words.en[k];
  if (s === undefined) return keelT(k, ...a);
  return a.length ? s.replace(/\{(\d)\}/g, (_, i) => String(a[+i])) : s;
}

const fail = (e) => toast(e.message, 8000);
// NB: the API base of the keelNAS instance on screen (/v1/nas/nas1); keel forwards it to that
// instance's keelnasd (keelNAS docs/05 §7). Set when an instance is rendered.
let NB = "/v1/nas/nas1";
const names = (xs) => (xs && xs.length ? xs.join(", ") : "–");
const enc = encodeURIComponent;
const namePattern = "[a-z][a-z0-9_-]{0,31}";
// a share's name may have upper case and end in $ (a hidden share; keelNAS docs/12)
const sharePattern = "[A-Za-z][A-Za-z0-9_-]{0,31}\\$?";
// freeName: the first of base, base1, base2… (or base0, base1… with zero) that taken has not
const freeName = (base, taken, zero) => {
  const have = new Set((taken || []).map((x) => x.name));
  for (let i = zero ? 0 : 1; ; i++) { const n = i === 0 || (!zero && i === 1) ? (zero ? base + i : base) : base + i; if (!have.has(n)) return n; }
};
// tr: a translated text when there is one for the key, else the fallback (an alert code or a
// snapshot class that this page does not know yet).
const tr = (k, fb, ...a) => { const v = t(k, ...a); return v === k ? fb : v; };

// Head: a card's title with its "new" button on the right; info: the card's explanation behind
// an Info at the right edge (user 2026-10-06).
const Head = ({ title, label, onNew, info }) => html`<div class="row-head"><h3>${title}</h3>${info && html`<span class="spacer"></span>`}
  ${label && html`<button class="primary" onClick=${onNew}>${label}</button>`}${info && html`<${Info}>${info}<//>`}</div>`;

// Health: ONLINE in green, anything else as it is.
function Health({ h }) {
  return html`<span class=${"badge" + (h === "ONLINE" ? " ok" : "")}>${h === "ONLINE" ? t("nas.healthy") : h}</span>`;
}
// on_host: the storage is the host's virtual disks; protecting them is the host's business (it
// warns there), so neither "not protected" nor a Protect button here.
const Protected = ({ p }) => !p.protected && p.on_host ? html`<span class="badge">${t("nas.onhost")}</span>`
  : html`<span class=${"badge" + (p.protected ? " ok" : "")}>${p.protected ? t("nas.protected") : t("nas.unprotected")}</span>`;
const diskText = (d) => d.name + " · " + gib(d.size) + (d.model ? " · " + d.model : "") + (d.serial ? " · " + d.serial : "");

// Alerts: what keelnasd says is wrong right now (keelNAS docs/04 §9.5), by code.
function Alerts({ tick }) {
  const [as, setAs] = useState([]);
  const [pools, setPools] = useState([]);
  useEffect(() => {
    api("GET", NB + "/alerts").then((r) => setAs(r.alerts || [])).catch(() => setAs([]));
    api("GET", NB + "/storage").then((r) => setPools((r.storage || []).map((p) => p.name))).catch(() => setPools([]));
  }, [tick]);
  if (as.length === 0) return null;
  // a storage is "Storage 1" on this page, not its pool name
  const obj = (o) => (pools.indexOf(o) >= 0 ? t("nas.storagen", pools.indexOf(o) + 1) : o);
  return html`<div class="card"><h3>${t("nas.alerts")}</h3>
    ${as.map((a) => html`<p class=${a.level === "error" ? "error" : "warn"}>${tr("nas.alert." + a.code, a.text, obj(a.object))}</p>`)}</div>`;
}

// NewStorage: one disk, or two as a mirror.
function NewStorage({ free, onClose, onDone }) {
  const [pick, setPick] = useState({});
  const [protect, setProtect] = useState(true);
  const chosen = free.filter((d) => pick[d.name]).map((d) => d.name);
  const bad = chosen.length === 0 || chosen.length > 2 || (chosen.length === 2 && !protect);
  const make = async () => { await api("POST", NB + "/storage", { disks: chosen, protect: chosen.length === 2 && protect }); onDone(); };
  return html`<${FormDialog} title=${t("nas.newstorage")} submit=${t("nas.make")} disabled=${bad} onSubmit=${make} onClose=${onClose}>
    <p class="muted small">${t("nas.pickdisks")}</p>
    ${free.map((d) => html`<label class="check"><input type="checkbox" checked=${!!pick[d.name]} onChange=${(e) => setPick({ ...pick, [d.name]: e.target.checked })} /> ${diskText(d)}</label>`)}
    ${chosen.length === 2 && html`<label class="check"><input type="checkbox" checked=${protect} onChange=${(e) => setProtect(e.target.checked)} /> ${t("nas.mirror")}</label>`}
    ${chosen.length === 2 && !protect && html`<p class="warn small">${t("nas.twoneedmirror")}</p>`}
  <//>`;
}

// isFree: a disk storage may use. keelnasd says so in "free" (keelNAS docs/04 §4.1: no pool on
// it, imported or not, no partitions, no file system, zeros at its start); an older keelnasd has
// no "free" and only knows imported pools.
const isFree = (d) => (d.free === undefined ? !d.pool && !d.system : d.free);
// busyText: why keelNAS does not use a disk that is in none of its storages.
function busyText(d) {
  const c = d.content || "";
  if (d.pool_state === "not_imported") return t("nas.disk.foreign", d.pool);
  if (d.pool_state === "destroyed") return t("nas.disk.destroyed", d.pool);
  if (d.pool) return t("nas.disk.inpool", d.pool);
  if (c.startsWith("partitions ")) return t("nas.disk.parts", c.slice(11));
  if (c.startsWith("filesystem ")) return t("nas.disk.fs", c.slice(11));
  if (c === "data") return t("nas.disk.data");
  return t("nas.disk.unknown");
}

// ImportPool: take over a pool that is on the disks, with its data (keelNAS docs/04 §4.1).
function ImportPool({ pool, onClose, onDone }) {
  const [name, setName] = useState(pool.name_taken ? "" : pool.name);
  const [sure, setSure] = useState(false);
  const bad = (pool.other_host && !sure) || !name;
  const go = async () => {
    const r = await api("POST", NB + "/importable/" + enc(pool.id) + "/import", { name: name === pool.name ? "" : name, force: !!pool.other_host });
    if (r && r.warning) toast(r.warning, 10000);
    onDone();
  };
  const rec = !!pool.destroyed;
  return html`<${FormDialog} title=${t(rec ? "nas.imp.recovertitle" : "nas.imp.title", pool.name)} submit=${t(rec ? "nas.imp.recovergo" : "nas.imp.go")} disabled=${bad} onSubmit=${go} onClose=${onClose}>
    ${rec && html`<p class="warn small">${t("nas.imp.recovernote")}</p>`}
    <p>${t("nas.imp.note", "/pools/" + (name || pool.name))}</p>
    ${pool.state.replace(" (DESTROYED)", "") !== "ONLINE" && html`<p class="warn small">${pool.state}: ${pool.status} ${pool.action}</p>`}
    ${pool.name_taken && html`<p class="warn small">${t("nas.imp.taken", pool.name)}</p>`}
    ${(pool.name_taken || name !== pool.name) && html`<label>${t("nas.imp.name")}<input value=${name} pattern=${namePattern} onInput=${(e) => setName(e.target.value)} /></label>`}
    ${pool.other_host && html`<label class="check"><input type="checkbox" checked=${sure} onChange=${(e) => setSure(e.target.checked)} /> ${t("nas.imp.otherhost", pool.last_host || "?")}</label>`}
  <//>`;
}

// AddProtection: a second disk for a single-disk storage.
function AddProtection({ pool, label, free, onClose, onDone }) {
  const [disk, setDisk] = useState(free[0].name);
  const go = async () => { await api("POST", NB + "/storage/" + enc(pool.name) + "/protect", { disk }); onDone(); };
  return html`<${FormDialog} title=${t("nas.protecttitle", label)} submit=${t("nas.protectbtn")} onSubmit=${go} onClose=${onClose}>
    ${free.map((d) => html`<label class="check"><input type="radio" name="nasdisk" checked=${disk === d.name} onChange=${() => setDisk(d.name)} /> ${diskText(d)}</label>`)}
    <p class="warn small">${t("nas.protectnote")}</p>
  <//>`;
}

// ---- a storage's pool features (keelNAS docs/04 §17), ported from keelOS's storage page
// (storage.js Scrub, ScrubPlan, the attach and detach controls; scrubperf.js ScrubLive and
// ScrubHistory without the chart, which is not in the contract with keel) ----

// Help: a "?" that opens its explanation (keel's ui.js Help is Info with this mark)
const Help = ({ children }) => html`<${Info} mark="?" cls="help">${children}<//>`;
const p2 = (v) => String(v).padStart(2, "0");
// fmtDur: seconds as "2:43" or "1:02:43" (keel's scrubperf.js)
function fmtDur(s) {
  s = Math.max(0, Math.round(s || 0));
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), x = s % 60;
  return h ? `${h}:${p2(m)}:${p2(x)}` : `${m}:${p2(x)}`;
}
const fmtRate = (v) => (v ? gib(v) + "/s" : "–");
const utcHour = (h) => p2(h) + ":00 " + t("nas.scrub.utc");
const scanBusy = (sc) => !!sc && (sc.state === "running" || sc.state === "paused");

// ScanProgress: a running (or paused) scrub or resilver: bar, how much, speed, time left, and
// each disk's read rate when the watch has samples (GET …/scrub/perf live.devs)
function ScanProgress({ sc, devs }) {
  const head = sc.state === "paused" ? t("scrub.paused") : t("scrub.running." + (sc.kind || "scrub"));
  const left = sc.state === "running" && sc.eta_s >= 0 ? t("nas.scrub.left", fmtDur(sc.eta_s)) : sc.state === "running" ? t("scrub.noeta") : "";
  const top = Math.max(1, ...(devs || []).map((d) => Math.max(d.now, d.avg)));
  return html`<div class="scrub-live">
    <div class="small"><b>${head}</b> · ${(sc.pct || 0).toFixed(1)}% · ${t("scrub.ofbytes", gib(sc.issued), gib(sc.total))} · ${fmtRate(sc.rate)}${left ? " · " + left : ""}</div>
    <${Bar} pct=${sc.pct || 0} />
    ${devs && devs.length > 0 && html`<table class="data plain small scrub-devs"><tbody>${devs.map((d) => html`<tr>
      <td class="mono">${d.name}</td><td class="scrub-devbar"><${Bar} pct=${(100 * d.now) / top} /></td><td class="num">${t("scrub.devnow", fmtRate(d.now), fmtRate(d.avg))}</td></tr>`)}</tbody></table>`}
  </div>`;
}

const runResult = (r) => (r.superseded ? t("nas.scrub.superseded") : r.canceled ? t("scrub.canceled") : r.errors ? t("scrub.found", r.errors, gib(r.repaired)) : r.repaired ? t("scrub.fixed", gib(r.repaired)) : t("scrub.clean"));

// Scrub: the storage's check: the plan and the next one, now / stop, the running one or the
// last ones (keel's Scrub and ScrubHistory)
function Scrub({ pool, sc, admin, tick, onChange }) {
  const [st, setSt] = useState(null);
  const [perf, setPerf] = useState(null);
  const [edit, setEdit] = useState(false);
  const [hist, setHist] = useState(false);
  const base = NB + "/storage/" + enc(pool) + "/scrub";
  useEffect(() => {
    api("GET", base).then(setSt).catch(() => setSt(null)); // an older keelnasd: no plan, no buttons
    api("GET", base + "/perf").then(setPerf).catch(() => setPerf(null));
  }, [tick, pool]);
  if (!st) return null;
  const go = async (what) => {
    try { await api("POST", base + "/" + what); onChange(); } catch (e) { fail(e); }
  };
  const s = st.schedule || {};
  const plan = s.every === "off" ? t("scrub.off") : s.every === "auto" ? t("nas.scrub.auto", utcHour(s.hour))
    : t(s.every === "week" ? "scrub.weekly" : "scrub.monthly", t("scrub.wd." + s.weekday), utcHour(s.hour));
  const runs = (perf && perf.runs) || [];
  const done = runs.filter((r) => !r.canceled && !r.superseded);
  const last = done[done.length - 1];
  const scan = sc || st.scan || {};
  return html`<div class="pool-scrub">
    <div class="row-head"><b class="small">${t("scrub.title")}</b>
      <span class="small muted">${plan}${s.once ? " · " + t("scrub.once", fmtTime(s.once)) : ""}${st.next ? " · " + t("scrub.next", fmtTime(st.next)) : ""}</span>
      <span class="spacer"></span>
      ${admin && html`<span>${scanBusy(scan) && scan.kind === "scrub"
        ? html`<button class="btn" onClick=${() => go("stop")}>${t("scrub.stop")}</button>`
        : html`<button class="btn" disabled=${scanBusy(scan)} onClick=${() => go("start")}>${t("scrub.now")}</button>`}
        <button class="btn" onClick=${() => setEdit(true)}>${t("scrub.plan")}…</button></span>`}
      <${Help}><p>${t("nas.scrub.note")}</p>${!last && html`<p>${t("scrub.nohist")}</p>`}<//></div>
    ${scanBusy(scan) && scan.kind === "scrub" ? html`<${ScanProgress} sc=${scan} devs=${perf && perf.live && perf.live.devs} />`
      : last ? html`<div class="small"><span class="muted">${t("scrub.lastat", fmtTime(last.end))}:</span> ${last.bytes && last.avg
          ? t("scrub.lastsum", gib(last.bytes), fmtDur(last.seconds), fmtRate(last.avg), fmtRate(last.peak))
          : t("nas.scrub.nobytes", fmtDur(last.seconds))} · <span class=${last.errors ? "error" : ""}>${runResult(last)}</span>
          ${runs.length > 1 && html` <button type="button" class="ghost small" onClick=${() => setHist(!hist)}>${t("scrub.history")} (${runs.length}) ${hist ? "▴" : "▾"}</button>`}</div>`
      : scan.kind === "scrub" && scan.state === "finished" ? html`<div class="small muted">${t("scrub.lastat", fmtTime(scan.end))}: ${fmtDur(scan.seconds)} · ${scan.errors ? t("scrub.found", scan.errors, gib(scan.repaired)) : t("scrub.clean")}</div>`
      : html`<div class="small muted">${t("nas.scrub.lastnone")}</div>`}
    ${hist && html`<div class="table-wrap"><table class="data plain small">
      <thead><tr><th>${t("scrub.col.when")}</th><th>${t("scrub.col.took")}</th><th>${t("scrub.col.size")}</th><th>${t("scrub.col.avg")}</th><th>${t("scrub.col.peak")}</th><th>${t("scrub.col.result")}</th></tr></thead>
      <tbody>${[...runs].reverse().map((r) => html`<tr><td>${fmtTime(r.end)}${r.kind === "resilver" ? " · resilver" : ""}</td>
        <td>${fmtDur(r.seconds)}</td><td>${r.bytes ? gib(r.bytes) : "–"}</td><td>${fmtRate(r.avg)}</td><td>${fmtRate(r.peak)}</td>
        <td class=${r.errors ? "error" : ""}>${runResult(r)}</td></tr>`)}</tbody></table></div>`}
    ${edit && html`<${ScrubPlan} base=${base} s=${s} onClose=${() => { setEdit(false); onChange(); }} />`}
  </div>`;
}

// ScrubPlan: auto (keelNAS's 30-day rule), weekly, monthly or off at an hour (UTC), and once.
// datetime-local is read as UTC too (keelNAS's clock), so what is typed is what keelnasd keeps.
function ScrubPlan({ base, s, onClose }) {
  const [every, setEvery] = useState(s.every || "auto");
  const [wd, setWd] = useState(s.weekday || 0);
  const [hour, setHour] = useState(s.hour === undefined ? 3 : s.hour);
  const [once, setOnce] = useState(s.once ? s.once.slice(0, 16) : "");
  const save = async () => {
    const body = { every, weekday: Number(wd), hour: Number(hour) };
    if (once) {
      const d = new Date(once + ":00Z");
      if (isNaN(d) || d <= new Date()) throw new Error(t("scrub.past"));
      body.once = d.toISOString();
    }
    await api("PUT", base, body);
  };
  return html`<${FormDialog} title=${t("scrub.plantitle")} submit=${t("scrub.save")} onSubmit=${save} onClose=${onClose}>
    <label>${t("scrub.every")}<select value=${every} onChange=${(e) => setEvery(e.target.value)}>
      ${["auto", "month", "week", "off"].map((k) => html`<option value=${k}>${t("scrub.every." + k)}</option>`)}</select></label>
    ${(every === "month" || every === "week") && html`<label>${t(every === "month" ? "scrub.wdmonth" : "scrub.wdweek")}<select value=${wd} onChange=${(e) => setWd(e.target.value)}>
      ${[1, 2, 3, 4, 5, 6, 0].map((d) => html`<option value=${d}>${t("scrub.wd." + d)}</option>`)}</select></label>`}
    ${every !== "off" && html`<label>${t("scrub.hour")} (${t("nas.scrub.utc")})<select value=${hour} onChange=${(e) => setHour(e.target.value)}>
      ${Array.from({ length: 24 }, (_, h) => html`<option value=${h}>${p2(h)}:00</option>`)}</select></label>`}
    <label>${t("scrub.oncelabel")} (${t("nas.scrub.utc")})<input type="datetime-local" value=${once} onInput=${(e) => setOnce(e.target.value)} /></label>
    <p class="muted small">${t("nas.scrub.note")}</p>
  <//>`;
}

// AttachDisk: one more copy for a single disk or a mirror (POST …/attach); disks smaller than
// the storage's smallest disk are greyed (keelnasd refuses them too).
function AttachDisk({ pool, label, free, onClose, onDone }) {
  const need = Math.min(...(pool.disks || []).filter((d) => !d.missing && d.size > 0).map((d) => d.size));
  const fits = (d) => !isFinite(need) || d.size >= need;
  const [disk, setDisk] = useState((free.find(fits) || {}).name || "");
  const go = async () => { await api("POST", NB + "/storage/" + enc(pool.name) + "/attach", { disk }); onDone(); };
  return html`<${FormDialog} title=${t("nas.attach.title", label)} submit=${t("pool.attach")} disabled=${!disk} onSubmit=${go} onClose=${onClose}>
    ${free.map((d) => html`<label class="check"><input type="radio" name="nasdisk" disabled=${!fits(d)} checked=${disk === d.name} onChange=${() => setDisk(d.name)} /> ${diskText(d)}${fits(d) ? "" : " · " + t("pool.attach.small", gib(need))}</label>`)}
    <p class="muted small">${t("nas.attach.hint")}</p>
  <//>`;
}

// ReplaceDisk: a new disk takes the place of a member (POST …/replace {old: its guid})
function ReplaceDisk({ pool, dev, free, onClose, onDone }) {
  const sibs = (pool.disks || []).filter((d) => d.vdev === dev.vdev && d.guid !== dev.guid && !d.missing && d.size > 0).map((d) => d.size);
  const need = sibs.length ? Math.min(...sibs) : dev.size || 0;
  const fits = (d) => !need || d.size >= need;
  const [disk, setDisk] = useState((free.find(fits) || {}).name || "");
  const name = dev.missing ? t("nas.replace.missing", dev.name, dev.was) : dev.name;
  const go = async () => { await api("POST", NB + "/storage/" + enc(pool.name) + "/replace", { old: dev.guid, disk }); onDone(); };
  return html`<${FormDialog} title=${t("nas.replace.title", name)} submit=${t("nas.replace")} disabled=${!disk} onSubmit=${go} onClose=${onClose}>
    ${free.map((d) => html`<label class="check"><input type="radio" name="nasdisk" disabled=${!fits(d)} checked=${disk === d.name} onChange=${() => setDisk(d.name)} /> ${diskText(d)}${fits(d) ? "" : " · " + t("pool.attach.small", gib(need))}</label>`)}
    <p class="muted small">${t("nas.replace.hint", name)}</p>
  <//>`;
}

// ConfirmName: export or delete a storage, confirmed with its name
function ConfirmName({ title, note, want, submit, onGo, onClose }) {
  const [v, setV] = useState("");
  return html`<${FormDialog} title=${title} submit=${submit} danger=${true} disabled=${v !== want} onSubmit=${onGo} onClose=${onClose}>
    <p>${note}</p>
    <label>${t("nas.confirmname", want)}<input value=${v} onInput=${(e) => setV(e.target.value)} autocomplete="off" /></label>
  <//>`;
}

// LabelClear: a disk with the label of a pool that is not imported (POST /v1/disks/{d}/labelclear)
function LabelClear({ d, onClose, onDone }) {
  const want = !d.pool || d.pool === "(zfs)" ? d.name : d.pool;
  const [v, setV] = useState("");
  const go = async () => { await api("POST", NB + "/disks/" + enc(d.name) + "/labelclear", { confirm: v }); onDone(); };
  return html`<${FormDialog} title=${t("nas.labelclear.title", d.name)} submit=${t("nas.labelclear")} danger=${true} disabled=${v !== want} onSubmit=${go} onClose=${onClose}>
    <p>${t("nas.labelclear.note", d.name, d.pool)}</p>
    <label>${t("nas.labelclear.confirm", want)}<input value=${v} onInput=${(e) => setV(e.target.value)} autocomplete="off" /></label>
  <//>`;
}

// Devices: a storage's disks with their state and the per-disk actions
function Devices({ p, admin, free, failing, onAct }) {
  const ds = p.disks || [];
  const mirrorOf = (d) => (p.vdevs || []).some((v) => v.name === d.vdev && v.type === "mirror");
  const working = (d) => !d.missing && ["ONLINE", "DEGRADED"].includes(d.state);
  const canDetach = (d) => mirrorOf(d) && ds.filter((x) => x.vdev === d.vdev).length > 1 && (!working(d) || ds.filter((x) => x.vdev === d.vdev && working(x)).length > 1);
  return html`<table class="data plain small"><thead><tr><th>${t("nas.dev.disk")}</th><th>${t("nas.dev.state")}</th><th>${t("nas.dev.size")}</th>
      <th class="num">${admin && html`<${Help}>${t("nas.devhelp")}<//>`}</th></tr></thead>
    <tbody>${ds.map((d) => html`<tr>
      <td class="mono">${d.missing ? html`<span title=${t("pool.missing.tip", d.name)}>${d.was} <span class="error">(${t("pool.missing")})</span></span>` : d.name}${mirrorOf(d) ? html` <span class="muted">${d.vdev}</span>` : ""}${failing(d.name) ? html` <span class="error">${t("nas.smartbad")}</span>` : null}</td>
      <td class=${d.state === "ONLINE" ? "" : "error"}>${d.state}</td><td>${d.size ? gib(d.size) : "–"}</td>
      <td class="num">${admin && html`${canDetach(d) && html`<button class="btn" title=${t("pool.detach.tip")} onClick=${() => onAct("detach", d)}>${t("pool.detach")}</button>`}
        ${free.length > 0 && !scanBusy(p.scan) && html` <button class="btn" onClick=${() => onAct("replace", d)}>${t("nas.replace")}…</button>`}`}</td></tr>`)}</tbody></table>`;
}

function Storage({ admin, onChange }) {
  const [st, setSt] = useState(null);
  const [disks, setDisks] = useState([]);
  const [imp, setImp] = useState([]); // pools on the disks that are not imported
  const [trees, setTrees] = useState({}); // pool -> its datasets; null: an older keelnasd without them
  const [users, setUsers] = useState([]);
  const [jobs, setJobs] = useState([]); // owner changes (keelnasd's background jobs)
  // {kind: "new"} | {kind: "protect", pool, label} | {kind: "import", pool} | {kind: "share" | "props" | "browse" | "newds", pool, ds}
  const [dlg, setDlg] = useState(null);
  const load = () => Promise.all([api("GET", NB + "/storage"), api("GET", NB + "/disks"),
    api("GET", NB + "/importable").catch(() => ({ pools: [] })), // an older keelnasd has no importable
    api("GET", NB + "/users").catch(() => ({}))])
    .then(async ([s, d, i, u]) => {
      const ps = s.storage || [];
      // the dataset tree of each storage (keelNAS docs/06); an older keelnasd has none: the page stays as it was
      const ts = await Promise.all(ps.map((p) => api("GET", dsPath(p.name)).then((r) => r.datasets || []).catch(() => null)));
      const js = await api("GET", NB + "/jobs").then((r) => (r.jobs || []).filter((j) => j.kind !== "move" && j.kind !== "sizes")).catch(() => []);
      setTrees(Object.fromEntries(ps.map((p, k) => [p.name, ts[k]])));
      setJobs(js);
      setSt(ps); setDisks(d.disks || []); setImp(i.pools || []); setUsers(accessList(u));
    }).catch(fail);
  useEffect(() => { load(); }, []);
  // an owner change runs: look again every few seconds for its progress
  const running = Object.values(trees).some((tr) => (tr || []).some((d) => d.job));
  // a scrub or resilver runs: its progress every few seconds too
  const scanning = (st || []).some((p) => scanBusy(p.scan));
  const [tick, setTick] = useState(0);
  useEffect(() => {
    if (!running && !scanning) return undefined;
    const h = setTimeout(() => { load(); setTick((x) => x + 1); }, running ? 2000 : 4000);
    return () => clearTimeout(h);
  }, [trees, st]);
  if (!st) return html`<${Spinner} />`;
  const free = disks.filter(isFree);
  const inStorage = new Set(st.flatMap((p) => (p.disks || []).map((d) => d.name)));
  const busy = disks.filter((d) => !isFree(d) && !d.system && !inStorage.has(d.name));
  const failing = (n) => disks.some((d) => d.name === n && d.smart === "failing");
  const done = () => { load(); setTick((x) => x + 1); onChange(); };
  const detach = async (p, label, d) => {
    if (!await ask(t("nas.detachq", d.missing ? d.was : d.name, label))) return;
    try { await api("POST", NB + "/storage/" + enc(p.name) + "/detach", { disk: d.guid }); toast(t("pool.detached", d.missing ? d.was : d.name)); } catch (e) { fail(e); }
    done();
  };
  const expand = async (p, label) => {
    if (!await ask(t("nas.expandq", label))) return;
    try { const r = await api("POST", NB + "/storage/" + enc(p.name) + "/expand"); toast(t("nas.expanded", label, gib(r.storage && r.storage.size))); } catch (e) { fail(e); }
    done();
  };
  const setAuto = async (pool, ds, on) => {
    try { await api("PUT", dsPath(pool, ds.name) + "/auto-snapshot", { on }); toast(t(on ? "nas.ds.autoon" : "nas.ds.autooff", ds.name)); } catch (e) { fail(e); }
    load();
  };
  const delDs = async (pool, ds) => {
    if (!await ask(t("nas.ds.delq", ds.name))) return;
    try { await api("DELETE", dsPath(pool, ds.name)); done(); } catch (e) { fail(e); }
  };
  return html`<div class="card"><${Head} title=${t("nas.storage")} label=${admin && free.length > 0 && t("nas.newstorage")} onNew=${() => setDlg({ kind: "new" })} />
    ${st.length === 0 && html`<p class="muted">${t("nas.nostorage")}${free.length === 0 ? " " + t("nas.nodisks") : ""}</p>`}
    ${st.map((p, i) => html`<div class="stack" style="margin-bottom:14px">
      <div><b>${t("nas.storagen", i + 1)}</b> <${Health} h=${p.health} /> <${Protected} p=${p} />
        <span class="muted small"> ${gib(p.used)} / ${gib(p.size)}</span>
        <span class="muted small"> · ${p.name}</span>
        ${admin && html`<span class="actions-inline">
          ${!p.protected && !p.on_host && (p.disks || []).length === 1 && free.length > 0 ? html` <button class="btn" onClick=${() => setDlg({ kind: "protect", pool: p, label: t("nas.storagen", i + 1) })}>${t("nas.protectbtn")}</button>`
            : p.vdevs && p.vdevs.length === 1 && p.vdevs[0].type === "mirror" && free.length > 0 && html` <button class="btn" title=${t("pool.attach.tip")} onClick=${() => setDlg({ kind: "attach", pool: p, label: t("nas.storagen", i + 1) })}>${t("pool.attach")}…</button>`}
          ${p.vdevs && html` <button class="btn" onClick=${() => setDlg({ kind: "export", pool: p, label: t("nas.storagen", i + 1) })}>${t("nas.export")}…</button>
            <button class="btn danger" onClick=${() => setDlg({ kind: "delete", pool: p, label: t("nas.storagen", i + 1) })}>${t("nas.delete")}…</button>`}</span>`}</div>
      <${Bar} pct=${p.size ? (100 * p.used) / p.size : 0} />
      ${p.vdevs ? html`<${Devices} p=${p} admin=${admin} free=${free} failing=${failing}
          onAct=${(kind, d) => (kind === "detach" ? detach(p, t("nas.storagen", i + 1), d) : setDlg({ kind: "replace", pool: p, dev: d }))} />`
        : html`<div class="small muted">${(p.disks || []).map((d, j) => html`${j ? ", " : ""}${d.name}${d.state !== "ONLINE" ? " (" + d.state + ")" : ""}${failing(d.name) ? html` <span class="error">${t("nas.smartbad")}</span>` : null}`)}</div>`}
      ${scanBusy(p.scan) && p.scan.kind === "resilver" && html`<${ScanProgress} sc=${p.scan} />`}
      ${p.expand > 0 && html`<div class="small warn">${t("nas.expand.note", gib(p.expand))}${admin && html` <button class="btn" onClick=${() => expand(p, t("nas.storagen", i + 1))}>${t("pool.expand")}…</button>`}</div>`}
      ${p.vdevs && p.health !== "MISSING" && html`<${Scrub} pool=${p.name} sc=${p.scan} admin=${admin} tick=${tick} onChange=${done} />`}
      ${trees[p.name] && html`<${DatasetTree} pool=${p.name} label=${t("nas.storagen", i + 1)} tree=${trees[p.name]} jobs=${jobs} admin=${admin}
        onAct=${(kind, ds, on) => (kind === "del" ? delDs(p.name, ds) : kind === "auto" ? setAuto(p.name, ds, on) : setDlg({ kind, pool: p.name, ds, tree: trees[p.name] }))} />`}
    </div>`)}
    ${st.length > 0 && admin && html`<div class="actions"><button class="btn" onClick=${() => setDlg({ kind: "keep" })}>${t("nas.keep")}…</button></div>`}
    ${imp.length > 0 && html`<h3>${t("nas.imp.found")}</h3>
      <p class="muted small">${t("nas.imp.what")}</p>
      ${imp.map((p) => html`<div class="stack" style="margin-bottom:14px">
        <div><b>${p.name}</b> <span class=${"badge" + (p.state.replace(" (DESTROYED)", "") === "ONLINE" ? " ok" : "")}>${p.state.replace(" (DESTROYED)", "")}</span>${p.destroyed ? html` <span class="badge">${t("nas.imp.destroyed")}</span>` : null}
          <span class="muted small"> ${p.layout} · ${t("nas.imp.disks", (p.disks || []).length)} · ${gib(p.size)} ${t("nas.imp.raw")}</span>
          ${p.other_host && html` <span class="warn small">${t("nas.imp.lastby", p.last_host || "?")}</span>`}
          ${admin && html` <button class="btn" onClick=${() => setDlg({ kind: "import", pool: p })}>${t(p.destroyed ? "nas.imp.recover" : "nas.imp.btn")}</button>`}</div>
        <div class="small muted">${(p.disks || []).map((d, j) => html`${j ? ", " : ""}${d.name || d.device}${d.state !== "ONLINE" ? " (" + d.state + ")" : ""}`)}</div>
      </div>`)}`}
    ${busy.length > 0 && html`<h3>${t("nas.disk.busy")}</h3>
      ${busy.map((d) => html`<div class="small">${diskText(d)} — <span class="muted">${busyText(d)}</span>
        ${admin && (d.pool_state === "not_imported" || d.pool_state === "destroyed") && html` <button class="btn" onClick=${() => setDlg({ kind: "labelclear", disk: d })}>${t("nas.labelclear")}…</button>`}</div>`)}`}
    ${dlg && dlg.kind === "new" && html`<${NewStorage} free=${free} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${dlg && dlg.kind === "import" && html`<${ImportPool} pool=${dlg.pool} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${dlg && dlg.kind === "protect" && html`<${AddProtection} pool=${dlg.pool} label=${dlg.label} free=${free} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${dlg && dlg.kind === "attach" && html`<${AttachDisk} pool=${dlg.pool} label=${dlg.label} free=${free} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${dlg && dlg.kind === "replace" && html`<${ReplaceDisk} pool=${dlg.pool} dev=${dlg.dev} free=${free} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${dlg && dlg.kind === "labelclear" && html`<${LabelClear} d=${dlg.disk} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${dlg && dlg.kind === "export" && html`<${ConfirmName} title=${t("nas.export.title", dlg.label)} note=${t("nas.export.note")} want=${dlg.pool.name} submit=${t("nas.export")}
      onGo=${async () => { await api("POST", NB + "/storage/" + enc(dlg.pool.name) + "/export", { confirm: dlg.pool.name }); done(); }} onClose=${() => setDlg(null)} />`}
    ${dlg && dlg.kind === "delete" && html`<${ConfirmName} title=${t("nas.delete.title", dlg.label)} note=${t("nas.delete.note")} want=${dlg.pool.name} submit=${t("nas.delete")}
      onGo=${async () => { await api("DELETE", NB + "/storage/" + enc(dlg.pool.name) + "?confirm=" + enc(dlg.pool.name)); done(); }} onClose=${() => setDlg(null)} />`}
    ${dlg && dlg.kind === "share" && html`<${ShareForm} dataset=${dlg.ds} shares=${sharesOf(dlg.tree)} users=${users} pools=${[]} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${dlg && dlg.kind === "props" && html`<${ShareForm} share=${dlg.ds.share} users=${users} pools=${[]} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${dlg && dlg.kind === "newds" && html`<${NewDataset} pool=${dlg.pool} parent=${dlg.ds} tree=${dlg.tree} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${dlg && dlg.kind === "browse" && html`<${Browse} pool=${dlg.pool} ds=${dlg.ds} onClose=${() => setDlg(null)} />`}
    ${dlg && dlg.kind === "keep" && html`<${Keep} onClose=${() => setDlg(null)} />`}
    ${dlg && dlg.kind === "chown" && html`<${ChangeOwner} pool=${dlg.pool} ds=${dlg.ds} users=${users} onClose=${() => setDlg(null)} onDone=${done} />`}
  </div>`;
}

// ---- datasets (keelNAS docs/06): every ZFS file system of a storage, any of them can be
// shared; only those keelNAS made can be deleted; a read-only look at the files ----

// dsPath: the API path of a storage's datasets, or of one (its whole name in one segment)
const dsPath = (pool, name) => NB + "/storage/" + enc(pool) + "/datasets" + (name ? "/" + enc(name) : "");
const lastSeg = (n) => n.slice(n.lastIndexOf("/") + 1);
const depth = (n) => n.split("/").length - 1;
const sharesOf = (tree) => (tree || []).filter((d) => d.share).map((d) => d.share);

// ownerText: who owns a dataset's folder: its keelNAS user, root, or the bare uid.
const ownerText = (o) => (!o ? "" : o.user || (o.uid === 0 ? "root" : "uid " + o.uid));
// jobText: an owner change in words (running: how far; failed: why).
const jobText = (j) => { const k = j.kind === "acl" ? "nas.acl.job" : "nas.ds.job";
  return j.state === "counting" ? t(k + "count") : j.state === "running" ? t(k + "run", j.files, j.total) : j.state === "failed" ? t(k + "failed", j.error) : ""; };

// DatasetTree: a storage's datasets as an indented list (the name below its parent). A dataset
// keelNAS did not make is shared only once its files belong to a keelNAS user ("change owner").
function DatasetTree({ label, tree, jobs, admin, onAct }) {
  // the last owner change of each dataset, to say when it failed
  const last = {};
  for (const j of jobs || []) last[j.dataset] = j;
  // a keelnasd before 2026-10-08 has no per-dataset auto snapshots: no column
  const auto = tree.some((d) => "auto_snapshot" in d);
  return html`<div class="table-wrap tall"><table class="data plain ds-tree">
    <thead><tr><th>${t("nas.ds.dataset")}</th><th>${t("nas.used")}</th><th>${t("nas.ds.ownercol")}</th><th>${t("nas.share")}</th>
      ${auto && html`<th title=${t("nas.ds.autohint")}>${t("nas.ds.auto")}</th>`}<th></th></tr></thead>
    <tbody>${tree.map((d) => {
      const root = depth(d.name) === 0;
      const j = d.job || (last[d.name] && last[d.name].state === "failed" ? last[d.name] : null);
      return html`<tr>
      <td class="ds-name" style=${"padding-left:" + (8 + 18 * depth(d.name)) + "px"} title=${d.name + (d.mountpoint ? " · " + d.mountpoint : "")}>${root ? label : lastSeg(d.name)}${!d.mounted ? html` <span class="muted small">${t("nas.ds.notmounted")}</span>` : null}</td>
      <td class="ds-used">${gib(d.used)}</td>
      <td class="ds-owner" data-label=${t("nas.ds.ownercol")}>${ownerText(d.owner)}${j && html`<div class=${"small " + (j.state === "failed" ? "error" : "muted")}>${jobText(j)}</div>`}</td>
      <td class=${"ds-share" + (d.share ? "" : " none")}>${d.share ? t("nas.ds.sharedas", d.share.name) : null}</td>
      ${auto && html`<td class="ds-auto" data-label=${t("nas.ds.auto")} title=${t("nas.ds.autohint")}>${admin
        ? html`<input type="checkbox" aria-label=${t("nas.ds.auto")} checked=${!!d.auto_snapshot} onChange=${(e) => onAct("auto", d, e.target.checked)} />`
        : d.auto_snapshot ? "✓" : "–"}</td>`}
      <td class="ds-acts">${admin && d.share && html`<button class="btn" onClick=${() => onAct("props", d)}>${t("nas.ds.props")}</button>${" "}`}
        ${admin && !d.share && d.mounted && html`<button class="btn" disabled=${!d.shareable || !!d.job} title=${d.shareable ? "" : t("nas.ds.needowner")} onClick=${() => onAct("share", d)}>${t("nas.ds.share")}</button>${" "}`}
        ${d.mounted && html`<button class="btn" onClick=${() => onAct("browse", d)}>${t("nas.ds.browse")}</button>${" "}`}
        ${admin && d.mounted && !root && html`<button class="btn" disabled=${!!d.job} onClick=${() => onAct("chown", d)}>${t("nas.ds.chown")}</button>${" "}`}
        ${admin && html`<button class="btn" onClick=${() => onAct("newds", d)}>${t("nas.ds.new")}</button>${" "}`}
        ${admin && d.ours && !d.share && html`<button class="btn danger" onClick=${() => onAct("del", d)}>${t("nas.delete")}</button>`}</td></tr>`;
    })}</tbody></table></div>`;
}

// ChangeOwner: give every file of a dataset to one keelNAS user (keelnasd's background job:
// user:keelnas, folders 2770, files 0660, as on a dataset keelNAS makes).
function ChangeOwner({ pool, ds, users, onClose, onDone }) {
  const people = users.filter((u) => !u.name.startsWith("@"));
  const [user, setUser] = useState(ds.owner && ds.owner.user ? ds.owner.user : (people[0] || {}).name || "");
  const go = async () => { await api("POST", dsPath(pool, ds.name) + "/owner", { user }); onDone(); };
  return html`<${FormDialog} title=${t("nas.ds.chowntitle", ds.name)} submit=${t("nas.ds.chowngo")} disabled=${!user} onSubmit=${go} onClose=${onClose}>
    <p class="muted small">${t("nas.ds.ownernowis", ownerText(ds.owner))}</p>
    <label>${t("nas.ds.chownuser")}<select value=${user} onChange=${(e) => setUser(e.target.value)}>
      ${people.map((u) => html`<option value=${u.name}>${u.label || u.name}</option>`)}</select></label>
    <p class="warn small">${t("nas.ds.chownnote")}</p>
  <//>`;
}

// NewDataset: a dataset below parent (not shared yet).
function NewDataset({ pool, parent, tree, onClose, onDone }) {
  const [name, setName] = useState(() => freeName("data", (tree || []).filter((d) => d.name.startsWith(parent.name + "/")).map((d) => ({ name: lastSeg(d.name) })), false));
  const make = async () => { await api("POST", dsPath(pool), { parent: parent.name, name: name.trim() }); onDone(); };
  return html`<${FormDialog} title=${t("nas.ds.newin", parent.name)} submit=${t("nas.ds.make")} onSubmit=${make} onClose=${onClose}>
    <label>${t("nas.sharename")}<input type="text" required pattern=${namePattern} title=${t("nas.namehint")} value=${name} onInput=${(e) => setName(e.target.value)} /><span class="muted small">${t("nas.namehint")}</span></label>
  <//>`;
}

// Browse: a read-only look into a dataset: a path bar and the entries of one directory.
function Browse({ pool, ds, onClose }) {
  const [path, setPath] = useState("");
  const [r, setR] = useState(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    setR(null); setErr("");
    api("GET", dsPath(pool, ds.name) + "/files?path=" + enc(path)).then(setR).catch((e) => setErr(e.message));
  }, [path]);
  const segs = path ? path.split("/") : [];
  const go = (k) => setPath(segs.slice(0, k).join("/"));
  const into = (e) => setPath(path ? path + "/" + e.name : e.name);
  return html`<${Dialog} title=${t("nas.ds.browsetitle", ds.name)} wide=${true} onClose=${onClose}><div class="stack">
    <div class="mono small"><button type="button" class="linklike" onClick=${() => go(0)}>${ds.mountpoint || ds.name}</button>${segs.map((x, k) => html` / ${k === segs.length - 1 ? x : html`<button type="button" class="linklike" onClick=${() => go(k + 1)}>${x}</button>`}`)}</div>
    ${err && html`<p class="error small">${err}</p>`}
    ${!r && !err && html`<${Spinner} small=${true} />`}
    ${r && (r.entries || []).length === 0 && html`<p class="muted small">${t("nas.ds.empty")}</p>`}
    ${r && (r.entries || []).length > 0 && html`<div class="table-wrap tall"><table class="data plain">
      <thead><tr><th>${t("nas.ds.name")}</th><th>${t("nas.size")}</th><th>${t("nas.ds.modified")}</th></tr></thead>
      <tbody>${r.entries.map((e) => html`<tr>
        <td>${e.dir ? html`<button type="button" class="linklike" onClick=${() => into(e)}>${e.name}/</button>` : e.name}${e.link ? html` <span class="muted small">${t("nas.ds.link")}</span>` : null}</td>
        <td>${e.dir ? "" : bytes(e.size)}</td><td>${fmtTime(e.mtime)}</td></tr>`)}</tbody></table></div>`}
    ${r && r.truncated && html`<p class="muted small">${t("nas.ds.trunc", (r.entries || []).length)}</p>`}
    <p class="muted small">${t("nas.ds.readonly")}</p></div><//>`;
}

// bytes: a file size in B, KiB, MiB …
const bytes = (n) => {
  const u = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  for (n = n || 0; n >= 1024 && i < u.length - 1; i++) n /= 1024;
  return (i ? n.toFixed(1) : String(n)) + " " + u[i];
};

// Access: who may use a share or folder, laid out like Windows' security tab: the list of
// users and groups that have access, each with its permission and a × to remove it, and below
// it one picker for users and one for groups (user 2026-11-26). onChange gets an updater
// (a => new value), so changes that come quickly one after another all count. users: {name,
// label}: local users, keelAuth's users and its groups ("@office"), from accessList.
// manager: a share's list also offers "manager" (keelNAS docs/07); a folder's does not.
// Someone added gets read and write: a share is made to be written to.
function Access({ users, value, onChange, manager }) {
  const byName = Object.fromEntries(users.map((u) => [u.name, u]));
  const isGroup = (n) => n.startsWith("@");
  const have = Object.keys(value).filter((n) => value[n]);
  // groups first, then people, each in the order of users; names that no longer exist last
  const order = new Map(users.map((u, i) => [u.name, i]));
  have.sort((a, b) => (order.has(a) ? order.get(a) : 1e9) - (order.has(b) ? order.get(b) : 1e9) || a.localeCompare(b));
  const label = (n) => (byName[n] ? byName[n].label || n : t("nas.acc.gone", isGroup(n) ? n.slice(1) : n));
  const set = (n, v) => onChange((a) => ({ ...a, [n]: v }));
  const left = users.filter((u) => !value[u.name]);
  const picker = (list, title) => list.length > 0 && html`<select value="" onChange=${(e) => { const n = e.target.value; e.target.value = ""; if (n) set(n, "rw"); }}>
      <option value="">${title}</option>${list.map((u) => html`<option value=${u.name}>${u.label || u.name}</option>`)}</select>`;
  return html`<div style="display:flex;flex-direction:column;gap:8px">
    <b class="small">${t("nas.acc.who")}</b>
    ${have.length === 0 ? html`<p class="muted small">${t("nas.acc.none")}</p>` : html`<div class="table-wrap"><table class="data plain"><tbody>
      ${have.map((n) => html`<tr>
        <td style="vertical-align:middle" class=${byName[n] ? "" : "muted"}>${label(n)}</td>
        <td style="width:1%;white-space:nowrap;vertical-align:middle"><select value=${value[n]} onChange=${(e) => set(n, e.target.value)}>
          <option value="rw">${t("nas.rw")}</option><option value="ro">${t("nas.ro")}</option>
          ${manager && html`<option value="mg">${t("nas.manager")}</option>`}</select></td>
        <td style="width:1%;vertical-align:middle"><button type="button" class="btn small" title=${t("nas.acc.remove")} aria-label=${t("nas.acc.remove")} onClick=${() => set(n, "")}>×</button></td>
      </tr>`)}</tbody></table></div>`}
    ${picker(left.filter((u) => !isGroup(u.name)), t("nas.acc.adduser"))}
    ${picker(left.filter((u) => isGroup(u.name)), t("nas.acc.addgroup"))}
  </div>`;
}
const split = (acc) => ({ rw: Object.keys(acc).filter((u) => acc[u] === "rw"), ro: Object.keys(acc).filter((u) => acc[u] === "ro") });
const mgrs = (acc) => Object.keys(acc).filter((u) => acc[u] === "mg");
const join = (s) => Object.fromEntries([...(s.rw || []).map((u) => [u, "rw"]), ...(s.ro || []).map((u) => [u, "ro"]), ...(s.managers || []).map((u) => [u, "mg"])]);
// accessList: who can be named in a share (GET …/users): keelAuth's groups that keelNAS made, local
// users, keelAuth's users (docs/54 §3.3).
// Groups come first: with many people a share names groups, and the people are a long list.
const accessList = (r) => [
  ...(r.groups || []).filter((g) => !g.problem).map((g) => ({ name: "@" + g.name, label: t("nas.dir.grouplabel", g.name) })),
  ...(r.users || []).map((u) => ({ name: u.name })),
  // the login name first (a select's typing jumps by it, and lists stay in its order), then keelAuth's
  // display name (wangjigui 王继贵), when it says more than the login name
  ...(r.synced || []).filter((u) => !u.problem).map((u) => {
    const dn = (u.display_name || "").trim();
    return { name: u.name, label: t("nas.dir.userlabel", dn && dn !== u.name ? u.name + "\u3000" + dn : u.name) };
  }),
];
const some = (acc) => split(acc).rw.length + split(acc).ro.length + mgrs(acc).length > 0;

// ShareForm: who may use an existing share (share); a new share of a dataset (dataset, keelNAS
// docs/06); or, with neither, a new share in a new dataset <storage>/shares/<name> (the old way,
// which an older keelnasd also knows).
function ShareForm({ share, dataset, shares, users, pools, onClose, onDone }) {
  const [name, setName] = useState(() => {
    if (share) return share.name;
    const have = new Set((shares || []).map((x) => x.name.toLowerCase()));
    const own = dataset && lastSeg(dataset.name);
    if (own && new RegExp("^" + sharePattern + "$").test(own) && !have.has(own.toLowerCase())) return own;
    return freeName("files", shares, false); // a free suggestion
  });
  const [pool, setPool] = useState(pools.length ? pools[0].name : "");
  const [acc, setAcc] = useState(share ? join(share) : {});
  const [rootM, setRootM] = useState(!!(share && share.root_managers));
  const [audit, setAudit] = useState(!!(share && share.audit));
  const save = async () => {
    const who = { ...split(acc), managers: mgrs(acc), root_managers: rootM && mgrs(acc).length > 0, audit };
    // a new name is sent only when it was changed (an older keelnasd does not know "name")
    if (share) await api("PUT", NB + "/shares/" + enc(share.name), name.trim() !== share.name ? { name: name.trim(), ...who } : who);
    else if (dataset) await api("POST", NB + "/shares", { dataset: dataset.name, name: name.trim(), ...who });
    else await api("POST", NB + "/shares", { name: name.trim(), pool, ...who });
    onDone();
  };
  return html`<${FormDialog} title=${share ? t("nas.editshare", share.name) : dataset ? t("nas.ds.sharetitle", dataset.name) : t("nas.newshare")}
      submit=${share ? t("nas.save") : t("nas.addshare")} disabled=${!some(acc)} onSubmit=${save} onClose=${onClose}>
    <label>${t("nas.sharename")}<input type="text" required pattern=${sharePattern} title=${t("nas.sharenamehint")} value=${name} onInput=${(e) => setName(e.target.value)} /><span class="muted small">${t("nas.sharenamehint")}</span></label>
    ${share && name.trim() !== share.name && html`<p class="warn small">${t("nas.sharerename")}</p>`}
    ${!share && !dataset && pools.length > 1 && html`<label>${t("nas.storage")}<select value=${pool} onChange=${(e) => setPool(e.target.value)}>
      ${pools.map((p, i) => html`<option value=${p.name}>${t("nas.storagen", i + 1)}</option>`)}</select></label>`}
    <${Access} users=${users} value=${acc} onChange=${setAcc} manager=${true} />
    ${mgrs(acc).length > 0 && html`<label class="check"><input type="checkbox" checked=${rootM} onChange=${(e) => setRootM(e.target.checked)} /> ${t("nas.rootmanagers")}</label>
      <p class="muted small">${t("nas.managernote")}</p>`}
    <label class="check"><input type="checkbox" checked=${audit} onChange=${(e) => setAudit(e.target.checked)} /> ${t("nas.audit.on")}</label>
    ${audit && html`<p class="muted small">${t("nas.audit.note")}</p>`}
    <p class="muted small">${t("nas.sharenote")}</p>
  <//>`;
}

// Folders of a share (keelNAS docs/07): each folder in the share's root with who may use it.
// The lists are the folders' own permissions (NFSv4 ACLs), the ones Windows' security tab
// shows: nothing is kept beside them, so both sides always see the same.
const folderWho = (f) => {
  const own = [...(f.rw || []).map((n) => n + " (" + t("nas.rw") + ")"), ...(f.ro || []).map((n) => n + " (" + t("nas.ro") + ")")].join(", ");
  const base = f.inherit ? (own ? t("nas.fd.plus", own) : t("nas.fd.likeshare")) : (own || t("nas.fd.mgronly"));
  return base + (f.other ? " · " + t("nas.fd.other") : "");
};
function FolderForm({ base, folder, users, onClose, onDone }) {
  const [name, setName] = useState("");
  const [own, setOwn] = useState(!!folder && !folder.inherit);
  const [acc, setAcc] = useState(folder && !folder.inherit ? join(folder) : {});
  const save = async () => {
    const who = own ? split(acc) : (folder ? { inherit: true } : {});
    if (folder) await api("PUT", base + "/folders/" + enc(folder.name), who);
    else await api("POST", base + "/folders", { name: name.trim(), ...who });
    onDone();
  };
  return html`<${FormDialog} title=${folder ? t("nas.editshare", folder.name) : t("nas.fd.new")} submit=${folder ? t("nas.save") : t("nas.fd.make")} onSubmit=${save} onClose=${onClose}>
    ${!folder && html`<label>${t("nas.sharename")}<input type="text" required value=${name} onInput=${(e) => setName(e.target.value)} /><span class="muted small">${t("nas.fd.namehint")}</span></label>`}
    <label class="check"><input type="radio" name="fdmode" checked=${!own} onChange=${() => setOwn(false)} /> ${t("nas.fd.mode.share")}</label>
    <label class="check"><input type="radio" name="fdmode" checked=${own} onChange=${() => setOwn(true)} /> ${t("nas.fd.mode.own")}</label>
    ${own && html`<${Access} users=${users} value=${acc} onChange=${setAcc} />`}
    ${folder && folder.other && html`<p class="warn small">${t("nas.fd.othernote")}</p>`}
    <p class="muted small">${t("nas.fd.note")}</p>
  <//>`;
}
function Folders({ share, users, admin, onClose }) {
  const [fs, setFs] = useState(null);
  const [job, setJob] = useState(null);
  const [old, setOld] = useState(false);
  const [dlg, setDlg] = useState(null); // {folder} | {} (new)
  const base = NB + "/shares/" + enc(share.name);
  const load = () => api("GET", base + "/folders").then((r) => { setFs(r.folders || []); setJob(r.job || null); })
    .catch((e) => { if (e.status === 404) { setOld(true); setFs([]); } else fail(e); });
  useEffect(() => { load(); }, []);
  // while the files below are rewritten: look again until the job is gone
  useEffect(() => { if (!job) return undefined; const id = setTimeout(load, 2000); return () => clearTimeout(id); }, [job]);
  const del = async (f) => {
    if (!await ask(t("nas.fd.delq", f.name))) return;
    try { await api("DELETE", base + "/folders/" + enc(f.name)); load(); } catch (e) { fail(e); }
  };
  const again = async () => { try { setJob(await api("POST", base + "/acl")); } catch (e) { fail(e); } };
  if (dlg) return html`<${FolderForm} base=${base} folder=${dlg.folder} users=${users} onClose=${() => setDlg(null)} onDone=${() => { setDlg(null); setJob({ state: "counting", kind: "acl" }); load(); }} />`;
  return html`<${Dialog} title=${t("nas.foldersof", share.name)} onClose=${onClose}><div class="stack">
    ${!fs && html`<${Spinner} small=${true} />`}
    ${old && html`<p class="warn">${t("nas.fd.oldkeel")}</p>`}
    ${fs && !old && fs.length === 0 && html`<p class="muted small">${t("nas.fd.none")}</p>`}
    ${fs && fs.length > 0 && html`<div class="table-wrap tall"><table class="data plain">
      <thead><tr><th>${t("nas.folder")}</th><th>${t("nas.fd.who")}</th><th></th></tr></thead>
      <tbody>${fs.map((f) => html`<tr><td style="white-space:nowrap">${f.name}</td><td class=${f.inherit && !f.rw.length && !f.ro.length ? "muted" : ""} title=${(f.acl || []).join("\n")}>${folderWho(f)}</td>
        <td style="white-space:nowrap;text-align:right">${admin && html`<button type="button" class="btn" disabled=${!!job} onClick=${() => setDlg({ folder: f })}>${t("nas.edit")}</button>${" "}
          <button type="button" class="btn danger" onClick=${() => del(f)}>${t("nas.delete")}</button>`}</td></tr>`)}</tbody></table></div>`}
    ${job && html`<p class="small">${jobText(job)}</p>`}
    <p class="muted small">${t("nas.fd.note")}</p>
    ${admin && !old && html`<p class="muted small">${t("nas.fd.againnote")}</p>
      <div class="actions"><button type="button" class="btn" disabled=${!!job} onClick=${again}>${t("nas.fd.again")}</button>
        <button type="button" class="primary" disabled=${!!job} onClick=${() => setDlg({})}>${t("nas.fd.new")}</button></div>`}</div><//>`;
}

// Snapshots of one share: the list, take one now, delete one.
function Snapshots({ share, admin, onClose }) {
  const [ss, setSs] = useState(null);
  const base = NB + "/shares/" + enc(share) + "/snapshots";
  const load = () => api("GET", base).then((r) => setSs(r.snapshots || [])).catch(fail);
  useEffect(() => { load(); }, []);
  const take = async () => { try { await api("POST", base); load(); } catch (e) { fail(e); } };
  const del = async (x) => { try { await api("DELETE", base + "/" + enc(x.name)); load(); } catch (e) { fail(e); } };
  return html`<${Dialog} title=${t("nas.snapsof", share)} onClose=${onClose}><div class="stack">
    ${!ss && html`<${Spinner} small=${true} />`}
    ${ss && ss.length === 0 && html`<p class="muted small">${t("nas.nosnaps")}</p>`}
    ${ss && ss.length > 0 && html`<div class="table-wrap tall"><table class="data plain">
      <thead><tr><th>${t("nas.snaptime")}</th><th>${t("nas.snapclass")}</th><th>${t("nas.used")}</th><th></th></tr></thead>
      <tbody>${ss.map((x) => html`<tr><td>${fmtTime(x.time)}</td><td>${tr("nas.class." + x.class, x.class)}</td><td>${gib(x.used)}</td>
        <td>${admin && html`<button type="button" class="btn danger" onClick=${() => del(x)}>${t("nas.delete")}</button>`}</td></tr>`)}</tbody></table></div>`}
    <p class="muted small">${t("nas.snapnote")}</p>
    ${admin && html`<div class="actions"><button type="button" class="primary" onClick=${take}>${t("nas.snapnow")}</button></div>`}</div><//>`;
}

// AuditView: a share's access records (keelNAS docs/04 section 18), newest first, with filters.
function AuditView({ share, users, onClose }) {
  const today = new Date();
  const [f, setF] = useState({ from: isoDay(new Date(today.getTime() - 6 * 864e5)), to: isoDay(today), user: "", act: "", q: "" });
  const [res, setRes] = useState(null);
  const [busy, setBusy] = useState(false);
  const load = async (x) => {
    setBusy(true);
    const p = new URLSearchParams({ share: share.name, from: x.from, to: x.to, limit: "1000" });
    if (x.user) p.set("user", x.user);
    if (x.act) p.set("act", x.act);
    if (x.q.trim()) p.set("q", x.q.trim());
    try { setRes(await api("GET", NB + "/audit?" + p.toString())); } catch (e) { fail(e); } finally { setBusy(false); }
  };
  useEffect(() => { load(f); }, []);
  const set = (k) => (e) => setF({ ...f, [k]: e.target.value });
  const acts = ["read", "write", "create", "rename", "delete", "mkdir", "acl", "denied", "connect", "access"];
  const who = (users || []).map((u) => u.name).filter((n) => n && !n.startsWith("@")).sort();
  const rows = (res && res.records) || [];
  return html`<${Dialog} title=${t("nas.auditof", share.name)} onClose=${onClose} wide=${true}><div class="stack">
    ${!share.audit && html`<p class="muted small">${t("nas.audit.off")}</p>`}
    <form class="row wrap" onSubmit=${(e) => { e.preventDefault(); load(f); }}>
      <label>${t("nas.audit.from")}<input type="date" value=${f.from} onInput=${set("from")} /></label>
      <label>${t("nas.audit.to")}<input type="date" value=${f.to} onInput=${set("to")} /></label>
      <label>${t("nas.audit.user")}<select value=${f.user} onChange=${set("user")}><option value="">${t("nas.audit.all")}</option>
        ${who.map((n) => html`<option value=${n}>${n}</option>`)}</select></label>
      <label>${t("nas.audit.act")}<select value=${f.act} onChange=${set("act")}><option value="">${t("nas.audit.all")}</option>
        ${acts.map((a) => html`<option value=${a}>${t("nas.audit.a." + a)}</option>`)}</select></label>
      <label>${t("nas.audit.q")}<input type="text" value=${f.q} onInput=${set("q")} /></label>
      <button type="submit" class="primary" disabled=${busy}>${t("nas.audit.search")}</button>
    </form>
    ${!res ? html`<${Spinner} small=${true} />` : rows.length === 0 ? html`<p class="muted">${t("nas.audit.none")}</p>` : html`<div class="table-wrap tall"><table class="data plain">
      <thead><tr><th>${t("nas.audit.time")}</th><th>${t("nas.audit.user")}</th><th>${t("nas.audit.ip")}</th><th>${t("nas.audit.act")}</th><th>${t("nas.audit.path")}</th></tr></thead>
      <tbody>${rows.map((r) => html`<tr><td class="nowrap">${fmtTime(r.time)}</td><td>${r.user}</td><td class="mono small">${r.ip}</td>
        <td>${tr("nas.audit.a." + r.act, r.act)}</td>
        <td class="mono small">${r.path || "/"}${r.to ? " → " + r.to : ""}${r.detail ? html`<div class="muted">${r.detail}</div>` : null}</td></tr>`)}</tbody></table></div>`}
    ${res && res.truncated && html`<p class="muted small">${t("nas.audit.more", rows.length)}</p>`}
    <p class="muted small">${t("nas.audit.utc")}</p>
    <${AuditKeep} />
  </div><//>`;
}

// AuditKeep: how long the access records are kept (one setting for all shares, docs/15) and how
// much there is. An older keelNAS has no such setting (404): nothing is shown.
function AuditKeep() {
  const [a, setA] = useState(null);
  const [days, setDays] = useState(null);
  useEffect(() => { api("GET", NB + "/audit/settings").then((r) => { setA(r); setDays(r.keep_days); }).catch(() => {}); }, []);
  if (!a) return null;
  const name = (d) => d === 0 ? t("nas.audit.keep.never") : d % 365 === 0 ? t("nas.audit.keep.y", d / 365) : t("nas.audit.keep.d", d);
  const choices = [365, 730, 1095, 1825, 2555, 3650, 0];
  if (!choices.includes(a.keep_days)) choices.unshift(a.keep_days);
  const save = async () => {
    const shorter = days !== 0 && (a.keep_days === 0 || days < a.keep_days);
    const cut = isoDay(new Date(Date.now() - days * 864e5));
    if (shorter && a.oldest && a.oldest < cut && !await ask(t("nas.audit.keep.shorterq", name(days), cut))) return;
    try { const r = await api("PUT", NB + "/audit/settings", { keep_days: days }); setA(r); setDays(r.keep_days); toast(t("nas.saved")); } catch (e) { fail(e); }
  };
  const mib = a.bytes / 1048576;
  const size = mib >= 1024 ? (mib / 1024).toFixed(1) + " GiB" : mib >= 0.1 ? mib.toFixed(1) + " MiB" : Math.ceil(a.bytes / 1024) + " KiB";
  return html`<div class="row wrap">
    <label>${t("nas.audit.keep")}${" "}<select value=${String(days)} onChange=${(e) => setDays(Number(e.target.value))}>
      ${choices.map((d) => html`<option value=${String(d)}>${name(d)}</option>`)}</select></label>
    <button type="button" class="btn" disabled=${days === a.keep_days} onClick=${save}>${t("nas.audit.keep.save")}</button>
    <span class="muted small">${a.days > 0 ? t("nas.audit.keep.use", size, a.days, a.oldest) : t("nas.audit.keep.none")}</span>
  </div>`;
}

// Keep: how many automatic snapshots stay (0 = none of that kind).
function Keep({ onClose }) {
  const [k, setK] = useState(null);
  useEffect(() => { api("GET", NB + "/settings").then((r) => setK(r.snapshots || {})).catch((e) => { fail(e); onClose(); }); }, []);
  if (!k) return null;
  const save = async () => {
    await api("PUT", NB + "/settings", { snapshots: { hourly: Number(k.hourly) || 0, daily: Number(k.daily) || 0, weekly: Number(k.weekly) || 0 } });
    toast(t("nas.saved"));
  };
  return html`<${FormDialog} title=${t("nas.keep")} submit=${t("nas.save")} onSubmit=${save} onClose=${onClose}>
    ${["hourly", "daily", "weekly"].map((c) => html`<label>${t("nas.keep." + c)}
      <input type="number" min="0" max="999" value=${k[c]} onInput=${(e) => setK({ ...k, [c]: e.target.value })} /></label>`)}
    <p class="muted small">${t("nas.keepnote")}</p>
  <//>`;
}

// EffAccess (keelNAS docs/16): pick a user or a group, see per share what it can actually reach,
// folder by folder, a level read when it is opened. keelnasd asks the system as that account;
// only folders are shown, never files.
const eaWho = (w) => w === "everyone@" ? t("nas.ea.w.everyone") : w === "owner@" ? t("nas.ea.w.owner") : w === "group@" ? t("nas.ea.w.group") : w;
const eaWhy = (e) => {
  const y = e.why || {};
  if (y.code === "entry") {
    const src = !y.inherited ? t("nas.ea.y.here") : y.from === undefined || y.from === null ? t("nas.ea.y.inh") : y.from === "" ? t("nas.ea.y.fromroot") : t("nas.ea.y.from", y.from);
    // an entry that only lets him pass is there so that the folders below can be set one by one
    // (docs/16 section 7.6): said so, rather than the result again
    return (y.deny ? t("nas.ea.y.deny", eaWho(y.who)) : eaWho(y.who) + " " + t(e.access === "pass" ? "nas.ea.y.pass" : "nas.ea.a." + e.access)) + " " + src;
  }
  if (y.code === "blocked") return y.at ? t("nas.ea.y.blocked", y.at) : t("nas.ea.y.blockedroot");
  return tr("nas.ea.y." + y.code, y.code || "");
};
// the result as a coloured tag (docs/16 section 7.3): read-write green, read-only yellow, no
// access red, denied a darker red, pass through grey; the words stay (colour-blind readers,
// black-and-white prints). Yellow is a block with dark letters: yellow letters on white are not
// readable.
const eaTag = {
  rw: "background:var(--ok-solid);border-color:var(--ok-solid);color:#fff",
  ro: "background:#f2c230;border-color:#d9a800;color:#2b2100",
  none: "background:var(--danger);border-color:var(--danger);color:#fff",
  deny: "background:#7f1d1d;border-color:#7f1d1d;color:#fff;font-weight:600",
  pass: "",
};
function EaNode({ share, who, path, entry, depth, root }) {
  const [open, setOpen] = useState(false);
  const [kids, setKids] = useState(null);
  const [self, setSelf] = useState(entry);
  const [busy, setBusy] = useState(false);
  // the level first, without "different below" (reading the folders further down can take long
  // on a share of many small files, docs/16 section 7.5); the marks come after
  const load = async () => {
    setBusy(true);
    try {
      const r = await api("POST", NB + "/shares/" + enc(share) + "/access", { who, path, no_mixed: true });
      const ch = r.children || [];
      setKids(ch);
      if (root) setSelf(r.self);
      if (ch.length && r.self && !(r.self.why && (r.self.why.code === "not_in_share" || r.self.why.code === "disabled"))) {
        api("POST", NB + "/shares/" + enc(share) + "/access/mixed", { path })
          .then((m) => setKids((k) => (k || []).map((x) => ({ ...x, mixed: !!(m.mixed || {})[x.name] }))))
          .catch(() => {});
      }
    } catch (e) { fail(e); }
    setBusy(false);
  };
  useEffect(() => { if (root) load(); }, [who]);
  const toggle = () => { if (!open && !kids && !busy) load(); setOpen(!open); };
  const e = root ? self : entry;
  return html`<div>
    <div style="display:grid;grid-template-columns:minmax(14em,24em) 10em 1fr;gap:.2em .8em;align-items:center;padding:.2em 0;border-bottom:1px solid var(--line)">
      <span style=${"white-space:nowrap;padding-left:" + depth * 1.4 + "em"}><button type="button" class="btn small" style="min-width:2em;margin-right:.4em" onClick=${toggle}>${open ? "▾" : "▸"}</button>${root ? html`<b>${share}</b>` : (entry && entry.name)}</span>
      ${!e && html`<${Spinner} small=${true} />`}
      ${e && html`<span><span class="badge" style=${"white-space:nowrap;font-size:inherit;" + (eaTag[e.access] || "")}>${t("nas.ea.a." + e.access)}</span></span>
        <span class="muted small">${eaWhy(e)}${e.mixed ? html` <span class="badge" title=${t("nas.ea.mixedhint")}>${t("nas.ea.mixed")}</span>` : null}</span>`}
    </div>
    ${open && !kids && busy && html`<p class="muted small" style=${"margin:0;padding:.3em 0 .3em " + (depth + 1) * 1.4 + "em;border-bottom:1px solid var(--line)"}>${t("nas.ea.loading")}</p>`}
    ${open && kids && kids.length === 0 && html`<p class="muted small" style=${"margin:0;padding-left:" + (depth + 1) * 1.4 + "em"}>${t("nas.ea.none0")}</p>`}
    ${open && kids && kids.map((k) => html`<${EaNode} key=${k.name} share=${share} who=${who} path=${path ? path + "/" + k.name : k.name} entry=${k} depth=${depth + 1} />`)}
  </div>`;
}
function EffAccess({ shares, users, onClose }) {
  const [who, setWho] = useState("");
  const [info, setInfo] = useState(null);
  // docs/16 section 7.1: only who gets into some share, unless all is ticked; null = not known
  // (then everyone is listed)
  const [inside, setInside] = useState(null);
  const [all, setAll] = useState(false);
  const [q, setQ] = useState("");
  useEffect(() => { api("GET", NB + "/access/who").then((r) => setInside(new Set(r.in || []))).catch(() => setInside(null)); }, []);
  const ql = q.trim().toLowerCase();
  const shown = users.filter((u) => u.name === who || ((all || !inside || inside.has(u.name)) &&
    (!ql || u.name.toLowerCase().includes(ql) || (u.label || "").toLowerCase().includes(ql))));
  useEffect(() => {
    setInfo(null);
    if (!who || !shares.length) return;
    api("POST", NB + "/shares/" + enc(shares[0].name) + "/access", { who, path: "" }).then(setInfo).catch(fail);
  }, [who]);
  return html`<${Dialog} title=${t("nas.ea.title")} onClose=${onClose} wide=${true}><div class="stack">
    <div style="display:flex;gap:.4em 1em;flex-wrap:wrap;align-items:center">
      <label>${t("nas.ea.who")} <select value=${who} onChange=${(e) => setWho(e.target.value)}>
        <option value="">${t("nas.ea.pick")}</option>
        ${shown.map((u) => html`<option value=${u.name}>${u.label || u.name}</option>`)}</select></label>
      <input type="search" style="width:16em" placeholder=${t("nas.ea.filter")} value=${q} onInput=${(e) => setQ(e.target.value)} />
      ${inside && html`<label class="small"><input type="checkbox" checked=${all} onChange=${(e) => setAll(e.target.checked)} /> ${t("nas.ea.all")}</label>`}
      <span class="muted small">${t("nas.ea.count", shown.length, users.length)}</span></div>
    ${info && info.kind === "user" && info.via && info.via.length > 0 && html`<p class="small">${t("nas.ea.via", info.via.join(", "))}</p>`}
    ${info && info.kind === "group" && html`<p class="muted small">${t("nas.ea.groupnote")}</p>`}
    ${info && info.disabled && html`<p class="warn">${t("nas.ea.disabled")}</p>`}
    ${who && html`<div class="table-wrap tall">${shares.map((s) => html`<${EaNode} key=${s.name + "\n" + who} share=${s.name} who=${who} path="" depth=${0} root=${true} />`)}</div>`}
    <p class="muted small">${t("nas.ea.note")}</p></div><//>`;
}

function Shares({ admin, host, tick }) {
  const [sh, setSh] = useState(null);
  const [users, setUsers] = useState([]);
  const [pools, setPools] = useState([]);
  const [dlg, setDlg] = useState(null); // {kind: "new" | "edit" | "snaps", share}
  const load = () => Promise.all([api("GET", NB + "/shares"), api("GET", NB + "/users"), api("GET", NB + "/storage")])
    .then(([s, u, p]) => { setSh(s.shares || []); setUsers(accessList(u)); setPools(p.storage || []); }).catch(fail);
  useEffect(() => { load(); }, [tick]);
  if (!sh) return html`<${Spinner} />`;
  const del = async (s) => {
    if (!await ask(t("nas.delshareq", s.name))) return;
    try { await api("DELETE", NB + "/shares/" + enc(s.name)); load(); } catch (e) { fail(e); }
  };
  const ok = users.length > 0 && pools.length > 0;
  const close = () => setDlg(null);
  return html`<div class="card"><${Head} title=${t("nas.shares")} label=${admin && ok && t("nas.newshare")} onNew=${() => setDlg({ kind: "new" })} />
    ${sh.length === 0 && html`<p class="muted">${t("nas.noshares")}${admin && !ok ? " " + t("nas.sharesneed") : ""}</p>`}
    ${sh.length > 0 && html`<div class="table-wrap tall"><table class="data plain">
      <thead><tr><th>${t("nas.share")}</th><th>${t("nas.ds.dataset")}</th><th>${t("nas.address")}</th><th>${t("nas.rw")}</th><th>${t("nas.ro")}</th><th>${t("nas.used")}</th><th></th></tr></thead>
      <tbody>${sh.map((s) => html`<tr><td>${s.name}${s.audit ? html` <span class="badge">${t("nas.audit.badge")}</span>` : null}</td><td class="mono small">${s.dataset || (s.pool ? s.pool + "/shares/" + s.name : "")}</td><td class="mono">\\\\${host}\\${s.name}</td><td>${names(s.rw)}${s.managers && s.managers.length ? html`<div class="muted small">${t("nas.manager")}: ${names(s.managers)}</div>` : null}</td><td>${names(s.ro)}</td><td>${gib(s.used)}</td>
        <td><button class="btn" onClick=${() => setDlg({ kind: "folders", share: s })}>${t("nas.folders")}</button>${" "}<button class="btn" onClick=${() => setDlg({ kind: "snaps", share: s })}>${t("nas.snaps")}</button>${" "}
          ${admin && html`<button class="btn" onClick=${() => setDlg({ kind: "audit", share: s })}>${t("nas.audit")}</button>${" "}`}
          ${admin && html`<button class="btn" onClick=${() => setDlg({ kind: "edit", share: s })}>${t("nas.edit")}</button>${" "}
            <button class="btn danger" onClick=${() => del(s)}>${t("nas.delete")}</button>`}</td></tr>`)}</tbody></table></div>`}
    ${dlg && dlg.kind === "new" && html`<${ShareForm} shares=${sh} users=${users} pools=${pools} onClose=${close} onDone=${load} />`}
    ${dlg && dlg.kind === "edit" && html`<${ShareForm} share=${dlg.share} users=${users} pools=${pools} onClose=${close} onDone=${load} />`}
    ${dlg && dlg.kind === "snaps" && html`<${Snapshots} share=${dlg.share.name} admin=${admin} onClose=${close} />`}
    ${dlg && dlg.kind === "audit" && html`<${AuditView} share=${dlg.share} users=${users} onClose=${close} />`}
    ${admin && sh.length > 0 && html`<div class="actions"><button type="button" class="btn" onClick=${() => setDlg({ kind: "access" })}>${t("nas.ea")}</button></div>`}
    ${dlg && dlg.kind === "folders" && html`<${Folders} share=${dlg.share} users=${users} admin=${admin} onClose=${close} />`}
    ${dlg && dlg.kind === "access" && html`<${EffAccess} shares=${sh} users=${users} onClose=${close} />`}
  </div>`;
}

// UserForm: a new user (user undefined), or a new password for one.
function UserForm({ user, onClose, onDone }) {
  const [name, setName] = useState("");
  const [pw, setPw] = useState("");
  const save = async () => {
    if (user) await api("PUT", NB + "/users/" + enc(user.name), { password: pw });
    else await api("POST", NB + "/users", { name: name.trim(), password: pw });
    onDone();
  };
  return html`<${FormDialog} title=${user ? t("nas.passwdof", user.name) : t("nas.newuser")} submit=${user ? t("nas.save") : t("nas.adduser")} onSubmit=${save} onClose=${onClose}>
    ${!user && html`<label>${t("nas.username")}<input type="text" required pattern=${namePattern} placeholder="taro" title=${t("nas.namehint")} value=${name} onInput=${(e) => setName(e.target.value)} /><span class="muted small">${t("nas.namehint")}</span></label>`}
    <label>${t("nas.password")}<input type="password" required autocomplete="new-password" value=${pw} onInput=${(e) => setPw(e.target.value)} /></label>
  <//>`;
}

function Users({ admin, tick, inst, onChange }) {
  const [us, setUs] = useState(null);
  const [all, setAll] = useState(null); // GET …/users: also keelAuth's users and groups
  const [dlg, setDlg] = useState(null); // {kind: "new"} | {kind: "passwd", user}
  const load = () => api("GET", NB + "/users").then((r) => { setUs(r.users || []); setAll(r); }).catch(fail);
  useEffect(() => { load(); }, [tick]);
  if (!us) return html`<div class="stack"><${Spinner} /></div>`;
  const del = async (u) => {
    if (!await ask(t("nas.deluserq", u.name))) return;
    try { await api("DELETE", NB + "/users/" + enc(u.name)); load(); onChange(); } catch (e) { fail(e); }
  };
  const done = () => { load(); onChange(); };
  return html`<div class="stack"><div class="card"><${Head} title=${t("nas.users")} label=${admin && t("nas.newuser")} onNew=${() => setDlg({ kind: "new" })} info=${t("nas.usersnote")} />
    ${us.length > 0 && html`<div class="table-wrap tall"><table class="data plain"><tbody>
      ${us.map((u) => html`<tr><td>${u.name}</td><td>${admin && html`<button class="btn" onClick=${() => setDlg({ kind: "passwd", user: u })}>${t("nas.passwd")}</button>${" "}
        <button class="btn danger" onClick=${() => del(u)}>${t("nas.delete")}</button>`}</td></tr>`)}</tbody></table></div>`}
    ${dlg && html`<${UserForm} user=${dlg.user} onClose=${() => setDlg(null)} onDone=${done} />`}
  </div>
  <${DirUsers} admin=${admin} inst=${inst} all=${all} tick=${tick} onChange=${done} /></div>`;
}

// dirState: a keelAuth user on this keelNAS, in words (keelNAS docs/04 §12: problem, no hash, disabled).
function dirState(u) {
  if (u.problem) return html`<span class="warn">${tr("nas.dir.p." + u.problem, u.problem)}</span>`;
  if (!u.has_password) return html`<span class="warn">${t("nas.dir.nopw")}</span>`;
  if (!u.enabled) return html`<span class="muted">${t("nas.dir.disabled")}</span>`;
  return html`<span class="state running">${t("nas.dir.ok")}</span>`;
}

// DirUsers: users and groups from keelAuth (docs/54 §3.3). keel holds both keys and pushes them:
// /v1/instances/<id>/directory connects, syncs, disconnects; the users come with GET …/users.
function DirUsers({ admin, inst, all, tick, onChange }) {
  const [d, setD] = useState(null);
  const [dlg, setDlg] = useState(null); // "connect" | "disconnect"
  const [k, setK] = useState(0);
  const base = "/v1/instances/" + enc(inst) + "/directory";
  useEffect(() => { api("GET", base).then(setD).catch(fail); }, [tick, k, inst]);
  if (!d || !all) return html`<${Spinner} />`;
  const again = () => { setK(k + 1); onChange(); };
  const syncNow = async () => { try { await api("POST", base + "/sync"); again(); } catch (e) { fail(e); again(); } };
  const auths = d.available || [];
  const synced = all.synced || [];
  const groups = all.groups || [];
  const who = (d.auth_name || d.domain || d.auth) + (d.domain && d.auth_name ? " (" + d.domain + ")" : "");
  return html`<div class="card"><div class="row-head"><h3>${t("nas.dir.title")}</h3><span class="spacer"></span>
      ${admin && html`<span>${d.connected ? html`<button class="btn" onClick=${syncNow}>${t("nas.dir.syncnow")}</button>${" "}
        <button class="btn danger" onClick=${() => setDlg("disconnect")}>${t("nas.dir.disconnect")}</button>`
        : auths.length > 0 && html`<button class="primary" onClick=${() => setDlg("connect")}>${t("nas.dir.connect")}</button>`}</span>`}
      <${Info}>${t(d.connected ? "nas.dir.note" : "nas.dir.what")}<//></div>
    ${!d.connected && html`${auths.length === 0 && html`<p class="muted small">${t("nas.dir.none")} <a href="#/accounts">${t("nas.dir.toaccounts")} →</a></p>`}`}
    ${d.connected && html`<p class="small">${t("nas.dir.from", who)}${d.synced ? html` <span class="muted">· ${t("nas.dir.synced", fmtTime(d.synced))}</span>` : ""}</p>
      ${d.error && html`<p class="error small">${d.error}</p>`}
      ${synced.length === 0 ? html`<p class="muted">${t("nas.dir.nousers")}</p>` : html`<div class="table-wrap tall"><table class="data plain">
        <thead><tr><th>${t("nas.username")}</th><th>${t("nas.dir.display")}</th><th>${t("nas.dir.groups")}</th><th>${t("nas.dir.state")}</th></tr></thead>
        <tbody>${synced.map((u) => html`<tr><td>${u.name}</td><td>${u.display_name}</td><td>${names(u.groups)}</td><td class="small">${dirState(u)}</td></tr>`)}</tbody></table></div>`}
      ${groups.length > 0 && html`<h4>${t("nas.dir.groups")}</h4><div class="table-wrap tall"><table class="data plain">
        <tbody>${groups.map((g) => html`<tr><td>@${g.name}</td><td>${names(g.members)}</td><td class="small">${g.problem ? html`<span class="warn">${tr("nas.dir.p." + g.problem, g.problem)}</span>` : ""}</td></tr>`)}</tbody></table></div>`}`}
    ${dlg === "connect" && html`<${DirConnect} base=${base} auths=${auths} onClose=${() => setDlg(null)} onDone=${again} />`}
    ${dlg === "disconnect" && html`<${DirDisconnect} base=${base} who=${who} onClose=${() => setDlg(null)} onDone=${again} />`}
  </div>`;
}

function DirConnect({ base, auths, onClose, onDone }) {
  const [auth, setAuth] = useState(auths[0].id);
  const go = async () => { await api("PUT", base, { auth }); onDone(); };
  return html`<${FormDialog} title=${t("nas.dir.connect")} submit=${t("nas.dir.connectgo")} onSubmit=${go} onClose=${onClose}>
    <label>keelAuth<select value=${auth} onChange=${(e) => setAuth(e.target.value)}>
      ${auths.map((a) => html`<option value=${a.id}>${[a.name || a.id, a.domain].filter(Boolean).join(" · ")}</option>`)}</select></label>
    <p class="muted small">${t("nas.dir.what")}</p>
  <//>`;
}

function DirDisconnect({ base, who, onClose, onDone }) {
  const [mode, setMode] = useState("keep");
  const go = async () => { await api("DELETE", base + "?users=" + mode); onDone(); };
  return html`<${FormDialog} title=${t("nas.dir.disconnectq", who)} submit=${t("nas.dir.disconnect")} danger=${mode === "delete"} onSubmit=${go} onClose=${onClose}>
    <p>${t("nas.dir.whatbecomes")}</p>
    <label class="check"><input type="radio" name="dirmode" checked=${mode === "keep"} onChange=${() => setMode("keep")} /> ${t("nas.dir.keep")}</label>
    <label class="check"><input type="radio" name="dirmode" checked=${mode === "delete"} onChange=${() => setMode("delete")} /> ${t("nas.dir.delete")}</label>
  <//>`;
}

// Net: keelNAS's LAN NIC (user 2026-10-03: "需要加一个网络配置的tab"). keel reaches keelNAS over
// its internal NIC (keelNAS docs/04 §11), so a wrong LAN setting does not lock it out ("它网络不对
// 我们也应该可以设定得到"); a keelNAS made before the internal NIC has none: then it warns.
function Net({ admin }) {
  const [n, setN] = useState(null);
  const [edit, setEdit] = useState(false);
  const [k, setK] = useState(0);
  const [err, setErr] = useState(null);
  useEffect(() => { api("GET", NB + "/network").then(setN).catch(setErr); }, [k]);
  // an older keelNAS has no network settings (keelnasd answers 404): say so instead of spinning
  if (err) return html`<div class="card"><h3>${t("nas.net")}</h3><p class=${err.status === 404 ? "warn" : "error"}>${err.status === 404 ? t("nas.net.old") : err.message}</p></div>`;
  if (!n) return html`<${Spinner} />`;
  const st = n.settings || { mode: "dhcp" };
  const l = n.lan;
  const row = (key, v) => html`<tr><td class="muted">${t(key)}</td><td>${v || "–"}</td></tr>`;
  return html`<div class="card"><${Head} title=${t("nas.net")} label=${admin && t("nas.edit")} onNew=${() => setEdit(true)} />
    <div class="table-wrap"><table class="data plain"><tbody>
      ${row("nas.net.mode", t(st.mode === "static" ? "nas.net.static" : "nas.net.dhcp"))}
      ${row("nas.net.addr", l && l.addresses.join(", "))}
      ${row("nas.net.gw", n.gateway)}
      ${row("nas.net.dns", (n.dns || []).join(", "))}
      ${row("nas.net.nic", l && html`<span class="mono">${l.name} · ${l.mac}</span> <span class=${"badge" + (l.link ? " ok" : "")}>${t(l.link ? "nas.net.link" : "nas.net.nolink")}</span>`)}
    </tbody></table></div>
    ${n.internal ? html`<p class="muted small">${t("nas.net.internal", (n.internal.addresses || []).join(", "))}</p>`
      : html`<p class="warn small">${t("nas.net.nointernal")}</p>`}
    ${edit && html`<${NetForm} st=${st} onClose=${() => setEdit(false)} onDone=${() => { setEdit(false); toast(t("nas.net.saved")); setTimeout(() => setK((x) => x + 1), 4000); }} />`}
  </div>${n.names && html`<${Names} n=${n} admin=${admin} reload=${() => setK((x) => x + 1)} />`}`;
}

// Names: the names keelNAS answers on the LAN (keelNAS docs/11; an older keelnasd has no
// "names" and no card). A name is answered after keelnasd asked the LAN and nobody else had it,
// which takes a second or two: the card reads again after saving.
function Names({ n, admin, reload }) {
  const [edit, setEdit] = useState(false);
  const st = n.name_status || [];
  const state = (x) => x.conflict ? html`<span class="warn">${t(x.answering ? "nas.names.both" : "nas.names.taken", x.conflict.address)}</span>`
    : html`<span class=${"badge" + (x.answering ? " ok" : "")}>${t(x.answering ? "nas.names.ok" : "nas.names.checking")}</span>`;
  return html`<div class="card"><${Head} title=${t("nas.names")} label=${admin && t("nas.edit")} onNew=${() => setEdit(true)} info=${t("nas.names.info")} />
    ${st.length === 0 && html`<p class="muted">${t("nas.names.none")}</p>`}
    ${st.length > 0 && html`<div class="table-wrap"><table class="data plain"><tbody>
      ${st.map((x) => html`<tr><td class="mono">${"\\\\" + x.name}</td><td>${state(x)}</td></tr>`)}</tbody></table></div>`}
    ${edit && html`<${NamesForm} names=${n.names} onClose=${() => setEdit(false)} onDone=${() => { setEdit(false); toast(t("nas.names.saved")); setTimeout(reload, 2500); }} />`}
  </div>`;
}

function NamesForm({ names, onClose, onDone }) {
  const [v, setV] = useState(names.join(", "));
  const save = async () => { await api("PUT", NB + "/network/names", { names: v.split(/[\s,]+/).filter(Boolean) }); onDone(); };
  return html`<${FormDialog} title=${t("nas.names.title")} submit=${t("nas.save")} onSubmit=${save} onClose=${onClose}>
    <label>${t("nas.names.label")}<input type="text" placeholder="FILESERVER" value=${v} onInput=${(e) => setV(e.target.value)} /><span class="muted small">${t("nas.names.hint")}</span></label>
  <//>`;
}

function NetForm({ st, onClose, onDone }) {
  const [mode, setMode] = useState(st.mode || "dhcp");
  const [addr, setAddr] = useState(st.address || "");
  const [gw, setGw] = useState(st.gateway || "");
  const [dns, setDns] = useState((st.dns || []).join(", "));
  const save = async () => {
    const body = mode === "dhcp" ? { mode } : { mode, address: addr.trim(), gateway: gw.trim(), dns: dns.split(/[\s,]+/).filter(Boolean) };
    await api("PUT", NB + "/network", body);
    onDone();
  };
  return html`<${FormDialog} title=${t("nas.net.title")} submit=${t("nas.save")} onSubmit=${save} onClose=${onClose}>
    <div class="actions">${["dhcp", "static"].map((m) => html`<label class="check"><input type="radio" name="nasnet" checked=${mode === m} onChange=${() => setMode(m)} /> ${t("nas.net." + m)}</label>`)}</div>
    ${mode === "static" && html`
      <label>${t("nas.net.addr")}<input type="text" required placeholder="192.168.1.20/24" value=${addr} onInput=${(e) => setAddr(e.target.value)} /></label>
      <label>${t("nas.net.gw")}<input type="text" placeholder="192.168.1.1" value=${gw} onInput=${(e) => setGw(e.target.value)} /></label>
      <label>${t("nas.net.dns")}<input type="text" placeholder="192.168.1.1, 1.1.1.1" value=${dns} onInput=${(e) => setDns(e.target.value)} /></label>`}
    <p class="muted small">${t("nas.net.note")}</p>
  <//>`;
}

function NewLUN({ pools, luns, onClose, onDone }) {
  const [name, setName] = useState(() => freeName("lun", luns, true)); // a free suggestion, lun0, lun1…
  const [size, setSize] = useState(10);
  const [pool, setPool] = useState(pools[0].name);
  const make = async () => { await api("POST", NB + "/luns", { name: name.trim(), pool, size_gib: Number(size) }); onDone(); };
  return html`<${FormDialog} title=${t("nas.newlun")} submit=${t("nas.addlun")} onSubmit=${make} onClose=${onClose}>
    <label>${t("nas.lunname")}<input type="text" required pattern=${namePattern} title=${t("nas.namehint")} value=${name} onInput=${(e) => setName(e.target.value)} /><span class="muted small">${t("nas.namehint")}</span></label>
    <label>${t("nas.size")} (GiB)<input type="number" min="1" required value=${size} onInput=${(e) => setSize(e.target.value)} /></label>
    ${pools.length > 1 && html`<label>${t("nas.storage")}<select value=${pool} onChange=${(e) => setPool(e.target.value)}>
      ${pools.map((p, i) => html`<option value=${p.name}>${t("nas.storagen", i + 1)}</option>`)}</select></label>`}
  <//>`;
}

function LUNs({ admin, tick }) {
  const [ls, setLs] = useState(null);
  const [pools, setPools] = useState([]);
  const [adding, setAdding] = useState(false);
  const load = () => Promise.all([api("GET", NB + "/luns"), api("GET", NB + "/storage")])
    .then(([l, p]) => { setLs(l.luns || []); setPools(p.storage || []); }).catch(fail);
  useEffect(() => { load(); }, [tick]);
  if (!ls) return html`<${Spinner} />`;
  const del = async (l) => {
    if (!await ask(t("nas.dellunq", l.name))) return;
    try { await api("DELETE", NB + "/luns/" + enc(l.name)); load(); } catch (e) { fail(e); }
  };
  return html`<div class="card"><${Head} title="iSCSI" label=${admin && pools.length > 0 && t("nas.newlun")} onNew=${() => setAdding(true)} />
    ${ls.length === 0 && html`<p class="muted">${t("nas.noluns")}</p>`}
    ${ls.length > 0 && html`<div class="table-wrap tall"><table class="data plain">
      <thead><tr><th>LUN</th><th>${t("nas.size")}</th><th>IQN</th><th></th></tr></thead>
      <tbody>${ls.map((l) => html`<tr><td>${l.name}</td><td>${l.size_gib} GiB</td><td class="mono small">${l.iqn}</td>
        <td>${admin && html`<button class="btn danger" onClick=${() => del(l)}>${t("nas.delete")}</button>`}</td></tr>`)}</tbody></table></div>`}
    ${adding && html`<${NewLUN} pools=${pools} luns=${ls} onClose=${() => setAdding(false)} onDone=${load} />`}
  </div>`;
}

const dash = (v) => (v === undefined || v === null || v === "" ? "–" : v);
// disk sizes as the vendor counts them (decimal)
const gb = (b) => (b >= 1e12 ? (b / 1e12).toFixed(b >= 1e13 ? 0 : 1) + " TB" : Math.round(b / 1e9) + " GB");
const healthOf = (d) => (d.health === "passed" ? t("nas.hw.passed") : d.health === "failed" ? t("nas.hw.failed") : t("nas.hw.nosmart"));
const hoursOf = (h) => (h === undefined ? "–" : h >= 24 * 365 ? (h / 24 / 365).toFixed(1) + " y (" + h + " h)" : h + " h");

// DiskHealth: what the disk says about itself in full, in a dialog, like keel's host dialog:
// smartctl -x, and an NVMe disk's SMART/health log page 2 from nvmecontrol (keelnasd nvme_log).
function DiskHealth({ d, path, onClose }) {
  const [x, setX] = useState(null);
  const [err, setErr] = useState("");
  const [tab, setTab] = useState("smart");
  useEffect(() => { api("GET", path + encodeURIComponent(d.name)).then(setX).catch((e) => setErr(e.message)); }, []);
  const tabs = x ? [["smart", "SMART (smartctl -x)", x.smart], ["nvme", t("nas.hw.h.nvmelog"), x.nvme_log]].filter((y) => y[2]) : [];
  const cur = tabs.find((y) => y[0] === tab) || tabs[0];
  return html`<${Dialog} wide=${true} title=${html`${t("nas.hw.h.title", d.name)} <span class="muted small">${[d.model, d.serial].filter(Boolean).join(" · ")}</span>`} onClose=${onClose}>
    ${err && html`<p class="error">${err}</p>`}
    ${!x && !err && html`<${Spinner} small=${true} />`}
    ${x && (x.errors || []).length > 0 && html`<p class="warn small">${x.errors.join("; ")}</p>`}
    ${tabs.length > 1 && html`<div class="row-head"><span class="tabs">${tabs.map((y) => html`<button class=${"tab" + (y === cur ? " on" : "")} onClick=${() => setTab(y[0])}>${y[1]}</button>`)}</span></div>`}
    ${cur && html`<pre class="code">${cur[2]}</pre>`}
  </${Dialog}>`;
}

// Hardware: every disk with what SMART says now (keelnasd GET /v1/hardware, keelNAS docs/04
// section 15), like the host's own hardware page: read when the tab opens and every minute while it is open. An older keelnasd
// has no such route: say so instead of a table. A disk being zeroed and read back has a badge (the
// burn-in is started and shown on keel's own comparison page, keelNAS docs/04 section 15.4).
function Hardware() {
  const [h, setH] = useState(null);
  const [err, setErr] = useState("");
  const [hd, setHd] = useState(null); // the disk whose health dialog is open
  useEffect(() => {
    let on = true;
    const load = () => api("GET", NB + "/hardware").then((r) => { if (on) { setH(r); setErr(""); } }).catch((e) => { if (on) setErr(e.status === 404 ? "old" : e.message); });
    load();
    const iv = setInterval(load, 60000);
    return () => { on = false; clearInterval(iv); };
  }, []);
  if (err === "old") return html`<div class="card"><h3>${t("nas.tab.hardware")}</h3><p class="warn">${t("nas.hw.old")}</p></div>`;
  if (err) return html`<div class="card"><h3>${t("nas.tab.hardware")}</h3><p class="error">${err}</p></div>`;
  if (!h) return html`<${Spinner} />`;
  const healthCell = (d) => html`<td data-l=${t("nas.hw.health")}><button type="button" class=${"badge hbtn" + (d.health === "passed" ? " ok" : "")} title=${t("nas.hw.h.tip")} onClick=${() => setHd(d)}
      style=${d.health === "failed" ? "color:var(--danger);border-color:var(--danger)" : null}>${healthOf(d)}</button>
    ${d.standby ? html` <span class="muted small" title=${t("nas.hw.standbytip")}>${t("nas.hw.standby")}</span>` : ""}
    ${d.reallocated > 0 || d.pending > 0 ? html` <span class="warn small">${t("nas.hw.realloc")} ${d.reallocated || 0}/${d.pending || 0}</span>` : ""}
    ${d.media_errors > 0 ? html` <span class="warn small" title=${t("nas.hw.h.mediatip")}>${t("nas.hw.mediaerr")} ${d.media_errors}</span>` : ""}</td>`;
  // one group per controller, in the order of their first disk; disks without one (virtio) last.
  // An older keelnasd names no controllers: a flat list as before.
  const groups = [];
  for (const d of h.disks || []) {
    const k = d.controller ? d.controller.name : "";
    let g = groups.find((x) => x.k === k);
    if (!g) groups.push(g = { k, c: d.controller, disks: [] });
    g.disks.push(d);
  }
  groups.sort((a, b) => !a.k - !b.k);
  const grouped = groups.some((g) => g.k);
  return html`<div class="card"><div class="row-head"><h3>${t("nas.hw.disks")}</h3><${Info}>${t("nas.hw.what")}<//></div>
    <div class="table-wrap tall"><table class="data ports hw-disks nas-hw"><thead><tr>
      <th>${t("nas.hw.name")}</th><th>${t("nas.hw.model")}</th><th>${t("nas.hw.serial")}</th><th>${t("nas.hw.size")}</th><th>${t("nas.hw.storage")}</th><th>${t("nas.hw.health")}</th><th>${t("nas.hw.temp")}</th><th>${t("nas.hw.hours")}</th><th>${t("nas.hw.wear")}</th>
    </tr></thead><tbody>
    ${groups.map((g) => html`${grouped && html`<tr class="vgroup"><td colspan="9"><b>${g.c ? g.c.name : t("nas.hw.virtual")}</b>
        <span class="muted small"> ${[g.c && g.c.desc, g.c && g.c.pci, t("nas.hw.ndisks", g.disks.length)].filter(Boolean).join(" · ")}</span></td></tr>`}
      ${g.disks.map((d) => html`<tr>
      <td style=${grouped ? "padding-left:22px" : null}><b>${d.name}</b> <span class="muted small">${d.protocol || ""}${d.ssd ? " SSD" : ""}</span>
        ${d.burn_in && html` <span class="badge warn small">${d.burn_in.queued ? t("nas.hw.burnqueue") : t(d.burn_in.phase === "format" ? "nas.hw.burnformat" : "nas.hw.burning", Math.floor(d.burn_in.percent))}</span>`}</td>
      <td data-l=${t("nas.hw.model")}>${dash(d.model)}${d.firmware ? html` <span class="muted small">${d.firmware}</span>` : ""}</td>
      <td data-l=${t("nas.hw.serial")}>${dash(d.serial)}</td><td data-l=${t("nas.hw.size")}>${gb(d.size)}</td>
      <td data-l=${t("nas.hw.storage")}>${d.system ? html`<span class="muted">${t("nas.hw.system")}</span>` : dash(d.pool)}</td>
      ${healthCell(d)}
      <td data-l=${t("nas.hw.temp")}>${d.temperature > 0 ? d.temperature + " °C" : "–"}</td>
      <td data-l=${t("nas.hw.hours")}>${hoursOf(d.hours)}</td>
      <td data-l=${t("nas.hw.wear")} class=${d.wear >= 90 ? "warn" : ""}>${d.wear !== undefined ? d.wear + "%" : "–"}</td></tr>`)}`)}</tbody></table></div>
    <p class="muted small">${t("nas.hw.readat", fmtTime(h.read_at))}</p>
    ${hd && html`<${DiskHealth} key=${hd.name} d=${hd} path=${NB + "/hardware/disks/"} onClose=${() => setHd(null)} />`}
  </div>`;
}

// Searching a keelMail's archive inside its backups (keelMail docs/09 §4).
const isoDay = (d) => d.toISOString().slice(0, 10);

function ArchiveView({ b, e, onClose }) {
  const [m, setM] = useState(null);
  const path = NB + "/backups/" + encodeURIComponent(b.name) + "/archive/msg/" + encodeURIComponent(e.id) + "?snap=" + encodeURIComponent(e.snap);
  useEffect(() => { api("GET", path).then(setM).catch((x) => { toast(x.message, 8000); onClose(); }); }, []);
  const download = async () => {
    try {
      const r = await api("GET", path + "&eml=1");
      const bin = Uint8Array.from(atob(r.eml), (c) => c.charCodeAt(0));
      const a = document.createElement("a");
      a.href = URL.createObjectURL(new Blob([bin], { type: "message/rfc822" }));
      a.download = e.id + ".eml";
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 5000);
    } catch (x) { toast(x.message, 8000); }
  };
  return html`<${Dialog} title=${e.subject || t("nas.ar.nosubject")} onClose=${onClose} wide=${true}>
    <table class="data plain"><tbody>
      <tr><td class="muted">${t("nas.ar.time")}</td><td>${fmtTime(e.t)} · ${t("nas.ar.dir." + e.dir)}</td></tr>
      <tr><td class="muted">${t("nas.ar.from")}</td><td>${e.from}</td></tr>
      <tr><td class="muted">${t("nas.ar.to")}</td><td>${e.to.join(", ")}</td></tr>
      ${(e.att || []).length > 0 && html`<tr><td class="muted">${t("nas.ar.att")}</td><td>${e.att.join(", ")}</td></tr>`}
      <tr><td class="muted">${t("nas.ar.copy")}</td><td class="mono small">${e.snap}</td></tr>
    </tbody></table>
    ${!m ? html`<${Spinner} />` : html`<pre style="white-space:pre-wrap;word-break:break-word;max-height:50vh;overflow:auto;padding:10px;border:1px solid var(--line)">${m.text}</pre>`}
    <p><button class="btn" onClick=${download}>${t("nas.ar.eml")}</button></p>
  <//>`;
}

function ArchiveAudit({ onClose }) {
  const [l, setL] = useState(null);
  useEffect(() => { api("GET", NB + "/backups/archive-audit").then((r) => setL(r.audit)).catch((x) => toast(x.message, 8000)); }, []);
  const what = (a) => (typeof a.what === "string" ? a.what : Object.entries(a.what || {}).filter(([, v]) => v && v[0]).map(([k, v]) => k + "=" + v[0]).join(" "));
  return html`<${Dialog} title=${t("nas.ar.audit")} onClose=${onClose} wide=${true}>
    ${!l ? html`<${Spinner} />` : l.length === 0 ? html`<p class="muted">${t("nas.ar.noaudit")}</p>` : html`<div class="table-wrap tall"><table class="data plain">
      <tbody>${l.map((a) => html`<tr><td>${fmtTime(a.t)}</td><td>${a.who || a.via}</td><td>${t("nas.ar.a." + a.action)}</td><td class="mono small">${what(a)}</td></tr>`)}</tbody></table></div>`}
  <//>`;
}

function ArchiveSearch({ b, onClose }) {
  const now = new Date();
  const [q, setQ] = useState({ from: isoDay(new Date(now - 90 * 864e5)), to: isoDay(now), dir: "", sender: "", rcpt: "", subject: "", att: "", body: "" });
  const [r, setR] = useState(null);
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState(null);
  const [audit, setAudit] = useState(false);
  const go = async (ev) => {
    if (ev) ev.preventDefault();
    setBusy(true);
    const p = new URLSearchParams(Object.entries(q).filter(([, v]) => v !== ""));
    try { setR(await api("GET", NB + "/backups/" + encodeURIComponent(b.name) + "/archive?" + p)); } catch (x) { toast(x.message, 8000); }
    setBusy(false);
  };
  const f = (k) => ({ value: q[k], onInput: (e) => setQ({ ...q, [k]: e.target.value }) });
  return html`<${Dialog} title=${t("nas.ar.title", b.label_now || b.label || b.name)} onClose=${onClose} wide=${true}>
    <p class="muted small">${t("nas.ar.what")} <a href="javascript:void 0" onClick=${() => setAudit(true)}>${t("nas.ar.audit")}</a></p>
    <form onSubmit=${go} style="display:grid;grid-template-columns:repeat(auto-fill,minmax(200px,1fr));gap:6px 10px;align-items:end">
      <label>${t("nas.ar.from_d")}<input type="date" required ...${f("from")} /></label>
      <label>${t("nas.ar.to_d")}<input type="date" required ...${f("to")} /></label>
      <label>${t("nas.ar.dir")}<select value=${q.dir} onChange=${(e) => setQ({ ...q, dir: e.target.value })}>${["", "in", "out", "internal"].map((d) => html`<option value=${d}>${t("nas.ar.dir." + (d || "all"))}</option>`)}</select></label>
      <label>${t("nas.ar.from")}<input type="text" ...${f("sender")} /></label>
      <label>${t("nas.ar.to")}<input type="text" ...${f("rcpt")} /></label>
      <label>${t("nas.ar.subject")}<input type="text" ...${f("subject")} /></label>
      <label>${t("nas.ar.att")}<input type="text" placeholder="*" ...${f("att")} /></label>
      <label>${t("nas.ar.body")}<input type="text" ...${f("body")} /></label>
      <div><button class="primary" type="submit" disabled=${busy}>${busy ? t("nas.ar.searching") : t("nas.ar.search")}</button></div>
    </form>
    ${r && html`<p><b>${t("nas.ar.n", r.total)}</b>${r.total > r.results.length ? html` <span class="warn small">${t("nas.ar.more", r.results.length)}</span>` : ""}
      ${r.missing.length > 0 && html`<br /><span class="muted small">${t("nas.ar.missing", r.missing[0], r.missing[r.missing.length - 1])}</span>`}</p>
      ${r.results.length > 0 && html`<div class="table-wrap tall"><table class="data plain">
        <thead><tr><th>${t("nas.ar.time")}</th><th>${t("nas.ar.dir")}</th><th>${t("nas.ar.from")}</th><th>${t("nas.ar.to")}</th><th>${t("nas.ar.subject")}</th></tr></thead>
        <tbody>${r.results.map((e) => html`<tr style="cursor:pointer" onClick=${() => setOpen(e)}><td>${fmtTime(e.t)}</td><td>${t("nas.ar.dir." + e.dir)}</td>
          <td class="small">${e.from}</td><td class="small">${e.to.slice(0, 2).join(", ")}${e.to.length > 2 ? " +" + (e.to.length - 2) : ""}</td>
          <td>${e.subject || t("nas.ar.nosubject")}${(e.att || []).length ? " 📎" : ""}</td></tr>`)}</tbody></table></div>`}`}
    ${open && html`<${ArchiveView} b=${b} e=${open} onClose=${() => setOpen(null)} />`}
    ${audit && html`<${ArchiveAudit} onClose=${() => setAudit(false)} />`}
  <//>`;
}

// Fetching backups of other keel systems (keelMail, keelAuth …; keelNAS docs/08): the sources,
// fetch now, pause, the hour, how long keelNAS keeps them, the encryption key.
const hourUTC = (h) => String(h).padStart(2, "0") + ":00 UTC";

function BackupAdd({ pools, defHour, onClose, onDone }) {
  const [tok, setTok] = useState("");
  const [pool, setPool] = useState(pools[0] ? pools[0].name : "");
  const [hour, setHour] = useState(String(defHour));
  const save = async () => {
    const r = await api("POST", NB + "/backups", { token: tok.trim(), pool, hour: Number(hour) });
    toast(t("nas.bk.added", r.label || r.name));
    onDone();
  };
  return html`<${FormDialog} title=${t("nas.bk.add")} submit=${t("nas.bk.addgo")} onSubmit=${save} onClose=${onClose}>
    <label>${t("nas.bk.token")}<textarea rows="3" required spellcheck="false" class="mono" value=${tok} onInput=${(e) => setTok(e.target.value)}></textarea></label>
    <p class="muted small">${t("nas.bk.tokenhint")}</p>
    ${pools.length > 1 && html`<label>${t("nas.bk.pool")}<select value=${pool} onChange=${(e) => setPool(e.target.value)}>${pools.map((p, i) => html`<option value=${p.name}>${t("nas.storagen", i + 1)}</option>`)}</select></label>`}
    <label>${t("nas.bk.hour")}<select value=${hour} onChange=${(e) => setHour(e.target.value)}>${Array.from({ length: 24 }, (_, h) => html`<option value=${h}>${hourUTC(h)}</option>`)}</select></label>
    <p class="muted small">${t("nas.bk.hourhint")}</p>
  <//>`;
}

function BackupEdit({ b, defMax, onClose, onDone }) {
  const [hour, setHour] = useState(String(b.hour));
  const [tok, setTok] = useState("");
  const [max, setMax] = useState(String(b.max_gib || defMax));
  const save = async () => {
    const body = { hour: Number(hour) };
    if (tok.trim()) body.token = tok.trim();
    if (b.stream === "tar" && max !== "" && Number(max) !== (b.max_gib || defMax)) body.max_gib = Number(max);
    await api("PUT", NB + "/backups/" + encodeURIComponent(b.name), body);
    onDone();
  };
  return html`<${FormDialog} title=${b.label || b.name} submit=${t("nas.save")} onSubmit=${save} onClose=${onClose}>
    <label>${t("nas.bk.hour")}<select value=${hour} onChange=${(e) => setHour(e.target.value)}>${Array.from({ length: 24 }, (_, h) => html`<option value=${h}>${hourUTC(h)}</option>`)}</select></label>
    <label>${t("nas.bk.newtoken")}<textarea rows="3" spellcheck="false" class="mono" value=${tok} onInput=${(e) => setTok(e.target.value)}></textarea></label>
    <p class="muted small">${t("nas.bk.newtokenhint")}</p>
    ${b.stream === "tar" && html`<label>${t("nas.bk.max")}<input type="number" min="1" max="100000" value=${max} onInput=${(e) => setMax(e.target.value)} /></label>
      <p class="muted small">${t("nas.bk.maxhint")}</p>`}
  <//>`;
}

// A copy of a source without ZFS, taken out as one tar (docs/10 §3.5). keel must pass the
// download through as it comes: an older keel is told so by keelnasd (400).
function BackupDownload({ b, onClose }) {
  const [snap, setSnap] = useState(b.snapshots[b.snapshots.length - 1].name);
  const go = async () => {
    const q = "backups/" + encodeURIComponent(b.name) + "/download?snap=" + encodeURIComponent(snap);
    try { await api("GET", NB + "/" + q + "&probe=1"); } catch (e) { throw e.status === 400 ? new Error(t("nas.bk.dlold")) : e; }
    const a = document.createElement("a");
    a.href = new URL(q, import.meta.url).href;
    a.download = "";
    a.click();
    onClose();
  };
  return html`<${FormDialog} title=${t("nas.bk.dltitle", b.label_now || b.label || b.name)} submit=${t("nas.bk.download")} onSubmit=${go} onClose=${onClose}>
    <label>${t("nas.bk.dlsnap")}<select value=${snap} onChange=${(e) => setSnap(e.target.value)}>${b.snapshots.slice().reverse().map((x) => html`<option value=${x.name}>${fmtTime(x.time)} · ${x.name}</option>`)}</select></label>
    <p class="warn small">${t("nas.bk.dlnote")}</p>
  <//>`;
}

function BackupKeepForm({ keep, onClose, onDone }) {
  const [d, setD] = useState(String(keep.daily));
  const [m, setM] = useState(String(keep.monthly));
  const save = async () => { await api("PUT", NB + "/backups/keep", { daily: Number(d), monthly: Number(m) }); onDone(); };
  return html`<${FormDialog} title=${t("nas.bk.keep")} submit=${t("nas.save")} onSubmit=${save} onClose=${onClose}>
    <label>${t("nas.bk.keepd")}<input type="number" min="1" max="1000" required value=${d} onInput=${(e) => setD(e.target.value)} /></label>
    <label>${t("nas.bk.keepm")}<input type="number" min="0" max="1000" required value=${m} onInput=${(e) => setM(e.target.value)} /></label>
  <//>`;
}

function BackupKeyPut({ onClose, onDone }) {
  const [k, setK] = useState("");
  const save = async () => { await api("POST", NB + "/backups/key", { key: k }); toast(t("nas.bk.keyok")); onDone(); };
  return html`<${FormDialog} title=${t("nas.bk.lostkey")} submit=${t("nas.save")} onSubmit=${save} onClose=${onClose}>
    <label>${t("nas.bk.keyput")}<input class="mono" required pattern="[0-9a-fA-F]{64}" autocomplete="off" value=${k} onInput=${(e) => setK(e.target.value.trim())} /></label>
  <//>`;
}

function Backups({ admin, tick }) {
  const [d, setD] = useState(null);
  const [err, setErr] = useState(null);
  const [dlg, setDlg] = useState(null);
  const [pools, setPools] = useState([]);
  const [k, setK] = useState(0);
  const reload = () => setK((x) => x + 1);
  useEffect(() => {
    api("GET", NB + "/backups").then((r) => { setD(r); setErr(null); }).catch(setErr);
    api("GET", NB + "/status").then((r) => setPools(r.pools || [])).catch(() => {});
  }, [k, tick]);
  // while a fetch runs: read again every three seconds (progress, then the result)
  const busy = d && d.sources.some((b) => b.running);
  useEffect(() => {
    if (!busy) return undefined;
    const id = setInterval(reload, 3000);
    return () => clearInterval(id);
  }, [busy]);
  if (err) return html`<div class="card"><h3>${t("nas.tab.backups")}</h3><p class=${err.status === 404 ? "warn" : "error"}>${err.status === 404 ? t("nas.bk.old") : err.message}</p></div>`;
  if (!d) return html`<${Spinner} />`;
  const act = async (fn) => { try { await fn(); reload(); } catch (e) { toast(e.message, 8000); } };
  const fetchNow = (b) => act(async () => { await api("POST", NB + "/backups/" + encodeURIComponent(b.name) + "/fetch"); toast(t("nas.bk.fetching")); });
  const pause = (b) => act(() => api("PUT", NB + "/backups/" + encodeURIComponent(b.name), { paused: !b.paused }));
  const del = async (b) => {
    if (!await ask(t("nas.bk.delq", b.label || b.name))) return;
    const data = await ask(t("nas.bk.deldataq", gib(b.used)));
    act(() => api("DELETE", NB + "/backups/" + encodeURIComponent(b.name) + (data ? "?data=1" : "")));
  };
  const showKey = async () => {
    try { const r = await api("GET", NB + "/backups/key"); setDlg({ kind: "key", key: r.key }); } catch (e) { toast(e.message, 8000); }
  };
  const state = (b) => b.running ? html`<span class="badge">${t("nas.bk.running")}</span>${b.moved > 0 ? html` <span class="muted small">${(b.moved / 1048576).toFixed(1)} MiB</span>` : ""}`
    : b.paused ? html`<span class="badge">${t("nas.bk.paused")}</span>`
    : b.error ? html`<span class="badge" style="color:var(--danger);border-color:var(--danger)" title=${b.error}>${t("nas.bk.failed")}</span>`
    : b.last_at ? html`<span class="badge ok">${t("nas.bk.ok")}</span>` : html`<span class="badge">${t("nas.bk.never")}</span>`;
  const lost = d.key_lost || [];
  const reset = async () => {
    if (!await ask(t("nas.bk.lostresetq", lost.join(", ")))) return;
    act(() => api("POST", NB + "/backups/key/reset", { confirm: "discard" }));
  };
  return html`<div class="card"><${Head} title=${t("nas.tab.backups")} label=${admin && pools.length > 0 && t("nas.bk.add")} onNew=${() => setDlg({ kind: "add" })} />
    <p class="muted small">${t("nas.bk.what")}</p>
    ${lost.length > 0 && html`<div class="warn"><p>${t("nas.bk.lost", lost.join(", "))}</p>
      ${admin && html`<p><button class="btn primary" onClick=${() => setDlg({ kind: "keyput" })}>${t("nas.bk.lostkey")}</button>
        <button class="btn" onClick=${reset}>${t("nas.bk.lostreset")}</button></p>`}</div>`}
    ${pools.length === 0 && html`<p class="warn">${t("nas.bk.nopool")}</p>`}
    ${d.sources.length === 0 ? html`<p class="muted">${t("nas.bk.none")}</p>` : html`<div class="table-wrap"><table class="data plain">
      <thead><tr><th>${t("nas.bk.source")}</th><th>${t("nas.bk.state")}</th><th>${t("nas.bk.last")}</th><th>${t("nas.bk.copies")}</th><th>${t("nas.bk.size")}</th><th>${t("nas.bk.hour")}</th><th></th></tr></thead>
      <tbody>${d.sources.map((b) => html`<tr>
        <td><b>${b.label_now || b.label || b.name}</b> <span class="muted small">${b.kind} · ${b.host}</span></td>
        <td>${state(b)}${b.error && html`<div class="error small">${b.error}</div>`}</td>
        <td>${b.last_at ? html`${fmtTime(b.last_at)} <span class="muted small mono">${b.last_snap}</span>` : "–"}</td>
        <td>${b.snapshots.length}${b.snapshots.length > 0 && html` <span class="muted small">${t("nas.bk.oldest", fmtTime(b.snapshots[0].time))}</span>`}</td>
        <td>${gib(b.used)}</td><td>${hourUTC(b.hour)}</td>
        <td class="nowrap">${admin && html`<button class="btn" disabled=${b.running} onClick=${() => fetchNow(b)}>${t("nas.bk.now")}</button>
          <button class="btn" onClick=${() => pause(b)}>${t(b.paused ? "nas.bk.resume" : "nas.bk.pause")}</button>
          ${b.kind === "keelmail" && b.snapshots.length > 0 && html`<button class="btn" onClick=${() => setDlg({ kind: "archive", b })}>${t("nas.ar.open")}</button>`}
          ${b.stream === "tar" && b.snapshots.length > 0 && html`<button class="btn" onClick=${() => setDlg({ kind: "download", b })}>${t("nas.bk.download")}</button>`}
          <button class="btn" onClick=${() => setDlg({ kind: "edit", b })}>${t("nas.edit")}</button>
          <button class="btn" disabled=${b.running} onClick=${() => del(b)}>${t("nas.bk.delete")}</button>`}</td></tr>`)}</tbody></table></div>`}
    <p class="muted small">${t("nas.bk.keepnow", d.keep.daily, d.keep.monthly)}
      ${admin && html` <a href="javascript:void 0" onClick=${() => setDlg({ kind: "keep" })}>${t("nas.edit")}</a>`}</p>
    <p class="muted small">${t(d.key_set ? "nas.bk.keyset" : "nas.bk.keynone")}
      ${admin && d.key_set && html` <a href="javascript:void 0" onClick=${showKey}>${t("nas.bk.showkey")}</a>`}</p>
    ${dlg && dlg.kind === "add" && html`<${BackupAdd} pools=${pools} defHour=${d.default_hour} onClose=${() => setDlg(null)} onDone=${() => { setDlg(null); reload(); }} />`}
    ${dlg && dlg.kind === "download" && html`<${BackupDownload} b=${dlg.b} onClose=${() => setDlg(null)} />`}
    ${dlg && dlg.kind === "edit" && html`<${BackupEdit} b=${dlg.b} defMax=${d.default_max_gib || 50} onClose=${() => setDlg(null)} onDone=${() => { setDlg(null); reload(); }} />`}
    ${dlg && dlg.kind === "archive" && html`<${ArchiveSearch} b=${dlg.b} onClose=${() => setDlg(null)} />`}
    ${dlg && dlg.kind === "keep" && html`<${BackupKeepForm} keep=${d.keep} onClose=${() => setDlg(null)} onDone=${() => { setDlg(null); reload(); }} />`}
    ${dlg && dlg.kind === "keyput" && html`<${BackupKeyPut} onClose=${() => setDlg(null)} onDone=${() => { setDlg(null); reload(); }} />`}
    ${dlg && dlg.kind === "key" && html`<${Dialog} title=${t("nas.bk.key")} onClose=${() => setDlg(null)}>
      <p class="mono" style="word-break:break-all;user-select:all">${dlg.key}</p><p class="warn small">${t("nas.bk.keynote")}</p><//>`}
  </div>`;
}

// Moving data from another keelNAS (keelNAS docs/09). The target fetches; the source only opens
// a read-only port while it has a token. One entry, two ways: everything (mode 1, zfs send,
// §4) and picked files (mode 2, file by file from a snapshot, §5 and §6). The task list shows both.

// moveModes: the ways a move can go; soon = shown but not offered yet.
const moveModes = [{ k: "all", soon: false }, { k: "files", soon: false }];
const mvState = (m) => (m.running && m.state !== "running" ? "running" : m.state);
const mvBadge = (m) => {
  const s = mvState(m);
  const cls = s === "done" || s === "received" ? " ok" : "";
  const st = s === "failed" ? "color:var(--danger);border-color:var(--danger)" : "";
  return html`<span class=${"badge" + cls} style=${st}>${tr("nas.mv.s." + s, s)}</span>${s === "running" && m.phase ? html` <span class="muted small">${tr("nas.mv.p." + m.phase, m.phase)}</span>` : ""}`;
};
const mvPct = (b, e) => (e > 0 ? Math.min(100, (100 * b) / e) : 0);
const mvAmount = (b, e) => (e > 0 ? t("nas.mv.of", gib(b), gib(e)) : gib(b));
// mvMsg: a message of keelnasd ({code, args, text}: plan problems and notes, task notes, check
// lines) in the page's words for its code, the English text for a code the page does not know
const mvMsg = (x) => (!x ? "" : typeof x === "string" ? x : x.code ? tr("nas.mv.msg." + x.code, x.text, ...(x.args || [])) : x.text);
const mvErr = (m) => (m.error_msg ? mvMsg(m.error_msg) : m.error);
// mvList: a list that may be long scrolls inside the dialog (its buttons stay in reach)
const mvList = "max-height:14em;overflow:auto";
const mvKind = (it) => (it.share ? t("nas.mv.kind.share", it.share) : it.lun ? t("nas.mv.kind.lun", it.lun) : t("nas.mv.kind.none"));

// MoveTokenNew: a token for another keelNAS; the line comes back once (onLine).
function MoveTokenNew({ onLine, onClose }) {
  const [allow, setAllow] = useState("");
  const [host, setHost] = useState("");
  const save = async () => {
    const r = await api("POST", NB + "/move/tokens", { allow: allow.trim(), host: host.trim() });
    onLine(r.token);
  };
  return html`<${FormDialog} title=${t("nas.mv.newtok")} submit=${t("nas.mv.make")} onSubmit=${save} onClose=${onClose}>
    <label>${t("nas.mv.allow")}<input class="mono" autocomplete="off" value=${allow} onInput=${(e) => setAllow(e.target.value)} /></label>
    <p class="muted small">${t("nas.mv.allowhint")}</p>
    <label>${t("nas.mv.host")}<input class="mono" autocomplete="off" value=${host} onInput=${(e) => setHost(e.target.value)} /></label>
    <p class="muted small">${t("nas.mv.hosthint")}</p>
  <//>`;
}

// MoveTokenLine: the new line, once, with a copy button.
function MoveTokenLine({ line, onClose }) {
  const copy = () => {
    if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(line).then(() => toast(t("nas.mv.copied"))).catch(() => toast(t("nas.mv.copyhand"), 8000));
    else toast(t("nas.mv.copyhand"), 8000); // a page over plain http has no clipboard
  };
  return html`<${Dialog} title=${t("nas.mv.line")} onClose=${onClose} wide=${true}><div class="stack">
    <p class="mono small mv-line" style="word-break:break-all;user-select:all">${line}</p>
    <div class="actions"><button type="button" class="primary" data-focus onClick=${copy}>${t("nas.mv.copy")}</button></div>
    <p class="warn small">${t("nas.mv.lineonce")}</p>
    <p class="muted small">${t("nas.mv.linewhere")}</p></div><//>`;
}

// MoveSource: this keelNAS as the source: its tokens and its port.
function MoveSource({ admin, tick }) {
  const [d, setD] = useState(null);
  const [err, setErr] = useState(null);
  const [dlg, setDlg] = useState(null);
  const [k, setK] = useState(0);
  const reload = () => setK((x) => x + 1);
  useEffect(() => { api("GET", NB + "/move/tokens").then((r) => { setD(r); setErr(null); }).catch(setErr); }, [k, tick]);
  if (err) return html`<div class="card"><h3>${t("nas.mv.src")}</h3><p class=${err.status === 404 ? "warn" : "error"}>${err.status === 404 ? t("nas.mv.old") : err.message}</p></div>`;
  if (!d) return html`<${Spinner} />`;
  const toks = d.tokens || [];
  const revoke = async (x) => {
    if (!await ask(t("nas.mv.revokeq", x.id))) return;
    try { await api("DELETE", NB + "/move/tokens/" + enc(x.id)); reload(); } catch (e) { fail(e); }
  };
  const port = d.listening ? d.listening.replace(/^.*:/, "") : d.port;
  return html`<div class="card"><${Head} title=${t("nas.mv.src")} label=${admin && t("nas.mv.newtok")} onNew=${() => setDlg({ kind: "new" })} />
    <p class="muted small">${t("nas.mv.srcwhat")}</p>
    <${SyncServed} tick=${tick} />
    <p class="small mv-port">${d.listening ? html`<span class="badge ok">${t("nas.mv.openb")}</span> ${t("nas.mv.listening", port)}`
      : toks.length > 0 ? html`<span class="badge" style="color:var(--danger);border-color:var(--danger)">${t("nas.mv.closedb")}</span> ${t("nas.mv.notlistening", port)}`
      : html`<span class="badge">${t("nas.mv.closedb")}</span> ${t("nas.mv.closed", port)}`}</p>
    ${toks.length === 0 ? html`<p class="muted">${t("nas.mv.notok")}</p>` : html`<div class="table-wrap"><table class="data plain">
      <thead><tr><th>${t("nas.mv.tokid")}</th><th>${t("nas.mv.host")}</th><th>${t("nas.mv.allow")}</th><th>${t("nas.mv.created")}</th><th></th></tr></thead>
      <tbody>${toks.map((x) => html`<tr><td class="mono">${x.id}</td><td class="mono">${x.host}</td><td class="mono">${x.allow || html`<span class="muted">${t("nas.mv.any")}</span>`}</td>
        <td>${fmtTime(x.created)}</td><td>${admin && html`<button class="btn danger" onClick=${() => revoke(x)}>${t("nas.mv.revoke")}</button>`}</td></tr>`)}</tbody></table></div>`}
    ${dlg && dlg.kind === "new" && html`<${MoveTokenNew} onLine=${(line) => { setDlg({ kind: "line", line }); reload(); }}
      onClose=${() => setDlg((x) => (x && x.kind === "new" ? null : x))} />`}
    ${dlg && dlg.kind === "line" && html`<${MoveTokenLine} line=${dlg.line} onClose=${() => setDlg(null)} />`}
  </div>`;
}

// MovePlanView: what POST /v1/move/plan said: the amounts, the problems by kind, the people.
const mvProbGroup = (k) => (k === "dataset" || k === "share" || k === "iscsi" ? "clash" : k === "uid" || k === "gid" || k === "space" ? k : "other");
function MovePlanView({ p }) {
  const probs = p.problems || [];
  const groups = ["clash", "uid", "gid", "space", "other"].map((g) => [g, probs.filter((x) => mvProbGroup(x.kind) === g)]).filter(([, l]) => l.length > 0);
  const pw = p.passwords_needed || [], notes = p.notes || [], nt = p.not_taken || [];
  return html`<div class="stack mv-plan">
    <p class="small">${t("nas.mv.est", gib(p.estimate), gib(p.need), gib(p.free))}${p.missing > 0 ? html` · <b class="error">${t("nas.mv.missing", gib(p.missing))}</b>` : ""}</p>
    ${(p.items || []).length > 0 && html`<div class="table-wrap"><table class="data plain">
      <thead><tr><th>${t("nas.mv.from")}</th><th>${t("nas.mv.to")}</th><th>${t("nas.mv.what")}</th><th>${t("nas.mv.snaps")}</th><th>${t("nas.mv.size")}</th></tr></thead>
      <tbody>${p.items.map((it) => html`<tr><td class="mono small">${it.source}</td><td class="mono small">${it.target}</td><td>${mvKind(it)}</td>
        <td>${t("nas.mv.nsnaps", (it.snaps || []).length)}</td><td>${gib(it.estimate)}</td></tr>`)}</tbody></table></div>`}
    ${groups.map(([g, l]) => html`<div class="error mv-prob"><b class="small">${t("nas.mv.prob." + g)}</b>
      <ul class="small" style=${mvList}>${l.map((x) => html`<li>${x.item ? html`<span class="mono">${x.item}</span>: ` : ""}${mvMsg(x)}</li>`)}</ul></div>`)}
    ${p.remap && html`<${MoveRemapTable} r=${p.remap} n=${p.remap_datasets} />`}
    ${p.ok && html`<p class="small"><span class="badge ok">${t("nas.mv.okb")}</span> ${t("nas.mv.ok")}</p>`}
    ${pw.length > 0 && html`<p class="warn small">${t("nas.mv.pwlist", pw.join(", "))}</p>`}
    ${notes.length > 0 && html`<div class="muted small"><b>${t("nas.mv.notes")}</b><ul style=${mvList}>${notes.map((n) => html`<li>${mvMsg(n)}</li>`)}</ul></div>`}
    ${nt.length > 0 && html`<p class="muted small">${t("nas.mv.nottaken", nt.join(", "))}</p>`}
  </div>`;
}

// MoveRemapTable: the numbers the remap gives (name, there → here); r: {users, groups}.
function MoveRemapTable({ r, n }) {
  const rows = [...(r.users || []).map((x) => ({ ...x, g: false })), ...(r.groups || []).map((x) => ({ ...x, g: true }))];
  if (rows.length === 0) return html`<p class="muted small mv-remap">${t("nas.mv.remapnone")}</p>`;
  return html`<div class="mv-remap"><b class="small">${t("nas.mv.remapmap", n)}</b>
    <div class="table-wrap" style=${mvList}><table class="data plain">
      <thead><tr><th>${t("nas.mv.remapname")}</th><th></th><th>${t("nas.mv.remapthere")}</th><th></th><th>${t("nas.mv.remaphere")}</th><th></th></tr></thead>
      <tbody>${rows.map((x) => html`<tr><td><b>${x.name}</b></td><td class="muted small">${t(x.g ? "nas.mv.remapgroup" : "nas.mv.remapuser")}</td>
        <td class="mono">${x.from}</td><td>→</td><td class="mono">${x.to}</td><td class="muted small">${t(x.new ? "nas.mv.remapnew" : "nas.mv.remapold")}</td></tr>`)}</tbody></table></div></div>`;
}

// MoveAll: mode 1 (docs/09 §4.1): which datasets, which snapshots, renames, the storage here;
// Check asks the plan, Start sends the same request (and only that one, unchanged since).
function MoveAll({ token, pair, pools, onStarted }) {
  const ds = pair.info.datasets || [];
  const def = new Set(pair.default || []);
  const shared = ds.filter((x) => def.has(x.name)), other = ds.filter((x) => !def.has(x.name));
  const [on, setOn] = useState(() => Object.fromEntries(ds.map((x) => [x.name, def.has(x.name)])));
  const [ren, setRen] = useState({});
  const [snaps, setSnaps] = useState("all");
  const [pick, setPick] = useState(() => Object.fromEntries(ds.map((x) => [x.name, (x.snapshots || []).map((s) => s.name)])));
  const [pool, setPool] = useState(pools[0] ? pools[0].name : "");
  const [remap, setRemap] = useState(false); // 搬完后改属主 (§11.9)
  const [plan, setPlan] = useState(null); // {req (as sent), p}
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const req = () => ({ token, pool, remap, items: ds.filter((x) => on[x.name]).map((x) => {
    const it = { dataset: x.name, snapshots: snaps };
    if (snaps === "pick") it.pick = pick[x.name] || [];
    if ((ren[x.name] || "").trim()) it.rename = ren[x.name].trim();
    return it;
  }) });
  const cur = JSON.stringify(req());
  const fresh = !!plan && plan.req === cur;
  const none = !ds.some((x) => on[x.name]);
  const run = async (start, body) => {
    const b = body || cur;
    setBusy(true); setErr("");
    try {
      if (start) onStarted(await api("POST", NB + "/moves", JSON.parse(b)));
      else setPlan({ req: b, p: await api("POST", NB + "/move/plan", JSON.parse(b)) });
    } catch (e) { setErr(e.message); } finally { setBusy(false); }
  };
  // the tick shows when the check found clashes remap takes away (or while it is on); ticking
  // checks again at once, so the map shows
  const showRemap = remap || (fresh && plan.p.remap_possible);
  const tickRemap = (v) => { setRemap(v); run(false, JSON.stringify({ ...JSON.parse(cur), remap: v })); };
  const row = (x) => html`<tr>
    <td><label class="check"><input type="checkbox" checked=${!!on[x.name]} onChange=${(e) => { const v = e.target.checked; setOn((o) => ({ ...o, [x.name]: v })); }} /> <span class="mono small">${x.name}</span></label></td>
    <td>${x.share ? t("nas.mv.kind.share", x.share) : x.lun ? t("nas.mv.kind.lun", x.lun) : t("nas.mv.kind.none")}</td>
    <td>${gib(x.used)}</td><td>${(x.snapshots || []).length}</td>
    <td>${on[x.name] && html`<input class="mono" style="width:12em" pattern=${namePattern} title=${t("nas.namehint")} placeholder=${lastSeg(x.name)} aria-label=${t("nas.mv.rename")}
      value=${ren[x.name] || ""} onInput=${(e) => { const v = e.target.value; setRen((r) => ({ ...r, [x.name]: v })); }} />`}</td></tr>`;
  const togglePick = (n, s, v) => setPick((p) => ({ ...p, [n]: v ? [...(p[n] || []), s] : (p[n] || []).filter((y) => y !== s) }));
  return html`<div class="stack">
    <div class="table-wrap"><table class="data plain mv-ds">
      <thead><tr><th>${t("nas.mv.ds")}</th><th>${t("nas.mv.what")}</th><th>${t("nas.used")}</th><th>${t("nas.mv.snaps")}</th><th>${t("nas.mv.rename")}</th></tr></thead>
      <tbody>${shared.map(row)}
        ${other.length > 0 && html`<tr><td colspan="5" class="muted small">${t("nas.mv.unshared")}</td></tr>`}
        ${other.map(row)}</tbody></table></div>
    <p class="muted small">${t("nas.mv.renamehint")}</p>
    <div><b class="small">${t("nas.mv.snaps")}</b>
      <div class="actions">${["all", "none", "pick"].map((m) => html`<label class="check"><input type="radio" name="mvsnaps" value=${m} checked=${snaps === m} onChange=${() => setSnaps(m)} /> ${t("nas.mv.s" + m)}</label>`)}</div>
      <p class="muted small">${t("nas.mv.snote")}</p></div>
    ${snaps === "pick" && ds.filter((x) => on[x.name]).map((x) => { const l = x.snapshots || []; const have = new Set(pick[x.name] || []);
      return html`<details class="mv-pick"><summary><span class="mono small">${x.name}</span> <span class="muted small">${t("nas.mv.npicked", l.filter((s) => have.has(s.name)).length, l.length)}</span></summary>
        ${l.length === 0 ? html`<p class="muted small">${t("nas.nosnaps")}</p>` : html`<div class="table-wrap tall"><table class="data plain">
          <thead><tr><th></th><th>${t("nas.snaptime")}</th><th>${t("nas.snapclass")}</th><th>${t("nas.used")}</th></tr></thead>
          <tbody>${l.map((s) => html`<tr><td><input type="checkbox" aria-label=${s.name} checked=${have.has(s.name)} onChange=${(e) => togglePick(x.name, s.name, e.target.checked)} /></td>
            <td title=${s.name}>${fmtTime(s.time)}</td><td>${tr("nas.class." + s.class, s.class)}</td><td>${gib(s.used)}</td></tr>`)}</tbody></table></div>`}</details>`; })}
    ${pools.length > 1 && html`<label>${t("nas.mv.pool")}<select value=${pool} onChange=${(e) => setPool(e.target.value)}>${pools.map((p, i) => html`<option value=${p.name}>${t("nas.storagen", i + 1)}</option>`)}</select></label>`}
    ${plan && !fresh && html`<p class="muted small">${t("nas.mv.stale")}</p>`}
    ${showRemap && html`<div class="mv-remaptick"><label class="check"><input type="checkbox" checked=${remap} disabled=${busy} onChange=${(e) => tickRemap(e.target.checked)} /> <b>${t("nas.mv.remap")}</b></label>
      <p class="muted small">${t("nas.mv.remaphint")}</p></div>`}
    ${fresh && html`<${MovePlanView} p=${plan.p} />`}
    ${err && html`<p class="error">${err}</p>`}
    <div class="actions"><button type="button" class=${fresh && plan.p.ok ? "btn" : "primary"} disabled=${busy || none} onClick=${() => run(false)}>${t("nas.mv.check")}</button>
      <button type="button" class=${fresh && plan.p.ok ? "primary" : "btn"} disabled=${busy || !fresh || !plan.p.ok} onClick=${() => run(true)}>${t("nas.mv.start")}</button>
      ${busy && html`<${Spinner} small=${true} />`}</div>
  </div>`;
}

// ---- mode 2: picked files (docs/09 §5, §6) ----
// The task is made when a share is chosen ("selecting": the source has its snapshot and counts
// the sizes); its view is the tree until it starts, then the items, the check and the changes.

const mvRows = 200; // rows of one folder shown at once (a folder lists up to 5000)
const mvShow = 100; // entries of one class of changes shown
const mvUnder = (x, d) => x === d || x.startsWith(d + "/");
// mvPickNotes: the notes of a selection or a task; the picked items already in the share here
// (pick.over) are shown in a block of their own, the do-not-change note (pick.keep) in the
// page's words where it belongs
function mvPickNotes(notes) {
  const over = [], other = [];
  for (const n of notes || []) {
    if (n.code === "pick.over") over.push({ path: n.args[0], share: n.args[1] });
    else if (n.code !== "pick.keep") other.push(n);
  }
  return { over, other };
}
const mvNeed = (b) => b + Math.floor(b / 20);
const mvSrcShare = (p) => (p.src_share ? p.src_share.name : lastSeg(p.dataset));
// mvEntrySize: [bytes, files] of a tree entry; null while the source counts it
const mvEntrySize = (e) => (e.dir && !e.link ? (e.counting || e.tree_size == null ? null : [e.tree_size, e.tree_files]) : [e.size, 1]);

// MovePickShare: mode 2's first step in the new-move dialog: one share of the source.
function MovePickShare({ token, pair, onStarted }) {
  const fs = (pair.info.datasets || []).filter((x) => (x.type || "filesystem") === "filesystem");
  const shared = fs.filter((x) => x.share), other = fs.filter((x) => !x.share);
  const [ds, setDs] = useState((shared[0] || other[0] || {}).name || "");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const go = async () => {
    setBusy(true); setErr("");
    try { const r = await api("POST", NB + "/moves/pick", { token, dataset: ds }); onStarted(r.move); } catch (e) { setErr(e.message); setBusy(false); }
  };
  const row = (x) => html`<tr><td><label class="check"><input type="radio" name="mvpickds" checked=${ds === x.name} onChange=${() => setDs(x.name)} />
      ${" "}${x.share ? html`<b>${x.share}</b>` : html`<span class="mono small">${x.name}</span>`}</label></td>
    <td>${x.share ? t("nas.mv.kind.share", x.share) : t("nas.mv.kind.none")}</td><td>${gib(x.used)}</td></tr>`;
  if (fs.length === 0) return html`<p class="muted">${t("nas.mv.f.noshare")}</p>`;
  return html`<div class="stack">
    <div class="table-wrap"><table class="data plain mv-pickds">
      <thead><tr><th>${t("nas.mv.f.sharethere")}</th><th>${t("nas.mv.what")}</th><th>${t("nas.used")}</th></tr></thead>
      <tbody>${shared.map(row)}${other.length > 0 && html`<tr><td colspan="3" class="muted small">${t("nas.mv.unshared")}</td></tr>`}${other.map(row)}</tbody></table></div>
    <p class="muted small">${t("nas.mv.f.pickhint")}</p>
    ${err && html`<p class="error">${err}</p>`}
    <div class="actions"><button type="button" class="primary" disabled=${busy || !ds} onClick=${go}>${t("nas.mv.f.open")}</button>${busy && html`<${Spinner} small=${true} />`}</div>
  </div>`;
}

// MovePickPlan: what POST …/plan said for a selection: amounts, items, problems by kind, and
// the picked items already in the share here (to be confirmed before the start).
const mvPickGroup = (k) => (k === "dataset" ? "share" : ["counting", "space", "share", "owner"].includes(k) ? k : "item");
function MovePickPlan({ p, sure, onSure }) {
  const probs = p.problems || [];
  const groups = ["counting", "space", "share", "owner", "item"].map((g) => [g, probs.filter((x) => mvPickGroup(x.kind) === g)]).filter(([, l]) => l.length > 0);
  const { over, other } = mvPickNotes(p.notes);
  return html`<div class="stack mv-plan">
    <p class="small">${t("nas.mv.f.est", gib(p.selected), gib(p.need), gib(p.free))}${p.missing > 0 ? html` · <b class="error">${t("nas.mv.missing", gib(p.missing))}</b>` : ""}</p>
    <p class="small">${p.new_share ? t("nas.mv.f.tonew", p.share) : t("nas.mv.f.toold", p.share)}${p.owner ? " · " + t("nas.mv.f.ownerline", p.owner) : ""}</p>
    ${(p.items || []).length > 0 && html`<div class="table-wrap"><table class="data plain">
      <thead><tr><th>${t("nas.mv.f.item")}</th><th>${t("nas.mv.what")}</th><th>${t("nas.mv.f.size")}</th><th>${t("nas.mv.f.files")}</th></tr></thead>
      <tbody>${p.items.map((it) => html`<tr><td class="mono small">${it.path}</td><td>${t(it.dir ? "nas.mv.f.dir" : "nas.mv.f.file")}</td><td>${gib(it.size)}</td><td>${it.files}</td></tr>`)}</tbody></table></div>`}
    ${groups.map(([g, l]) => html`<div class="error mv-prob"><b class="small">${t("nas.mv.f.prob." + g)}</b>
      <ul class="small" style=${mvList}>${l.map((x) => html`<li>${x.item && g !== "space" ? html`<span class="mono">${x.item}</span>: ` : ""}${mvMsg(x)}</li>`)}</ul></div>`)}
    ${over.length > 0 && html`<div class="warn mv-over"><b class="small">${t("nas.mv.f.over", over[0].share)}</b>
      <ul class="small" style=${mvList}>${over.map((x) => html`<li class="mono">${x.path}</li>`)}</ul>
      <label class="check small"><input type="checkbox" checked=${sure} onChange=${(e) => onSure(e.target.checked)} /> ${t("nas.mv.f.oversure")}</label></div>`}
    ${p.ok && html`<p class="small"><span class="badge ok">${t("nas.mv.okb")}</span> ${t("nas.mv.f.ok")}</p>`}
    ${other.length > 0 && html`<div class="muted small"><b>${t("nas.mv.notes")}</b><ul style=${mvList}>${other.map((n) => html`<li>${mvMsg(n)}</li>`)}</ul></div>`}
  </div>`;
}

// MoveSelect: the source snapshot's tree, read one folder at a time (GET …/tree), with sizes
// read again every 3 seconds while the source counts; ticks; the share here and the owner for
// files whose owner is not a user here; Check (plan) and Start send the same request.
function MoveSelect({ m, pools, onStarted, onAct }) {
  const p = m.pick;
  const base = NB + "/moves/" + enc(m.id);
  const src = mvSrcShare(p);
  const [lv, setLv] = useState({}); // folder ("" = the top) -> GET tree's answer
  const [open, setOpen] = useState({});
  const [shown, setShown] = useState({}); // folder -> rows shown
  const [sel, setSel] = useState([]);
  const [here, setHere] = useState(null); // {shares, users}
  const [tgt, setTgt] = useState(null); // an existing share here, "" = a new one; null until here is read
  const [name, setName] = useState(src);
  const [pool, setPool] = useState(pools[0] ? pools[0].name : "");
  const [owner, setOwner] = useState(null); // null: the default for the target
  const [free, setFree] = useState(null);
  const [plan, setPlan] = useState(null); // {req, p}
  const [sure, setSure] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const load = (path) => api("GET", base + "/tree?path=" + enc(path)).then((r) => setLv((x) => ({ ...x, [path]: r }))).catch((e) => setErr(e.message));
  useEffect(() => {
    load("");
    Promise.all([api("GET", NB + "/shares"), api("GET", NB + "/users")]).then(([s, u]) => {
      const shares = s.shares || [];
      const users = [...(u.users || []).map((x) => x.name), ...(u.synced || []).map((x) => x.name)];
      setHere({ shares, users });
      setTgt(shares.some((x) => x.name === src) ? src : "");
    }).catch((e) => setErr(e.message));
  }, []);
  const counting = Object.values(lv).some((r) => r.counting);
  useEffect(() => {
    if (!counting) return undefined;
    const id = setTimeout(() => Object.keys(lv).filter((k) => lv[k].counting).forEach(load), 3000);
    return () => clearTimeout(id);
  }, [lv]);
  const share = tgt === null ? "" : tgt || name.trim();
  const tkey = JSON.stringify([share, tgt ? "" : pool]);
  useEffect(() => { // what is free where the files go: the plan of nothing says it
    if (tgt === null || !share) { setFree(null); return undefined; }
    const id = setTimeout(() => api("POST", base + "/plan", { paths: [], share, pool: tgt ? "" : pool, owner: "" }).then((r) => setFree(r.free)).catch(() => setFree(null)), 300);
    return () => clearTimeout(id);
  }, [tkey]);
  if (err && !lv[""]) return html`<p class="error">${err}</p>`;
  if (!lv[""] || !here) return html`<${Spinner} />`;
  // the owner by default, as keelnasd takes it: an existing share's first user with write
  // access; for a new share the first user of the source share's list who is here too
  const isUser = (n) => !n.startsWith("@") && here.users.includes(n);
  const sh = here.shares.find((x) => x.name === tgt);
  const defOwner = (sh ? [...(sh.rw || []), ...(sh.managers || [])] : (p.src_share && p.src_share.rw) || []).find(isUser) || "";
  const own = owner === null ? defOwner : owner;
  const entry = (x) => { const k = x.lastIndexOf("/"); const r = lv[k < 0 ? "" : x.slice(0, k)]; return r && (r.entries || []).find((e) => e.name === x.slice(k + 1)); };
  const sizes = sel.map((x) => { const e = entry(x); return e ? mvEntrySize(e) : null; });
  const sum = sizes.reduce((a, v) => a + (v ? v[0] : 0), 0);
  const unknown = sizes.some((v) => !v);
  const ticked = (x) => sel.some((s) => mvUnder(x, s));
  const tick = (x, on) => setSel((l) => (on ? [...l.filter((y) => !mvUnder(y, x)), x] : l.filter((y) => y !== x)));
  const toggle = (x) => { setOpen((o) => ({ ...o, [x]: !o[x] })); if (!lv[x]) load(x); };
  const pad = (d) => "padding-left:" + (4 + d * 18) + "px";
  const rows = (path, depth) => {
    const r = lv[path];
    if (!r) return [html`<tr><td colspan="4" style=${pad(depth)}><${Spinner} small=${true} /></td></tr>`];
    const es = r.entries || [];
    const n = shown[path] || mvRows;
    const out = [];
    if (es.length === 0) out.push(html`<tr><td colspan="4" class="muted small" style=${pad(depth + 1)}>${t("nas.mv.f.empty")}</td></tr>`);
    const above = path !== "" && ticked(path);
    for (const e of es.slice(0, n)) {
      const x = path ? path + "/" + e.name : e.name;
      const dir = e.dir && !e.link;
      const v = mvEntrySize(e);
      out.push(html`<tr key=${x}><td style=${pad(depth)}><span class="nowrap">
          ${dir ? html`<button type="button" class="linklike mv-exp" aria-label=${e.name} onClick=${() => toggle(x)}>${open[x] ? "▾" : "▸"}</button>` : html`<span class="mv-exp"></span>`}
          <input type="checkbox" aria-label=${x} checked=${ticked(x)} disabled=${above} title=${above ? t("nas.mv.f.included") : ""} onChange=${(ev) => tick(x, ev.target.checked)} />
          ${" "}${dir ? html`<button type="button" class="linklike" onClick=${() => toggle(x)}>${e.name}/</button>` : e.name}${e.link ? html` <span class="muted small">${t("nas.mv.f.link")}</span>` : ""}</span></td>
        <td class="num">${v ? gib(v[0]) : html`<span class="muted">${t("nas.mv.f.counting")}</span>`}</td><td class="num">${dir && v ? v[1] : ""}</td><td class="small">${fmtTime(e.mtime)}</td></tr>`);
      if (dir && open[x]) out.push(...rows(x, depth + 1));
    }
    if (es.length > n) out.push(html`<tr><td colspan="4" style=${pad(depth + 1)}><button type="button" class="linklike small" onClick=${() => setShown((s) => ({ ...s, [path]: n + mvRows }))}>${t("nas.mv.f.more", Math.min(mvRows, es.length - n), es.length - n)}</button></td></tr>`);
    if (r.truncated) out.push(html`<tr><td colspan="4" class="muted small" style=${pad(depth + 1)}>${t("nas.mv.f.trunc", es.length)}</td></tr>`);
    return out;
  };
  const req = { paths: [...sel].sort(), share, pool: tgt ? "" : pool, owner: own };
  const cur = JSON.stringify(req);
  const fresh = !!plan && plan.req === cur;
  const over = fresh ? mvPickNotes(plan.p.notes).over : [];
  const run = async (start) => {
    setBusy(true); setErr("");
    try {
      if (start) onStarted(await api("POST", base + "/start", JSON.parse(cur)));
      else { const r = await api("POST", base + "/plan", JSON.parse(cur)); setPlan({ req: cur, p: r }); setSure(false); }
    } catch (e) { setErr(e.message); } finally { setBusy(false); }
  };
  const need = mvNeed(sum);
  const short = !unknown && free !== null && need > free;
  const canStart = fresh && plan.p.ok && (over.length === 0 || sure);
  return html`<div class="stack mv-select">
    <p class="small">${t("nas.mv.f.from", src, m.source.name)} <span class="muted">· ${m.source.host}:${m.source.port}</span></p>
    <p class="muted small">${t("nas.mv.f.tickhint")}</p>
    <div class="table-wrap tall"><table class="data plain mv-tree">
      <thead><tr><th>${t("nas.mv.f.name")}</th><th class="num">${t("nas.mv.f.size")}</th><th class="num">${t("nas.mv.f.files")}</th><th>${t("nas.mv.f.modified")}</th></tr></thead>
      <tbody>${rows("", 0)}</tbody></table></div>
    <p class=${"small mv-sum" + (short ? " error" : "")}>${t("nas.mv.f.line", unknown ? t("nas.mv.f.counting") : gib(sum), free === null ? "–" : gib(free), unknown ? "–" : gib(need))}</p>
    <div class="actions">
      <label>${t("nas.mv.f.into")}<select value=${tgt} onChange=${(e) => { setTgt(e.target.value); setOwner(null); }}>
        <option value="">${t("nas.mv.f.newshare")}</option>${here.shares.map((x) => html`<option value=${x.name}>${x.name}</option>`)}</select></label>
      ${tgt === "" && html`<label>${t("nas.mv.f.newname")}<input class="mono" style="width:12em" required pattern=${sharePattern} title=${t("nas.sharenamehint")} value=${name} onInput=${(e) => setName(e.target.value)} /></label>`}
      ${tgt === "" && pools.length > 1 && html`<label>${t("nas.mv.pool")}<select value=${pool} onChange=${(e) => setPool(e.target.value)}>${pools.map((x, i) => html`<option value=${x.name}>${t("nas.storagen", i + 1)}</option>`)}</select></label>`}
      <label>${t("nas.mv.f.owner")}<select value=${own} onChange=${(e) => setOwner(e.target.value)}>
        ${own === "" && html`<option value="">${t("nas.mv.f.choose")}</option>`}${here.users.map((u) => html`<option value=${u}>${u}</option>`)}</select></label></div>
    <p class="muted small">${t("nas.mv.f.ownerhint")}</p>
    ${plan && !fresh && html`<p class="muted small">${t("nas.mv.stale")}</p>`}
    ${fresh && html`<${MovePickPlan} p=${plan.p} sure=${sure} onSure=${setSure} />`}
    ${err && html`<p class="error">${err}</p>`}
    <div class="actions"><button type="button" class=${canStart ? "btn" : "primary"} disabled=${busy || sel.length === 0 || !share} onClick=${() => run(false)}>${t("nas.mv.check")}</button>
      <button type="button" class=${canStart ? "primary" : "btn"} disabled=${busy || !canStart} onClick=${() => run(true)}>${t("nas.mv.start")}</button>
      ${busy && html`<${Spinner} small=${true} />`}</div>
    <p class="muted small">${t("nas.mv.f.keepopen")}</p>
    ${onAct && html`<div class="actions"><${MoveActs} m=${m} onAct=${onAct} /></div>`}
  </div>`;
}

// MoveChanges: what changed on the source since its snapshot (GET …/changes, read-only), in
// the four classes of docs/09 §6.2, and what can be done about it (§6.3).
function MoveChanges({ m, onAct }) {
  const p = m.pick;
  const [c, setC] = useState(null);
  const [err, setErr] = useState("");
  const [sn, setSn] = useState(null); // the source's move snapshot (GET …/{id}: source_snaps)
  const key = p.snap + "|" + (p.check ? p.check.time : "");
  useEffect(() => {
    setC(null); setErr("");
    api("GET", NB + "/moves/" + enc(m.id) + "/changes").then(setC).catch((e) => setErr(e.message));
    api("GET", NB + "/moves/" + enc(m.id)).then((r) => setSn(r.source_snaps || null)).catch(() => setSn(null));
  }, [key]);
  const snLine = !sn ? null : !sn.error ? t("nas.mv.f.srcsnap", gib(sn.used)) : sn.time ? t("nas.mv.f.srcsnapold", gib(sn.used), fmtTime(sn.time)) : t("nas.mv.f.srcsnapunk");
  const ent = (e) => html`<li><span class="mono">${e.path}${e.type === "dir" ? "/" : ""}</span>${e.tree ? html` <span class="muted">(${t("nas.mv.f.tree")})</span>` : ""}${e.size ? html` <span class="muted">${gib(e.size)}</span>` : ""}${e.now ? html` <span class="muted">→ ${t("nas.mv.f.now", e.now)}</span>` : ""}</li>`;
  const cls = (k, note) => {
    const x = c.changes[k];
    if (!x || x.count === 0) return html`<div class=${"small mv-c-" + k}><b>${t("nas.mv.f.c." + k)}</b> <span class="muted">0</span></div>`;
    const l = (x.entries || []).slice(0, mvShow);
    return html`<details class=${"small mv-c-" + k}><summary><b>${t("nas.mv.f.c." + k)}</b> ${t("nas.mv.f.c.count", x.count, gib(x.bytes))}${note ? html` · <span class="warn">${note}</span>` : ""}</summary>
      <ul style=${mvList}>${l.map(ent)}${x.count > l.length ? html`<li class="muted">${t("nas.mv.f.andmore", x.count - l.length)}</li>` : ""}</ul></details>`;
  };
  return html`<div class="stack mv-changes"><b class="small">${t("nas.mv.f.changes")}</b>
    ${err && html`<p class="error small">${err}</p>`}
    ${!c && !err && html`<${Spinner} small=${true} />`}
    ${c && c.same && html`<p class="small"><span class="badge ok">${t("nas.mv.f.ckok")}</span> ${t("nas.mv.f.same")}</p>`}
    ${c && !c.same && html`${cls("added")}${cls("modified")}${cls("deleted", t("nas.mv.f.deletednote"))}
      <div class="mv-movedout">${cls("moved_out")}${c.changes.moved_out.count > 0 && html`<p class="warn small">${t("nas.mv.f.movednote")}</p>`}</div>`}
    ${c && c.changes && c.changes.dropped > 0 && html`<p class="muted small">${t("nas.mv.f.dropped", c.changes.dropped)}</p>`}
    ${snLine && html`<p class="muted small mv-srcsnap" title=${(sn && sn.error) || ""}>${snLine}</p>`}
    ${onAct && html`<div class="actions">${c && !c.same && html`<button class="btn primary" onClick=${() => onAct("rerun", m, c.changes)}>${t("nas.mv.f.rerun")}</button>`}
      <button class="btn" onClick=${() => onAct("check", m)}>${t("nas.mv.f.recheck")}</button></div>`}
  </div>`;
}

// MovePickView: a mode-2 task once started: per item how far, the check (§6.1), the changes.
function MovePickView({ m, onAct }) {
  const p = m.pick, s = mvState(m), its = p.items || [];
  const { over, other } = mvPickNotes(m.notes);
  const cur = s === "running" && !p.rerun ? its.findIndex((x) => !x.done) : -1;
  const ck = p.check;
  const itemState = (it, i) => (it.done ? t("nas.mv.f.st.done") : i === cur ? t("nas.mv.f.st.now") : it.started ? t("nas.mv.f.st.broken") : t("nas.mv.f.st.wait"));
  const checkOf = (it) => ck && (ck.items || []).find((x) => x.path === it.path);
  return html`<div class="stack mv-view">
    <p class="small">${mvBadge(m)} <span class="muted">${m.source.host}:${m.source.port} · keelNAS ${m.source.version} · ${t("nas.mv.started")} ${fmtTime(m.created)}${m.finished ? " · " + t("nas.mv.ended") + " " + fmtTime(m.finished) : ""}</span></p>
    <p class="small">${t("nas.mv.f.from", mvSrcShare(p), m.source.name)} → ${t(p.new_share ? "nas.mv.f.tonewhere" : "nas.mv.f.tohere", p.share)}${p.owner ? " · " + t("nas.mv.f.ownerline", p.owner) : ""}</p>
    ${m.error && html`<p class="error small">${mvErr(m)}</p>`}
    ${p.rerun && s === "running" ? html`<p class="small">${t("nas.mv.f.rerunning", tr("nas.mv.p." + m.phase, m.phase || ""))}${p.rerun_bytes > 0 ? " · " + gib(p.rerun_bytes) : ""}</p>`
      : html`<div class="small">${mvAmount(m.bytes, m.estimate)}<${Bar} pct=${mvPct(m.bytes, m.estimate)} /></div>`}
    <div class="table-wrap"><table class="data plain mv-items">
      <thead><tr><th>${t("nas.mv.f.item")}</th><th>${t("nas.mv.what")}</th><th>${t("nas.mv.f.files")}</th><th>${t("nas.mv.bytes")}</th><th>${t("nas.mv.state")}</th><th>${t("nas.mv.f.check")}</th></tr></thead>
      <tbody>${its.map((it, i) => { const c = checkOf(it); const first = (c && c.first) || [], only = (c && c.here_only_first) || [];
        return html`<tr><td class="mono small">${it.path}</td><td>${t(it.dir ? "nas.mv.f.dir" : "nas.mv.f.file")}</td><td>${it.files}</td>
          <td style="min-width:12em" class="small">${it.done ? gib(it.size) : html`${mvAmount(it.bytes, it.size)}<${Bar} pct=${mvPct(it.bytes, it.size)} />`}</td>
          <td class="small">${itemState(it, i)}${it.resumed > 0 ? html` <span class="muted">${t("nas.mv.f.resumed", it.resumed)}</span>` : ""}</td>
          <td class="small">${!c ? "–" : c.ok ? html`<span class="badge ok">${t("nas.mv.f.ckok")}</span>` : html`<span class="error">${t("nas.mv.f.diff", c.problems)}</span>`}${c && c.here_only > 0 ? html` <span class="muted">${t("nas.mv.f.hereonlyn", c.here_only)}</span>` : ""}</td></tr>
          ${c && (!c.ok || c.here_only > 0) && html`<tr><td colspan="6" class="small mv-ck">
            ${!c.ok && html`<div>${t("nas.mv.from")}: ${t("nas.mv.f.nf", c.src_files, gib(c.src_bytes))} · ${t("nas.mv.to")}: ${t("nas.mv.f.nf", c.dst_files, gib(c.dst_bytes))}</div>
            <ul class="mono" style=${mvList}>${first.map((x) => html`<li>${mvMsg(x)}</li>`)}${c.problems > first.length ? html`<li class="muted">${t("nas.mv.f.andmore", c.problems - first.length)}</li>` : ""}</ul>
            ${onAct && (s === "received" || s === "failed") && html`<button class="btn" onClick=${() => onAct("resend", m, it.path)}>${t("nas.mv.f.resend")}</button>`}`}
            ${c.here_only > 0 && html`<div class="muted mv-hereonly">${t("nas.mv.f.hereonly", c.here_only, gib(c.here_only_bytes))}
              <ul class="mono" style=${mvList}>${only.map((x) => html`<li>${x}</li>`)}${c.here_only > only.length && only.length >= 20 ? html`<li>…</li>` : ""}</ul></div>`}</td></tr>`}`; })}</tbody></table></div>
    ${ck && (s === "received" || s === "done") && html`<p class="small mv-checked">${ck.ok ? html`<span class="badge ok">${t("nas.mv.f.ckok")}</span> ${t("nas.mv.f.checked", fmtTime(ck.time))}` : html`<span class="error">${t("nas.mv.f.checkbad", fmtTime(ck.time))}</span>`}</p>`}
    ${s === "received" && html`<${MoveChanges} m=${m} onAct=${onAct} />`}
    ${(s === "running" || s === "failed" || s === "received") && html`<p class="warn small">${t("nas.mv.f.keepnote")}</p>`}
    ${over.length > 0 && html`<p class="muted small">${t("nas.mv.f.overdone", over[0].share, over.map((x) => x.path).join(", "))}</p>`}
    ${p.runs > 0 && html`<p class="muted small">${t("nas.mv.f.runs", p.runs)}${p.rerun_bytes > 0 ? " · " + t("nas.mv.f.rerunbytes", gib(p.rerun_bytes)) : ""}</p>`}
    ${(p.snapshots || []).length > 0 && html`<p class="muted small">${t("nas.mv.f.heresnaps", p.snapshots.map((x) => x.slice(x.indexOf("@") + 1)).join(", "))}</p>`}
    ${other.length > 0 && html`<div class="muted small"><b>${t("nas.mv.notes")}</b><ul style=${mvList}>${other.map((n) => html`<li>${mvMsg(n)}</li>`)}</ul></div>`}
    ${onAct && html`<div class="actions"><${MoveActs} m=${m} onAct=${onAct} /></div>`}
  </div>`;
}

// MoveNew: paste the token line, connect (pair), see the source, choose the way.
function MoveNew({ pools, onStarted, onClose }) {
  const [tok, setTok] = useState("");
  const [pair, setPair] = useState(null);
  const [mode, setMode] = useState("all");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const connect = async (e) => {
    e.preventDefault(); setBusy(true); setErr("");
    try { setPair(await api("POST", NB + "/move/pair", { token: tok.trim() })); } catch (x) { setErr(x.message); } finally { setBusy(false); }
  };
  const info = pair && pair.info;
  return html`<${Dialog} title=${t("nas.mv.dst")} onClose=${onClose} wide=${true}><div class="stack">
    ${!pair ? html`<form class="stack" onSubmit=${connect}>
      <label>${t("nas.mv.token")}<textarea rows="3" required spellcheck="false" class="mono" value=${tok} onInput=${(e) => setTok(e.target.value)}></textarea></label>
      <p class="muted small">${t("nas.mv.tokhint")}</p>
      ${err && html`<p class="error">${err}</p>`}
      <div class="actions"><button type="submit" class="primary" disabled=${busy || !tok.trim()}>${t("nas.mv.pair")}</button>${busy && html`<${Spinner} small=${true} />`}</div></form>`
    : html`<div class="small mv-src"><b>${info.name}</b> <span class="muted">keelNAS ${info.version} · ${pair.source.host}:${pair.source.port}</span>
        <a href="javascript:void 0" style="margin-left:1em" onClick=${() => { setPair(null); setErr(""); }}>${t("nas.mv.other")}</a>
        <div>${t("nas.mv.pools")}: ${(info.pools || []).length === 0 ? "–" : info.pools.map((p) => html`<span class="mono">${p.name}</span> <span class="muted">${t("nas.mv.poolfree", gib(p.free), gib(p.size))}</span>${" "}`)}</div>
        <div>${t("nas.mv.shares")}: ${names((info.shares || []).map((s) => s.name))}${(info.luns || []).length > 0 ? " · iSCSI: " + names(info.luns.map((l) => l.name)) : ""}</div></div>
      <div><div><b class="small">${t("nas.mv.mode")}</b></div>
        ${moveModes.map((m) => html`<label class="check"><input type="radio" name="mvmode" value=${m.k} disabled=${m.soon} checked=${mode === m.k} onChange=${() => setMode(m.k)} />
          ${" "}<b>${t("nas.mv.m." + m.k)}</b>${m.soon ? html` <span class="badge">${t("nas.mv.soon")}</span>` : ""} <span class="muted small">${t("nas.mv.m." + m.k + ".note")}</span></label>`)}</div>
      ${mode === "all" && html`<${MoveAll} token=${tok.trim()} pair=${pair} pools=${pools} onStarted=${onStarted} />`}
      ${mode === "files" && html`<${MovePickShare} token=${tok.trim()} pair=${pair} onStarted=${onStarted} />`}`}
  </div><//>`;
}

// MoveView: one task: per dataset how far, and what can be done with it now.
// mvRemapSum: [entries walked, about how many] of a task's remap
const mvRemapSum = (m) => (m.items || []).reduce((a, it) => (it.remap ? [a[0] + it.remap.files, a[1] + Math.max(it.remap.total, it.remap.files)] : a), [0, 0]);
const mvRemapState = (r) => (!r || !r.state ? t("nas.mv.rs.wait") : r.state === "walking" ? t("nas.mv.rs.walking", r.files, Math.max(r.total, r.files))
  : t("nas.mv.rs.done", r.files, r.owners, r.acls)) + (r && r.redone > 0 ? " · " + t("nas.mv.rs.redone", r.redone) : "");
const mvRemapFS = (m) => (m.remap ? (m.items || []).filter((it) => it.type === "filesystem").length : 0);

function MoveView({ m, onAct }) {
  const s = mvState(m);
  const its = m.items || [];
  const pw = m.passwords_needed || [];
  const rfs = mvRemapFS(m);
  const [rw, rt] = mvRemapSum(m);
  return html`<div class="stack mv-view">
    <p class="small">${mvBadge(m)} <span class="muted">${m.source.host}:${m.source.port} · keelNAS ${m.source.version} · ${t("nas.mv.started")} ${fmtTime(m.created)}${m.finished ? " · " + t("nas.mv.ended") + " " + fmtTime(m.finished) : ""}</span></p>
    ${m.error && html`<p class="error small">${mvErr(m)}</p>`}
    <div class="small">${mvAmount(m.bytes, m.estimate)}<${Bar} pct=${mvPct(m.bytes, m.estimate)} /></div>
    ${m.phase === "remapping" && html`<div class="small mv-remapprog">${t("nas.mv.remapprog", rw, rt)}<${Bar} pct=${mvPct(rw, rt)} /></div>`}
    <div class="table-wrap"><table class="data plain">
      <thead><tr><th>${t("nas.mv.from")}</th><th>${t("nas.mv.to")}</th><th>${t("nas.mv.what")}</th><th>${t("nas.mv.snaps")}</th><th>${t("nas.mv.bytes")}</th>${rfs > 0 && html`<th>${t("nas.mv.remapcol")}</th>`}</tr></thead>
      <tbody>${its.map((it) => html`<tr><td class="mono small">${it.source}</td><td class="mono small">${it.target}</td><td>${mvKind(it)}</td>
        <td>${t("nas.mv.of", (it.done || []).length, (it.snaps || []).length + 1)}</td>
        <td style="min-width:12em" class="small">${mvAmount(it.bytes, it.estimate)}<${Bar} pct=${mvPct(it.bytes, it.estimate)} /></td>
        ${rfs > 0 && html`<td class="small">${it.type === "filesystem" ? mvRemapState(it.remap) : "–"}</td>`}</tr>`)}</tbody></table></div>
    ${m.remap && s !== "done" && html`<${MoveRemapTable} r=${m.remap} n=${rfs} />`}
    <p class="muted small">${t("nas.mv.snapsnote")}</p>
    ${s === "received" && html`<p class="small">${t("nas.mv.receivednote")}</p>`}
    ${(s === "received" || s === "done") && pw.length > 0 && html`<p class="warn small">${t("nas.mv.pwlist", pw.join(", "))}</p>`}
    ${(m.notes || []).length > 0 && html`<div class="muted small"><b>${t("nas.mv.notes")}</b><ul style=${mvList}>${m.notes.map((n) => html`<li>${mvMsg(n)}</li>`)}</ul></div>`}
    ${onAct && html`<div class="actions"><${MoveActs} m=${m} onAct=${onAct} /></div>`}
  </div>`;
}

// MoveActs: what a task's state allows: continue after a failure, finish once received,
// cancel until done (mode 2: also while picking), forget once done or cancelled.
function MoveActs({ m, onAct }) {
  const s = mvState(m);
  return html`<span class="nowrap">${s === "failed" && !m.running && html`<button class="btn primary" onClick=${() => onAct("continue", m)}>${t("nas.mv.continue")}</button>${" "}`}
    ${s === "received" && html`<button class="btn primary" onClick=${() => onAct("finish", m)}>${t(m.mode === "pick" ? "nas.mv.f.finish" : "nas.mv.finish")}</button>${" "}`}
    ${s === "received" && m.mode !== "pick" && html`<button class="btn" onClick=${() => onAct("keep", m)}>${t("nas.sy.keepmove")}</button>${" "}`}
    ${(s === "running" || s === "failed" || s === "received" || s === "selecting") && html`<button class="btn danger" onClick=${() => onAct("cancel", m)}>${t("nas.mv.cancel")}</button>${" "}`}
    ${(s === "done" || s === "cancelled") && html`<button class="btn" onClick=${() => onAct("forget", m)}>${t("nas.mv.forget")}</button>`}</span>`;
}

// Moves: this keelNAS as the target: the task list (read again every three seconds while one
// runs, as the backup fetching does), the new-move dialog, a task's view.
function Moves({ admin, tick }) {
  const [d, setD] = useState(null);
  const [err, setErr] = useState(null);
  const [dlg, setDlg] = useState(null); // {kind: "new"} | {kind: "view", id}
  const [pools, setPools] = useState([]);
  const [k, setK] = useState(0);
  const reload = () => setK((x) => x + 1);
  useEffect(() => {
    api("GET", NB + "/moves").then((r) => { setD(r.moves || []); setErr(null); }).catch(setErr);
    api("GET", NB + "/status").then((r) => setPools(r.pools || [])).catch(() => {});
  }, [k, tick]);
  const busy = !!d && d.some((m) => m.running || m.state === "running");
  useEffect(() => {
    if (!busy) return undefined;
    const id = setInterval(reload, 3000);
    return () => clearInterval(id);
  }, [busy]);
  if (err) return html`<div class="card"><h3>${t("nas.mv.dst")}</h3><p class=${err.status === 404 ? "warn" : "error"}>${err.status === 404 ? t("nas.mv.old") : err.message}</p></div>`;
  if (!d) return html`<${Spinner} />`;
  const act = async (what, m, arg) => {
    const p = NB + "/moves/" + enc(m.id);
    const pick = m.mode === "pick";
    try {
      if (what === "continue") await api("POST", p + "/start");
      if (what === "cancel") {
        const q = !pick ? t("nas.mv.cancelq", m.source.name, gib(m.bytes)) : m.state === "selecting" ? t("nas.mv.f.dropq", m.source.name)
          : t("nas.mv.f.cancelq", m.source.name, gib(m.bytes), m.pick.share || "–");
        if (!await ask(q)) return;
        await api("POST", p + "/cancel");
      }
      if (what === "finish" && pick) {
        if (!await ask(t("nas.mv.f.finishq", m.source.name, m.pick.share))) return;
        await api("POST", p + "/finish");
        toast(t("nas.mv.finished"));
      }
      if (what === "rerun") { // arg: the changes shown
        const n = arg.added.count + arg.modified.count, b = arg.added.bytes + arg.modified.bytes, d = arg.deleted.count + arg.moved_out.count;
        if (!await ask(t("nas.mv.f.rerunq", m.source.name, m.pick.share, n, gib(b), d))) return;
        await api("POST", p + "/rerun");
      }
      if (what === "resend") await api("POST", p + "/resend", { path: arg });
      if (what === "check") await api("POST", p + "/check");
      if (what === "finish" && !pick) {
        const sh = names((m.shares || []).map((x) => x.name)), lu = names((m.luns || []).map((x) => x.name));
        const pw = (m.passwords_needed || []).length > 0 ? "\n\n" + t("nas.mv.finishpw", m.passwords_needed.join(", ")) : "";
        const rm = mvRemapFS(m) > 0 ? t("nas.mv.finishremap", mvRemapFS(m)) : "";
        if (!await ask(t("nas.mv.finishq", m.source.name, sh, lu) + rm + pw)) return;
        await api("POST", p + "/finish");
        toast(t("nas.mv.finished"));
      }
      if (what === "keep") {
        if (!await ask(t("nas.sy.keepmoveq", m.source.name))) return;
        await api("POST", p + "/keep", {});
      }
      if (what === "forget") {
        await api("DELETE", p);
        setDlg((x) => (x && x.id === m.id ? null : x));
      }
    } catch (e) { fail(e); }
    reload();
  };
  const view = dlg && dlg.kind === "view" && d.find((m) => m.id === dlg.id);
  return html`<div class="card"><${Head} title=${t("nas.mv.dst")} label=${admin && pools.length > 0 && t("nas.mv.new")} onNew=${() => setDlg({ kind: "new" })} />
    <p class="muted small">${t("nas.mv.dstwhat")}</p>
    ${pools.length === 0 && html`<p class="warn">${t("nas.mv.nopool")}</p>`}
    ${d.length === 0 ? html`<p class="muted">${t("nas.mv.none")}</p>` : html`<div class="table-wrap"><table class="data plain mv-tasks">
      <thead><tr><th>${t("nas.mv.source")}</th><th>${t("nas.mv.mode")}</th><th>${t("nas.mv.items")}</th><th>${t("nas.mv.state")}</th><th>${t("nas.mv.progress")}</th><th>${t("nas.mv.started")}</th><th></th></tr></thead>
      <tbody>${d.map((m) => html`<tr>
        <td><b>${m.source.name}</b> <span class="muted small">${m.source.host}</span></td>
        <td>${t("nas.mv.m." + (m.mode === "pick" ? "files" : "all"))}</td>
        <td>${m.state === "selecting" ? "–" : ((m.mode === "pick" ? m.pick.items : m.items) || []).length}</td>
        <td>${mvBadge(m)}${m.error && html`<div class="error small">${mvErr(m)}</div>`}</td>
        <td style="min-width:12em" class="small">${m.state === "selecting" ? "–" : m.phase === "remapping" ? (([a, b]) => html`${t("nas.mv.remapprog", a, b)}<${Bar} pct=${mvPct(a, b)} />`)(mvRemapSum(m))
          : html`${mvAmount(m.bytes, m.estimate)}<${Bar} pct=${mvPct(m.bytes, m.estimate)} />`}</td>
        <td>${fmtTime(m.created)}</td>
        <td class="nowrap"><button class="btn" onClick=${() => setDlg({ kind: "view", id: m.id })}>${t("nas.mv.details")}</button>${" "}
          ${admin && html`<${MoveActs} m=${m} onAct=${act} />`}</td></tr>`)}</tbody></table></div>`}
    ${dlg && dlg.kind === "new" && html`<${MoveNew} pools=${pools} onClose=${() => setDlg(null)} onStarted=${(m) => { setDlg({ kind: "view", id: m.id }); reload(); }} />`}
    ${view && html`<${Dialog} title=${t("nas.mv.viewtitle", view.source.name)} onClose=${() => setDlg(null)} wide=${true}>
      ${view.mode !== "pick" ? html`<${MoveView} m=${view} onAct=${admin ? act : null} />`
        : view.state === "selecting" && admin ? html`<${MoveSelect} key=${view.id} m=${view} pools=${pools} onStarted=${reload} onAct=${act} />`
        : html`<${MovePickView} m=${view} onAct=${admin ? act : null} />`}<//>`}
  </div>`;
}

// ---- keeping in sync (docs/18): this keelNAS as another one's backup ----

const sySched = (j) => (j.every === 0 ? t("nas.sy.daily", hourUTC(j.hour)) : j.every === 1 ? t("nas.sy.hourly") : t("nas.sy.every", j.every));
const syBadge = (j) => (j.running ? html`<span class="badge">${t("nas.sy.running", gib(j.moved))}</span>` : j.paused ? html`<span class="badge">${t("nas.sy.paused")}</span>`
  : j.status.error ? html`<span class="badge" style="color:var(--danger);border-color:var(--danger)">${t("nas.sy.failed")}</span>` : html`<span class="badge ok">${t("nas.sy.ok")}</span>`);

// SyncSched: the schedule's two inputs (once a day at an hour, or every N hours).
function SyncSched({ every, hour, setEvery, setHour }) {
  return html`<label>${t("nas.sy.schedule")}<select value=${every} onChange=${(e) => setEvery(e.target.value)}>
      <option value="0">${t("nas.sy.sched.day")}</option>${[1, 2, 3, 4, 6, 8, 12].map((n) => html`<option value=${n}>${n === 1 ? t("nas.sy.hourly") : t("nas.sy.every", n)}</option>`)}</select></label>
    ${String(every) === "0" && html`<label>${t("nas.bk.hour")}<select value=${hour} onChange=${(e) => setHour(e.target.value)}>${Array.from({ length: 24 }, (_, h) => html`<option value=${h}>${hourUTC(h)}</option>`)}</select></label>`}
    <p class="muted small">${t("nas.sy.schedhint")}</p>`;
}

function SyncNew({ pools, onClose, onDone }) {
  const [tok, setTok] = useState("");
  const [pool, setPool] = useState(pools[0] ? pools[0].name : "");
  const [plan, setPlan] = useState(null);
  const [adopt, setAdopt] = useState(false);
  const [follow, setFollow] = useState(true);
  const [every, setEvery] = useState("0");
  const [hour, setHour] = useState("17");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const body = () => ({ token: tok.trim(), pool, adopt, follow, every: Number(every), hour: Number(hour) });
  const check = async (e) => {
    if (e) e.preventDefault();
    setBusy(true); setErr("");
    try { setPlan(await api("POST", NB + "/sync/plan", body())); } catch (x) { setErr(x.status === 404 ? t("nas.sy.old") : x.message); setPlan(null); } finally { setBusy(false); }
  };
  useEffect(() => { if (plan) check(); }, [adopt]);
  const start = async () => {
    setBusy(true); setErr("");
    try { await api("POST", NB + "/syncs", body()); onDone(); } catch (x) { setErr(x.message); } finally { setBusy(false); }
  };
  const anyAdopt = plan && plan.items.some((it) => it.mode === "adopt");
  return html`<${Dialog} title=${t("nas.sy.title")} onClose=${onClose} wide=${true}><div class="stack">
    <form class="stack" onSubmit=${check}>
      <label>${t("nas.sy.token")}<textarea rows="3" required spellcheck="false" class="mono" value=${tok} onInput=${(e) => { setTok(e.target.value); setPlan(null); }}></textarea></label>
      <p class="muted small">${t("nas.sy.tokhint")}</p>
      ${pools.length > 1 && html`<label>${t("nas.bk.pool")}<select value=${pool} onChange=${(e) => { setPool(e.target.value); setPlan(null); }}>${pools.map((p, i) => html`<option value=${p.name}>${t("nas.storagen", i + 1)}</option>`)}</select></label>`}
      ${!plan && html`<div class="actions"><button type="submit" class="primary" disabled=${busy || !tok.trim()}>${t("nas.sy.check")}</button>${busy && html`<${Spinner} small=${true} />`}</div>`}
    </form>
    ${err && html`<p class="error">${err}</p>`}
    ${plan && html`<div class="small"><b>${plan.source.name}</b> <span class="muted">keelNAS ${plan.source.version} · ${plan.source.host}:${plan.source.port}</span>
        <div class="muted">${t("nas.mv.of", gib(plan.need), gib(plan.free))}</div></div>
      <div class="table-wrap"><table class="data plain"><thead><tr><th>${t("nas.mv.from")}</th><th>${t("nas.mv.what")}</th><th></th></tr></thead>
        <tbody>${plan.items.map((it) => html`<tr><td class="mono small">${it.source}</td><td>${mvKind(it)}</td>
          <td class="small">${it.mode === "adopt" ? t("nas.sy.mode.adopt", it.common) : t("nas.sy.mode.new", gib(it.estimate))}</td></tr>`)}</tbody></table></div>
      ${plan.problems.length > 0 && html`<ul class="error small" style=${mvList}>${plan.problems.map((x) => html`<li>${mvMsg(x)}</li>`)}</ul>`}
      ${(plan.notes || []).length > 0 && html`<ul class="muted small" style=${mvList}>${plan.notes.map((x) => html`<li>${mvMsg(x)}</li>`)}</ul>`}
      ${anyAdopt && html`<label class="check"><input type="checkbox" checked=${adopt} onChange=${(e) => setAdopt(e.target.checked)} /> ${t("nas.sy.adoptbox")}</label>`}
      <${SyncSched} every=${every} hour=${hour} setEvery=${setEvery} setHour=${setHour} />
      <label class="check"><input type="checkbox" checked=${follow} onChange=${(e) => setFollow(e.target.checked)} /> ${t("nas.sy.follow")}</label>
      <div class="actions"><button class="primary" disabled=${busy || !plan.ok} onClick=${start}>${t("nas.sy.start")}</button>${busy && html`<${Spinner} small=${true} />`}</div>`}
  </div><//>`;
}

function SyncEdit({ j, onClose, onDone }) {
  const [every, setEvery] = useState(String(j.every));
  const [hour, setHour] = useState(String(j.hour));
  const [follow, setFollow] = useState(!!j.follow);
  const [paused, setPaused] = useState(!!j.paused);
  const [kh, setKh] = useState(String(j.keep.hourly));
  const [kd, setKd] = useState(String(j.keep.days));
  const [km, setKm] = useState(String(j.keep.months));
  const save = async () => {
    await api("PUT", NB + "/syncs/" + enc(j.id), { every: Number(every), hour: Number(hour), follow, paused, keep: { hourly: Number(kh), days: Number(kd), months: Number(km) } });
    onDone();
  };
  return html`<${FormDialog} title=${j.source.name || j.source.host} submit=${t("nas.save")} onSubmit=${save} onClose=${onClose}>
    <${SyncSched} every=${every} hour=${hour} setEvery=${setEvery} setHour=${setHour} />
    <label class="check"><input type="checkbox" checked=${follow} onChange=${(e) => setFollow(e.target.checked)} /> ${t("nas.sy.follow")}</label>
    <label class="check"><input type="checkbox" checked=${paused} onChange=${(e) => setPaused(e.target.checked)} /> ${t("nas.sy.pausedbox")}</label>
    <b class="small">${t("nas.sy.keep")}</b>
    <label>${t("nas.sy.keep.hourly")}<input type="number" min="0" max="10000" required value=${kh} onInput=${(e) => setKh(e.target.value)} /></label>
    <label>${t("nas.sy.keep.days")}<input type="number" min="1" max="36500" required value=${kd} onInput=${(e) => setKd(e.target.value)} /></label>
    <label>${t("nas.sy.keep.months")}<input type="number" min="0" max="1200" required value=${km} onInput=${(e) => setKm(e.target.value)} /></label>
    <p class="muted small">${t("nas.sy.keephint")}</p>
  <//>`;
}

function SyncPromote({ j, onClose, onDone }) {
  const [force, setForce] = useState(false);
  const [nm, setNm] = useState(false);
  const save = async () => {
    const r = await api("POST", NB + "/syncs/" + enc(j.id) + "/promote", { force, names: nm });
    toast(t("nas.sy.promoted", r.datasets) + ((r.notes || []).length ? " " + r.notes.join("; ") : "") + ((r.passwords_needed || []).length ? " " + t("nas.mv.pwlist", r.passwords_needed.join(", ")) : ""), 15000);
    onDone();
  };
  return html`<${FormDialog} title=${t("nas.sy.promotetitle", j.source.name || j.source.host)} submit=${t("nas.sy.promotego")} onSubmit=${save} onClose=${onClose}>
    <p class="small">${t("nas.sy.promotewhat")}</p>
    ${j.behind_error && html`<p class="warn small">${t("nas.sy.nosrc", j.behind_error)}</p>`}
    <label class="check"><input type="checkbox" checked=${force} onChange=${(e) => setForce(e.target.checked)} /> ${t("nas.sy.force")}</label>
    ${(j.source_names || []).length > 0 && html`<label class="check"><input type="checkbox" checked=${nm} onChange=${(e) => setNm(e.target.checked)} /> ${t("nas.sy.names", j.source_names.join(", "))}</label>`}
  <//>`;
}

function SyncStop({ j, onClose, onDone }) {
  const [destroy, setDestroy] = useState(false);
  const save = async () => { await api("DELETE", NB + "/syncs/" + enc(j.id) + (destroy ? "?destroy=1" : "")); onDone(); };
  return html`<${FormDialog} title=${t("nas.sy.stoptitle", j.source.name || j.source.host)} submit=${t("nas.sy.stopgo")} onSubmit=${save} onClose=${onClose}>
    <p class="small">${t("nas.sy.stopwhat")}</p>
    <label class="check"><input type="checkbox" checked=${destroy} onChange=${(e) => setDestroy(e.target.checked)} /> ${t("nas.sy.destroy")}</label>
  <//>`;
}

// SyncItems: a job's datasets: where each one is, how far behind, what went wrong.
function SyncItems({ j, admin, onAct }) {
  const un = j.status.untracked || [];
  return html`<div class="stack">
    <p class="small muted">${j.source.host}:${j.source.port} · keelNAS ${j.source.version} · ${sySched(j)}</p>
    ${j.status.error && html`<p class="error small">${j.status.error}</p>`}
    ${j.behind_error && html`<p class="warn small">${t("nas.sy.nosrc", j.behind_error)}</p>`}
    <div class="table-wrap"><table class="data plain"><thead><tr><th>${t("nas.sy.ds")}</th><th>${t("nas.mv.what")}</th><th>${t("nas.sy.point")}</th><th>${t("nas.sy.behind")}</th><th></th></tr></thead>
      <tbody>${j.items.map((it) => html`<tr><td class="mono small">${it.target}</td><td>${mvKind(it)}${it.gone ? html` <span class="badge">${t("nas.sy.gone")}</span>` : ""}</td>
        <td>${it.at ? fmtTime(it.at) : t("nas.sy.never")}${it.error && html`<div class="error small">${it.error}</div>`}</td>
        <td class="small">${it.behind ? (it.behind.snapshots === 0 && it.behind.written === 0 ? t("nas.sy.behind0") : t("nas.sy.behindv", it.behind.snapshots, gib(it.behind.written))) : "–"}</td>
        <td>${admin && html`<button class="btn" onClick=${() => onAct("drop", j, it)}>${t("nas.sy.drop")}</button>`}</td></tr>`)}</tbody></table></div>
    ${un.length > 0 && html`<div class="warn small">${t("nas.sy.untracked")}
      <ul>${un.map((n) => html`<li><span class="mono">${n}</span> ${admin && html`<button class="btn" onClick=${() => onAct("add", j, n)}>${t("nas.sy.add")}</button>`}</li>`)}</ul></div>`}
  </div>`;
}

function Syncs({ admin, tick }) {
  const [d, setD] = useState(null);
  const [err, setErr] = useState(null);
  const [dlg, setDlg] = useState(null);
  const [pools, setPools] = useState([]);
  const [k, setK] = useState(0);
  const reload = () => setK((x) => x + 1);
  useEffect(() => {
    api("GET", NB + "/syncs?behind=1").then((r) => { setD(r.syncs || []); setErr(null); }).catch(setErr);
    api("GET", NB + "/status").then((r) => setPools(r.pools || [])).catch(() => {});
  }, [k, tick]);
  const busy = !!d && d.some((j) => j.running);
  useEffect(() => {
    if (!busy) return undefined;
    const id = setInterval(reload, 3000);
    return () => clearInterval(id);
  }, [busy]);
  if (err) return err.status === 404 ? null : html`<div class="card"><h3>${t("nas.sy.title")}</h3><p class="error">${err.message}</p></div>`;
  if (!d) return html`<${Spinner} />`;
  const act = async (what, j, arg) => {
    const p = NB + "/syncs/" + enc(j.id);
    try {
      if (what === "run") await api("POST", p + "/run");
      if (what === "drop") {
        if (!await ask(t("nas.sy.dropq", arg.target))) return;
        await api("DELETE", p + "/items?source=" + enc(arg.source));
      }
      if (what === "add") await api("POST", p + "/items", { source: arg });
    } catch (e) { fail(e); }
    reload();
  };
  const cur = dlg && dlg.id && d.find((j) => j.id === dlg.id);
  const done = () => { setDlg(null); reload(); };
  return html`<div class="card"><${Head} title=${t("nas.sy.title")} label=${admin && pools.length > 0 && t("nas.sy.new")} onNew=${() => setDlg({ kind: "new" })} />
    <p class="muted small">${t("nas.sy.what")}</p>
    ${d.length === 0 ? html`<p class="muted">${t("nas.sy.none")}</p>` : html`<div class="table-wrap"><table class="data plain sy-jobs">
      <thead><tr><th>${t("nas.sy.source")}</th><th>${t("nas.sy.schedule")}</th><th>${t("nas.sy.state")}</th><th>${t("nas.sy.last")}</th><th></th></tr></thead>
      <tbody>${d.map((j) => html`<tr>
        <td><b>${j.source.name}</b> <span class="muted small">${j.source.host}</span></td><td>${sySched(j)}</td>
        <td>${syBadge(j)}${j.status.error && html`<div class="error small">${j.status.error}</div>`}</td>
        <td>${j.status.last_at ? fmtTime(j.status.last_at) : t("nas.sy.never")}</td>
        <td class="nowrap"><button class="btn" onClick=${() => setDlg({ kind: "items", id: j.id })}>${t("nas.sy.details")} (${j.items.length})</button>${" "}
          ${admin && html`<button class="btn primary" disabled=${j.running} onClick=${() => act("run", j)}>${t("nas.sy.run")}</button>${" "}
            <button class="btn" onClick=${() => setDlg({ kind: "edit", id: j.id })}>${t("nas.sy.settings")}</button>${" "}
            <button class="btn" disabled=${j.running} onClick=${() => setDlg({ kind: "promote", id: j.id })}>${t("nas.sy.promote")}</button>${" "}
            <button class="btn danger" onClick=${() => setDlg({ kind: "stop", id: j.id })}>${t("nas.sy.stop")}</button>`}</td></tr>`)}</tbody></table></div>`}
    ${dlg && dlg.kind === "new" && html`<${SyncNew} pools=${pools} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${cur && dlg.kind === "items" && html`<${Dialog} title=${cur.source.name || cur.source.host} onClose=${() => setDlg(null)} wide=${true}><${SyncItems} j=${cur} admin=${admin} onAct=${act} /><//>`}
    ${cur && dlg.kind === "edit" && html`<${SyncEdit} j=${cur} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${cur && dlg.kind === "promote" && html`<${SyncPromote} j=${cur} onClose=${() => setDlg(null)} onDone=${done} />`}
    ${cur && dlg.kind === "stop" && html`<${SyncStop} j=${cur} onClose=${() => setDlg(null)} onDone=${done} />`}
  </div>`;
}

// SyncServed: on the source: which keelNAS keep themselves in sync from this one (docs/18 §3.6).
function SyncServed({ tick }) {
  const [l, setL] = useState([]);
  useEffect(() => { api("GET", NB + "/sync/served").then((r) => setL(r.served || [])).catch(() => setL([])); }, [tick]);
  if (l.length === 0) return null;
  return html`<p class="small sy-served"><b>${t("nas.sy.served")}</b> ${l.map((x) => html`<span>${t("nas.sy.servedrow", x.name || x.token, fmtTime(x.at), x.datasets)}${" "}</span>`)}</p>`;
}

// ---- keelView (docs/17): the photo service, its code, the devices ----

// ViewAccept: accept a waiting device: the number once more, the share, and the folder in it
// (chosen by walking down, GET /view/folders).
function ViewAccept({ dev, shares, onDone, onClose }) {
  const [share, setShare] = useState(shares[0] || "");
  const [path, setPath] = useState("");
  const [d, setD] = useState(null);
  useEffect(() => {
    setD(null);
    if (!share) return;
    api("GET", NB + "/view/folders?share=" + enc(share) + "&path=" + enc(path)).then(setD).catch((e) => { fail(e); if (path) setPath(""); });
  }, [share, path]);
  const save = async () => {
    await api("POST", NB + "/view/waiting/" + enc(dev.device) + "/accept", { share, path });
    onDone();
  };
  const up = () => setPath(path.includes("/") ? path.replace(/\/[^/]*$/, "") : "");
  return html`<${FormDialog} title=${t("nas.kv.accepttitle", dev.name)} submit=${t("nas.kv.accept")} onSubmit=${save} onClose=${onClose}>
    <p>${t("nas.kv.acceptnum")} <b class="mono" style="font-size:1.6em;letter-spacing:.15em">${dev.check}</b></p>
    ${shares.length === 0 ? html`<p class="warn">${t("nas.kv.noshares")}</p>` : html`
    <label>${t("nas.kv.share")}<select value=${share} onChange=${(e) => { setShare(e.target.value); setPath(""); }}>
      ${shares.map((n) => html`<option value=${n}>${n}</option>`)}</select></label>
    <div><div class="small">${t("nas.kv.folder")}</div>
      <p class="mono">${share}${path ? "/" + path : ""} ${!path && html`<span class="muted small">(${t("nas.kv.whole")})</span>`}
        ${path && html` <button type="button" class="btn" onClick=${up}>${t("nas.kv.up")}</button>`}</p>
      ${!d ? html`<${Spinner} />` : html`
        ${(d.dirs || []).length === 0 ? html`<p class="muted small">${t("nas.kv.nosub")}</p>`
          : html`<div style="max-height:14em;overflow-y:auto;overflow-x:hidden;border:1px solid var(--border)">${d.dirs.map((n) => html`<div>
              <button type="button" class="btn" style="border:0;display:block;box-sizing:border-box;width:100%;text-align:left" onClick=${() => setPath(path ? path + "/" + n : n)}>${n}/</button></div>`)}</div>`}
        <p class="muted small">${t("nas.kv.nphotos", d.photos)}</p>`}
    </div>`}
  <//>`;
}

function View({ admin }) {
  const [d, setD] = useState(null);
  const [err, setErr] = useState(null);
  const [shares, setShares] = useState([]);
  const [dlg, setDlg] = useState(null);
  const [k, setK] = useState(0);
  const reload = () => setK((x) => x + 1);
  useEffect(() => { api("GET", NB + "/view").then((r) => { setD(r); setErr(null); }).catch(setErr); }, [k]);
  // a device that scanned the code should show up without a click
  useEffect(() => { const id = setInterval(reload, 3000); return () => clearInterval(id); }, []);
  useEffect(() => { api("GET", NB + "/shares").then((r) => setShares(((r && r.shares) || r || []).map((x) => x.name))).catch(() => {}); }, []);
  if (err) return html`<div class="card"><h3>${t("nas.kv.title")}</h3><p class=${err.status === 404 ? "warn" : "error"}>${err.status === 404 ? t("nas.kv.old") : err.message}</p></div>`;
  if (!d) return html`<${Spinner} />`;
  const sw = async (on) => {
    if (!on && !await ask(t("nas.kv.offq"))) return;
    try { setD(await api("PUT", NB + "/view", { enabled: on })); } catch (e) { fail(e); }
  };
  const deny = async (x) => { try { await api("DELETE", NB + "/view/waiting/" + enc(x.device)); reload(); } catch (e) { fail(e); } };
  const remove = async (x) => {
    if (!await ask(t("nas.kv.removeq", x.name))) return;
    try { await api("DELETE", NB + "/view/devices/" + enc(x.device)); reload(); } catch (e) { fail(e); }
  };
  const port = d.listening ? d.listening.replace(/^.*:/, "") : d.port;
  let addrs = "";
  try { addrs = d.code ? JSON.parse(d.code).addresses.join(", ") : ""; } catch (e) { addrs = ""; }
  const waiting = d.waiting || [], devs = d.devices || [];
  return html`
    <div class="card"><${Head} title=${t("nas.kv.title")} label=${admin && t(d.enabled ? "nas.kv.off" : "nas.kv.on")} onNew=${() => sw(!d.enabled)} />
      <p class="muted small">${t("nas.kv.what", d.port)}</p>
      <p class="small">${!d.enabled ? html`<span class="badge">${t("nas.kv.offb")}</span> ${t("nas.kv.isoff")}`
        : d.listening ? html`<span class="badge ok">${t("nas.kv.onb")}</span> ${t("nas.kv.listening", port)}`
        : html`<span class="badge" style="color:var(--danger);border-color:var(--danger)">${t("nas.kv.onb")}</span> ${t("nas.kv.notlistening", port)}`}</p>
    </div>
    ${d.enabled && html`<div class="card"><h3>${t("nas.kv.code")}</h3>
      ${d.qr ? html`<div style="display:flex;gap:1.5em;flex-wrap:wrap;align-items:flex-start">
          <div style="width:15em;height:15em;flex:none;background:#fff" dangerouslySetInnerHTML=${{ __html: d.qr }}></div>
          <div class="stack" style="flex:1;min-width:16em"><p class="muted small">${t("nas.kv.codewhat")}</p>
            <p class="muted small">${t("nas.kv.addrnote", addrs)}</p>
            <p class="mono small" style="word-break:break-all;user-select:all">${d.code}</p></div></div>`
        : html`<p class="error">${t("nas.kv.nocode", d.code_error || "")}</p>`}
    </div>
    <div class="card"><h3>${t("nas.kv.waiting")}</h3>
      ${waiting.length === 0 ? html`<p class="muted">${t("nas.kv.nowaiting")}</p>` : html`<p class="warn small">${t("nas.kv.checkhint")}</p>
        <div class="table-wrap"><table class="data plain">
        <thead><tr><th>${t("nas.kv.name")}</th><th>${t("nas.kv.check")}</th><th>${t("nas.kv.from")}</th><th>${t("nas.kv.asked")}</th><th></th></tr></thead>
        <tbody>${waiting.map((x) => html`<tr><td><b>${x.name}</b></td><td class="mono" style="font-size:1.4em;letter-spacing:.15em">${x.check}</td>
          <td class="mono">${x.from}</td><td>${fmtTime(x.asked)}</td>
          <td>${admin && html`<button class="btn primary" onClick=${() => setDlg(x)}>${t("nas.kv.accept")}</button> <button class="btn" onClick=${() => deny(x)}>${t("nas.kv.deny")}</button>`}</td></tr>`)}</tbody></table></div>`}
    </div>`}
    ${(d.enabled || devs.length > 0) && html`<div class="card"><h3>${t("nas.kv.devices")}</h3>
      ${devs.length === 0 ? html`<p class="muted">${t("nas.kv.nodevices")}</p>` : html`<div class="table-wrap"><table class="data plain">
        <thead><tr><th>${t("nas.kv.name")}</th><th>${t("nas.kv.folder")}</th><th>${t("nas.kv.paired")}</th><th>${t("nas.kv.seen")}</th><th></th></tr></thead>
        <tbody>${devs.map((x) => html`<tr><td><b>${x.name}</b> <span class="muted small mono">${x.device}</span></td><td class="mono">${x.share}${x.path ? "/" + x.path : ""}</td>
          <td>${fmtTime(x.paired)}</td><td>${x.seen ? fmtTime(x.seen) : html`<span class="muted">${t("nas.kv.notseen")}</span>`}</td>
          <td>${admin && html`<button class="btn danger" onClick=${() => remove(x)}>${t("nas.kv.remove")}</button>`}</td></tr>`)}</tbody></table></div>`}
    </div>`}
    ${dlg && html`<${ViewAccept} dev=${dlg} shares=${shares} onDone=${() => { setDlg(null); reload(); }} onClose=${() => setDlg(null)} />`}`;
}

// The sub-tabs: one thing per page instead of one long page.
export const tabs = ["overview", "storage", "hardware", "shares", "users", "iscsi", "network", "backups", "move", "view"];
export const tabLabel = (k) => t("nas.tab." + k);

export default function Page({ base, tab, here, admin, info, st, tick, bump }) {
  NB = base;
  const errs = st && st.last_apply && st.last_apply.errors ? st.last_apply.errors : [];
  const host = (info.addresses && info.addresses[0]) || info.hostname;
  const pools = (st && st.pools) || [];
  return html`<div class="stack" key=${info.id}>
    ${tab === "overview" && html`
      <div class="card"><h3>${info.name || "keelNAS"} <span class="muted small">${info.hostname} · ${host} · ${info.version}</span></h3>
        ${st && html`<div class="small">
          <span class=${"badge" + (st.services && st.services.smbd ? " ok" : "")}>SMB</span>${" "}
          <span class=${"badge" + (st.services && st.services.ctld ? " ok" : "")}>iSCSI</span>
          <span class="muted"> ${t("nas.mem", gib(st.memory.free), gib(st.memory.total), gib(st.memory.arc))}</span></div>`}
        ${errs.length > 0 && html`<p class="error small">${errs.join(" · ")}</p>`}</div>
      <${Alerts} tick=${tick} />
      <div class="card"><h3>${t("nas.storage")}</h3>
        ${pools.length === 0 && html`<p class="muted">${t("nas.nostorage")} <a href=${here + "storage"}>${t("nas.tab.storage")} →</a></p>`}
        ${pools.map((p, i) => html`<div style="margin-bottom:10px"><b>${t("nas.storagen", i + 1)}</b> <${Health} h=${p.health} /> <${Protected} p=${p} />
          <span class="muted small"> ${gib(p.used)} / ${gib(p.size)}</span><${Bar} pct=${p.size ? (100 * p.used) / p.size : 0} /></div>`)}</div>`}
    ${tab === "storage" && html`<${Storage} admin=${admin} onChange=${bump} />`}
    ${tab === "hardware" && html`<${Hardware} />`}
    ${tab === "shares" && html`<${Shares} admin=${admin} host=${host} tick=${tick} />`}
    ${tab === "users" && html`<${Users} admin=${admin} tick=${tick} inst=${info.id} onChange=${bump} />`}
    ${tab === "iscsi" && html`<${LUNs} admin=${admin} tick=${tick} />`}
    ${tab === "network" && html`<${Net} admin=${admin} />`}
    ${tab === "backups" && html`<${Backups} admin=${admin} tick=${tick} />`}
    ${tab === "move" && html`<${Syncs} admin=${admin} tick=${tick} /><${Moves} admin=${admin} tick=${tick} /><${MoveSource} admin=${admin} tick=${tick} />`}
    ${tab === "view" && html`<${View} admin=${admin} />`}
  </div>`;
}
