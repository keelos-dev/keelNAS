package smart

import "testing"

func TestParseCounts(t *testing.T) {
	sas := `{"serial_number":"S1","smart_status":{"passed":true},"scsi_grown_defect_list":3,"rotation_rate":0,
	  "scsi_error_counter_log":{"read":{"total_uncorrected_errors":0,"errors_corrected_by_rereads_rewrites":7},"write":{"total_uncorrected_errors":2}}}`
	d, ok := Parse([]byte(sas))
	c := d.Counts()
	if !ok || d.Serial != "S1" || c.Health != "passed" || *c.GrownDefects != 3 || *c.ReadUncorrected != 0 || *c.ReadRereads != 7 ||
		*c.WriteUncorrected != 2 || c.Pending != nil || *c.Rotation != 0 || d.RPM != 0 {
		t.Errorf("sas: %+v", c)
	}
	ata := `{"serial_number":"A1","smart_status":{"passed":false},"rotation_rate":7200,"ata_smart_attributes":{"table":[
	  {"id":5,"raw":{"value":8}},{"id":197,"raw":{"value":4294967297}},{"id":198,"raw":{"value":1}},{"id":187,"raw":{"value":0}}]}}`
	d, ok = Parse([]byte(ata))
	c = d.Counts()
	if !ok || c.Health != "failed" || *c.Reallocated != 8 || *c.Pending != 1 || *c.OfflineUncorr != 1 || *c.ReportedUncorr != 0 ||
		c.GrownDefects != nil || d.RPM != 7200 {
		t.Errorf("ata: %+v", c)
	}
	nv := `{"serial_number":"N1","temperature":{"current":41},"nvme_smart_health_information_log":{"critical_warning":0,"media_errors":5,
	  "percentage_used":3,"available_spare":100,"available_spare_threshold":10,"unsafe_shutdowns":12}}`
	d, ok = Parse([]byte(nv))
	if !ok || *d.MediaErrors != 5 || *d.CriticalWarning != 0 || *d.Wear != 3 || *d.Spare != 100 || *d.SpareThreshold != 10 ||
		*d.UnsafeShutdowns != 12 || *d.Temp != 41 || d.Health != "" {
		t.Errorf("nvme: %+v", d)
	}
	if _, ok := Parse([]byte(`not json`)); ok {
		t.Error("not json parsed")
	}
}

func TestParseStatus(t *testing.T) {
	if d, _ := Parse([]byte(`{"smartctl":{"exit_status":8},"smart_status":{"passed":true}}`)); d.Health != "failed" {
		t.Errorf("exit bit 3: %q", d.Health)
	}
	if d, _ := Parse([]byte(`{"smartctl":{"exit_status":2,"messages":[{"string":"Device is in STANDBY mode, exit(2)"}]}}`)); !d.Standby || d.Health != "" {
		t.Errorf("standby: %+v", d)
	}
	if d, _ := Parse([]byte(`{"smartctl":{"exit_status":2,"messages":[{"string":"Read SMART/Health Information Log failed"}]}}`)); d.Standby {
		t.Error("an error is not standby")
	}
	if d, _ := Parse([]byte(`{"temperature":{"current":0}}`)); d.Temp != nil {
		t.Error("0 °C is no temperature")
	}
	if d, _ := Parse([]byte(`{"scsi_model_name":"M","scsi_revision":"R1"}`)); d.Model != "M" || d.Firmware != "R1" {
		t.Errorf("scsi identity: %+v", d)
	}
}

func TestParseScan(t *testing.T) {
	j := `{"devices":[{"name":"/dev/da0","type":"scsi"},{"name":"/dev/ses0","type":"scsi"},{"name":"/dev/pass1","type":"atacam"},
	  {"name":"/dev/nvme0","type":"nvme"},{"name":"/dev/x","type":""}]}`
	d, err := ParseScan([]byte(j))
	if err != nil || len(d) != 2 || d[0] != (Device{"/dev/da0", "auto"}) || d[1] != (Device{"/dev/nvme0", "nvme"}) {
		t.Errorf("%v %v", d, err)
	}
	if _, err := ParseScan([]byte("x")); err == nil {
		t.Error("no error")
	}
}

func TestFormFactor(t *testing.T) {
	for in, want := range map[string]string{"2.5 inches": "2.5", "3.5 inches": "3.5", "1.8 inches": "1.8", "less than 1.8 inches": "1.8", "M.2": "M.2", "": ""} {
		if got := FormFactor(in); got != want {
			t.Errorf("FormFactor(%q) = %q, want %q", in, got, want)
		}
	}
}
