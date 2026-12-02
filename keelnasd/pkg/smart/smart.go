// Package smart reads what smartctl says about a disk, in its JSON form (smartctl -j). keelOS's
// hardware page, keelNAS's hardware page and daily check, and the burn-in's before/after counters
// (pkg/disktest) all read it here, the same way.
package smart

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Info is one disk's answer to smartctl -j (-a, -x, or -i -H -A). Pointers are nil when the
// disk does not report the value.
type Info struct {
	Serial   string `json:"serial,omitempty"`
	Model    string `json:"model,omitempty"`
	Firmware string `json:"firmware,omitempty"`
	Protocol string `json:"protocol,omitempty"` // ATA, NVMe, SCSI
	// RPM: a spinning disk's rotation rate (0: an SSD or not said); Rotation: what the disk
	// said, 0 for an SSD, nil when it said nothing
	RPM      int  `json:"rpm,omitempty"`
	Rotation *int `json:"rotation_rate,omitempty"`
	// FormFactor: "2.5", "3.5", "1.8", "M.2", "mSATA…", "" when the disk says nothing
	FormFactor string `json:"form_factor,omitempty"`
	// Health: "passed", "failed", or "" (no SMART status: a virtual disk, smartctl could not
	// talk to it, or Standby)
	Health string `json:"health,omitempty"`
	// Standby: smartctl -n standby left a sleeping disk asleep; nothing else was read
	Standby bool   `json:"standby,omitempty"`
	Temp    *int   `json:"temp,omitempty"`  // °C
	Hours   *int64 `json:"hours,omitempty"` // power-on hours
	// NVMe: percentage used (100: rated life reached), media errors, the health log's critical
	// warning bits, available spare and its threshold (percent), unsafe shutdowns
	Wear            *int   `json:"wear,omitempty"`
	MediaErrors     *int64 `json:"media_errors,omitempty"`
	CriticalWarning *int   `json:"critical_warning,omitempty"`
	Spare           *int   `json:"spare,omitempty"`
	SpareThreshold  *int   `json:"spare_threshold,omitempty"`
	UnsafeShutdowns *int64 `json:"unsafe_shutdowns,omitempty"`
	// ATA attributes 5, 197, 198, 187 (the low 32 bits of the raw value)
	Reallocated    *int64 `json:"reallocated,omitempty"`
	Pending        *int64 `json:"pending,omitempty"`
	OfflineUncorr  *int64 `json:"offline_uncorrectable,omitempty"`
	ReportedUncorr *int64 `json:"reported_uncorrect,omitempty"`
	// SCSI/SAS: the grown defect list and the error counter log's uncorrected errors and
	// reads corrected by rereading
	GrownDefects     *int64 `json:"grown_defects,omitempty"`
	ReadUncorrected  *int64 `json:"read_uncorrected,omitempty"`
	WriteUncorrected *int64 `json:"write_uncorrected,omitempty"`
	ReadRereads      *int64 `json:"read_rereads,omitempty"`
	// Phys: a SAS disk's phys and their error counters (smartctl -x or -l sasphy; nil: not read)
	Phys []Phy `json:"sas_phys,omitempty"`
}

// Phy is one phy of a SAS disk's port (the Protocol Specific port log page): its errors on the
// link since the disk powered up. A cable, backplane or slot that is bad makes them grow while
// the disk works; inserting a disk leaves a one-time count.
type Phy struct {
	Port         int    `json:"port"` // relative target port id
	Phy          int    `json:"phy"`
	Attached     string `json:"attached,omitempty"` // attached device type ("no device attached")
	InvalidDword int64  `json:"invalid_dword"`
	Disparity    int64  `json:"disparity"`  // running disparity errors
	LossSync     int64  `json:"loss_sync"`  // loss of DWORD synchronization
	ResetProblem int64  `json:"reset_prob"` // phy reset problems
}

// LinkErrors: the counters that say the link is bad, added up.
func (p Phy) LinkErrors() int64 { return p.InvalidDword + p.Disparity + p.LossSync + p.ResetProblem }

// parsePhys reads the scsi_sas_port_N objects of smartctl -j -x (or -l sasphy).
func parsePhys(j []byte) []Phy {
	var top map[string]json.RawMessage
	if json.Unmarshal(j, &top) != nil {
		return nil
	}
	var out []Phy
	for k, v := range top {
		if !strings.HasPrefix(k, "scsi_sas_port_") {
			continue
		}
		var port map[string]json.RawMessage
		if json.Unmarshal(v, &port) != nil {
			continue
		}
		var id int
		json.Unmarshal(port["relative_target_port_id"], &id)
		for pk, pv := range port {
			if !strings.HasPrefix(pk, "phy_") {
				continue
			}
			var x struct {
				ID       int    `json:"identifier"`
				Attached string `json:"attached_device_type"`
				Invalid  int64  `json:"invalid_dword_count"`
				Disp     int64  `json:"running_disparity_error_count"`
				Loss     int64  `json:"loss_of_dword_synchronization_count"`
				Reset    int64  `json:"phy_reset_problem_count"`
			}
			if json.Unmarshal(pv, &x) != nil {
				continue
			}
			out = append(out, Phy{Port: id, Phy: x.ID, Attached: x.Attached, InvalidDword: x.Invalid, Disparity: x.Disp, LossSync: x.Loss, ResetProblem: x.Reset})
		}
	}
	slices.SortFunc(out, func(a, b Phy) int { return cmp.Or(a.Port-b.Port, a.Phy-b.Phy) })
	return out
}

// Parse reads smartctl -j's answer. ok is false only when it is not JSON. smartctl's exit status
// is a bit mask, often not 0 for a readable answer (logged errors), so only the JSON counts; bit 3
// (the disk says it is failing) makes Health "failed" too.
func Parse(j []byte) (Info, bool) {
	var s struct {
		Smartctl struct {
			ExitStatus int `json:"exit_status"`
			Messages   []struct {
				String string `json:"string"`
			} `json:"messages"`
		} `json:"smartctl"`
		Serial   string `json:"serial_number"`
		Model    string `json:"model_name"`
		Product  string `json:"scsi_model_name"`
		Firmware string `json:"firmware_version"`
		Revision string `json:"scsi_revision"`
		Device   struct {
			Protocol string `json:"protocol"`
		} `json:"device"`
		Rotation   *int `json:"rotation_rate"`
		FormFactor *struct {
			Name string `json:"name"`
		} `json:"form_factor"`
		Status *struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		Temperature *struct {
			Current int `json:"current"`
		} `json:"temperature"`
		PowerOn *struct {
			Hours int64 `json:"hours"`
		} `json:"power_on_time"`
		NVMe *struct {
			Critical        int   `json:"critical_warning"`
			PercentageUsed  int   `json:"percentage_used"`
			MediaErrors     int64 `json:"media_errors"`
			Spare           int   `json:"available_spare"`
			SpareThreshold  int   `json:"available_spare_threshold"`
			UnsafeShutdowns int64 `json:"unsafe_shutdowns"`
		} `json:"nvme_smart_health_information_log"`
		ATA *struct {
			Table []struct {
				ID  int `json:"id"`
				Raw struct {
					Value int64 `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
		Grown *int64 `json:"scsi_grown_defect_list"`
		Log   *struct {
			Read *struct {
				N       int64 `json:"total_uncorrected_errors"`
				Rereads int64 `json:"errors_corrected_by_rereads_rewrites"`
			} `json:"read"`
			Write *struct {
				N int64 `json:"total_uncorrected_errors"`
			} `json:"write"`
		} `json:"scsi_error_counter_log"`
	}
	var d Info
	if json.Unmarshal(j, &s) != nil {
		return d, false
	}
	d.Serial, d.Model, d.Firmware, d.Protocol = s.Serial, s.Model, s.Firmware, s.Device.Protocol
	if d.Model == "" {
		d.Model = s.Product
	}
	if d.Firmware == "" {
		d.Firmware = s.Revision
	}
	d.Rotation = s.Rotation
	if s.Rotation != nil && *s.Rotation > 1 {
		d.RPM = *s.Rotation
	}
	if s.FormFactor != nil {
		d.FormFactor = FormFactor(s.FormFactor.Name)
	}
	switch {
	case s.Status == nil || s.Status.Passed == nil:
		// "Device is in STANDBY mode, exit(2)" (or SLEEP): -n standby left it asleep. Bit 1 of
		// the exit status alone is not that: it is also "could not open / no SMART"
		for _, m := range s.Smartctl.Messages {
			if strings.Contains(m.String, "STANDBY mode") || strings.Contains(m.String, "SLEEP mode") {
				d.Standby = true
			}
		}
	case !*s.Status.Passed || s.Smartctl.ExitStatus&8 != 0:
		d.Health = "failed"
	default:
		d.Health = "passed"
	}
	if s.Temperature != nil && s.Temperature.Current > 0 {
		t := s.Temperature.Current
		d.Temp = &t
	}
	if s.PowerOn != nil {
		h := s.PowerOn.Hours
		d.Hours = &h
	}
	if n := s.NVMe; n != nil {
		d.Wear, d.MediaErrors, d.CriticalWarning = &n.PercentageUsed, &n.MediaErrors, &n.Critical
		d.Spare, d.SpareThreshold, d.UnsafeShutdowns = &n.Spare, &n.SpareThreshold, &n.UnsafeShutdowns
	}
	if s.ATA != nil {
		for _, a := range s.ATA.Table {
			v := a.Raw.Value & 0xffffffff // the low 32 bits; vendors put other things above
			switch a.ID {
			case 5:
				d.Reallocated = &v
			case 197:
				d.Pending = &v
			case 198:
				d.OfflineUncorr = &v
			case 187:
				d.ReportedUncorr = &v
			}
		}
	}
	d.GrownDefects = s.Grown
	if s.Log != nil {
		if s.Log.Read != nil {
			d.ReadUncorrected, d.ReadRereads = &s.Log.Read.N, &s.Log.Read.Rereads
		}
		if s.Log.Write != nil {
			d.WriteUncorrected = &s.Log.Write.N
		}
	}
	d.Phys = parsePhys(j)
	return d, true
}

// Counts are the error counters a burn-in compares before and after (pkg/disktest). nil: the disk
// does not report it.
type Counts struct {
	Health string `json:"health,omitempty"` // passed, failed, "" (no SMART)
	// SCSI/SAS: the grown defect list, uncorrected errors in the error counter log
	GrownDefects     *int64 `json:"grown_defects,omitempty"`
	ReadUncorrected  *int64 `json:"read_uncorrected,omitempty"`
	WriteUncorrected *int64 `json:"write_uncorrected,omitempty"`
	// ReadRereads: reads the disk got right only by reading again ("errors corrected by
	// rereads/rewrites", SAS): what the zeros just written cost to read back shows how weak the
	// flash is (3 for a sound Sun 1.6T SAS SSD over a whole read, ~900 000 for two aged ones of
	// the same model that read just as fast and without an error)
	ReadRereads *int64 `json:"read_rereads,omitempty"`
	Rotation    *int   `json:"rotation_rate,omitempty"` // rpm; 0: an SSD
	// ATA: attributes 5, 197, 198, 187
	Reallocated     *int64 `json:"reallocated,omitempty"`
	Pending         *int64 `json:"pending,omitempty"`
	OfflineUncorr   *int64 `json:"offline_uncorrectable,omitempty"`
	ReportedUncorr  *int64 `json:"reported_uncorrect,omitempty"`
	MediaErrors     *int64 `json:"media_errors,omitempty"` // NVMe
	CriticalWarning *int   `json:"critical_warning,omitempty"`
	Phys            []Phy  `json:"sas_phys,omitempty"` // SAS: the link's error counters per phy
}

// Counts: the error counters out of d.
func (d Info) Counts() Counts {
	return Counts{Health: d.Health, GrownDefects: d.GrownDefects, ReadUncorrected: d.ReadUncorrected,
		WriteUncorrected: d.WriteUncorrected, ReadRereads: d.ReadRereads, Rotation: d.Rotation,
		Reallocated: d.Reallocated, Pending: d.Pending, OfflineUncorr: d.OfflineUncorr,
		ReportedUncorr: d.ReportedUncorr, MediaErrors: d.MediaErrors, CriticalWarning: d.CriticalWarning, Phys: d.Phys}
}

// Device is one device of smartctl --scan: its node and -d type.
type Device struct{ Name, Type string }

// ParseScan reads smartctl --scan -j, leaving out enclosures (/dev/sesN) and pass-through nodes
// (/dev/passN: the same disks again) and devices without a type.
func ParseScan(j []byte) ([]Device, error) {
	var sc struct {
		Devices []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(j, &sc); err != nil {
		return nil, err
	}
	var res []Device
	for _, d := range sc.Devices {
		if strings.HasPrefix(d.Name, "/dev/ses") || strings.HasPrefix(d.Name, "/dev/pass") || d.Type == "" {
			continue
		}
		typ := d.Type
		if typ == "scsi" {
			// --scan does not open the device: a SATA disk on a SAS HBA is "scsi" there, and
			// -d scsi then reads only what the HBA translates (temperature, no power-on hours,
			// no attributes). auto finds SAT by itself (DX360 E208i-a, WD Red, 2026-11-30)
			typ = "auto"
		}
		res = append(res, Device{d.Name, typ})
	}
	return res, nil
}

// FormFactor shortens smartctl's form factor name: "2.5 inches" -> "2.5", "less than 1.8
// inches" -> "1.8"; M.2 and mSATA as they are; "" for anything else.
func FormFactor(n string) string {
	if m := ffRE.FindStringSubmatch(n); m != nil {
		return m[1]
	}
	if strings.HasPrefix(n, "M.2") || strings.HasPrefix(n, "mSATA") {
		return n
	}
	if strings.HasPrefix(n, "less than 1.8") {
		return "1.8"
	}
	return ""
}

var ffRE = regexp.MustCompile(`^(\d\.\d) inch`)
