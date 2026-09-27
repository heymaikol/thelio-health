package health

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// util-linux emits inode counts as strings and byte counts as numbers.
type numeric float64

func (n *numeric) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return fmt.Errorf("null counter")
	}
	s := strings.Trim(string(b), "\"")
	v, e := number(s)
	if e != nil || v != float64(int64(v)) {
		return fmt.Errorf("invalid counter")
	}
	*n = numeric(v)
	return nil
}

type Mount struct {
	Target     string   `json:"target"`
	Type       string   `json:"fstype"`
	Options    string   `json:"options"`
	Size       *numeric `json:"size"`
	Available  *numeric `json:"avail"`
	Inodes     *numeric `json:"ino.total"`
	FreeInodes *numeric `json:"ino.avail"`
}

func ParseMounts(b []byte) ([]Mount, error) {
	var raw struct {
		Filesystems []json.RawMessage `json:"filesystems"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	if raw.Filesystems == nil {
		return nil, fmt.Errorf("missing filesystems")
	}
	mounts := []Mount{}
	invalid := false
	for _, record := range raw.Filesystems {
		var m Mount
		if json.Unmarshal(record, &m) != nil || m.Target == "" || m.Type == "" {
			invalid = true
			continue
		}
		mounts = append(mounts, m)
	}
	if invalid {
		return mounts, fmt.Errorf("invalid mount record")
	}
	return mounts, nil
}

func SpaceSeverity(percent float64) Severity {
	if percent <= 0 {
		return Critical
	}
	if percent <= 10 {
		return Warning
	}
	return Pass
}
func (c *Collector) storage() {
	r := c.command("findmnt", "--df", "--json", "--bytes", "--list", "--output", "TARGET,FSTYPE,OPTIONS,SIZE,AVAIL,INO.TOTAL,INO.AVAIL", "--types", "btrfs,ext4,xfs,vfat,ext3,ext2,f2fs,zfs")
	mounts, e := ParseMounts(r.Stdout)
	if r.Failure != "" || r.Code != 0 {
		c.unknown("storage.mounts", "Storage", "findmnt", failure(r))
	}
	if len(mounts) == 0 && r.Failure == "" && r.Code == 0 {
		c.unknown("storage.mounts", "Storage", "findmnt", "No valid local filesystem data")
	} else if len(mounts) > 0 {
		if e != nil {
			c.unknown("storage.mounts.parse", "Storage", "findmnt", "Some mount records are invalid; valid mounts are still evaluated")
		}
		for i, m := range mounts {
			id := fmt.Sprintf("storage.fs.%d", i)
			if m.Size == nil || m.Available == nil || *m.Size <= 0 || *m.Available > *m.Size {
				c.unknown(id, "Storage", "findmnt", "Missing or invalid filesystem capacity")
				continue
			}
			pct := float64(*m.Available / *m.Size) * 100
			if pct < 0 {
				pct = 0
			}
			sev := SpaceSeverity(pct)
			why, next := "", ""
			if sev != Pass {
				why = "Low available space can prevent writes and updates."
				next = "Review disk usage and backups before removing unneeded files."
			}
			c.add(id, "Storage", sev, "Filesystem available space", fmt.Sprintf("%s (%s): %.1f GiB available, %.1f%%", m.Target, m.Type, float64(*m.Available)/1073741824, pct), "findmnt --df", why, next)
			if m.Inodes == nil || m.FreeInodes == nil || *m.Inodes < 0 || *m.FreeInodes < 0 || *m.FreeInodes > *m.Inodes {
				c.unknown(id+".inodes", "Storage", "findmnt", "Missing or invalid inode counters")
			} else if *m.Inodes > 0 {
				p := float64(*m.FreeInodes / *m.Inodes) * 100
				s := SpaceSeverity(p)
				if s != Pass {
					c.add(id+".inodes", "Storage", s, "Filesystem inode pressure", fmt.Sprintf("%s: %.1f%% inodes available", m.Target, p), "findmnt --df", "New files may fail even when bytes remain available.", "Inspect directories containing many small files before deleting anything.")
				}
			}
			if strings.Contains(","+m.Options+",", ",ro,") {
				c.add(id+".readonly", "Storage", Info, "Read-only mount observed", m.Target+" is read-only in this mount namespace", "findmnt", "Intentional read-only mounts and sandbox restrictions are normal; journal errors are evaluated separately.", "")
			}
		}
	}
	if c.Options.Quick {
		c.add("storage.smart.skipped", "Storage", Info, "Drive health checks skipped", "Quick mode skips SMART device queries", "mode", "", "")
		return
	}
	c.driveHealth()
}

func (c *Collector) driveHealth() {
	r := c.command("lsblk", "--json", "--nodeps", "--output", "NAME,TYPE")
	var devices struct {
		Devices []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"blockdevices"`
	}
	if r.Failure != "" || r.Code != 0 {
		c.unknown("storage.devices", "Storage", "lsblk", failure(r))
		return
	}
	if json.Unmarshal(r.Stdout, &devices) != nil || devices.Devices == nil {
		c.unknown("storage.devices", "Storage", "lsblk", "Malformed block device data")
		return
	}
	count := 0
	seen := map[string]bool{}
	for _, d := range devices.Devices {
		if d.Type != "disk" || strings.HasPrefix(d.Name, "zram") || strings.HasPrefix(d.Name, "loop") || !regexp.MustCompile(`^[a-zA-Z0-9_-]+$`).MatchString(d.Name) {
			continue
		}
		id := fmt.Sprintf("storage.smart.%d", count)
		// Query whole sd/hd disks and one namespace per NVMe controller. Logical
		// layers appear separately in lsblk; their physical disks are still listed.
		if !storageDeviceName.MatchString(d.Name) {
			c.unknown(id, "Storage", "lsblk", d.Name+": virtual or unsupported disk interface; no SMART query attempted")
			count++
			continue
		}
		key := d.Name
		if match := nvmeName.FindStringSubmatch(d.Name); match != nil {
			key = match[1]
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		count++
		r = c.command("smartctl", smartArgs(d.Name)...)
		smart, err := ParseSMART(r.Stdout)
		failingBits := r.Code >= 0 && r.Code <= 255 && r.Code&24 != 0
		if r.Failure != "" && !smart.usable() && !failingBits {
			hint := ""
			if r.Failure == "permission denied" && !c.Options.Privileged {
				hint = "; optional read-only access: sudo ./bin/thelio-health storage --privileged"
			}
			c.unknown(id, "Storage", "smartctl", d.Name+": "+failure(r)+hint)
			continue
		}
		if r.Failure != "" {
			c.unknown(id+".command", "Storage", "smartctl", d.Name+": "+failure(r))
		}
		if err != nil {
			if !smart.usable() && !failingBits {
				c.unknown(id, "Storage", "smartctl", fmt.Sprintf("%s: SMART health fields unavailable (exit %d); device inaccessible, asleep, unsupported, or malformed response", d.Name, r.Code))
				continue
			}
			c.unknown(id+".parse", "Storage", "smartctl", "Some SMART fields are invalid; independent valid health fields are still evaluated")
		}
		start := len(c.report.Findings)
		c.evaluateSMART(id, d.Name, smart, r.Code)
		if err != nil || r.Failure != "" {
			for i := start; i < len(c.report.Findings); i++ {
				if c.report.Findings[i].Severity == Pass {
					c.report.Findings[i].Severity = Unknown
					c.report.Findings[i].Evidence += "; incomplete response; healthy conclusion unavailable"
				}
			}
		}
	}
	if count == 0 {
		c.unknown("storage.devices", "Storage", "lsblk", "No physical disks visible")
	}
}

type ataErrorLog struct {
	Count *uint64 `json:"count"`
}

type ataSelfTestLog struct {
	Total    *uint64 `json:"error_count_total"`
	Outdated *uint64 `json:"error_count_outdated"`
}

type SMART struct {
	Model       string                    `json:"model_name"`
	InDatabase  bool                      `json:"in_smartctl_database"`
	ErrorLog    map[string]ataErrorLog    `json:"ata_smart_error_log"`
	SelfTestLog map[string]ataSelfTestLog `json:"ata_smart_self_test_log"`
	Status      *struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	NVMe *struct {
		TemperatureSensors []*float64 `json:"temperature_sensors"`
		UnsafeShutdowns    *uint64    `json:"unsafe_shutdowns"`
		ErrorEntries       *uint64    `json:"num_err_log_entries"`
		PowerCycles        *uint64    `json:"power_cycles"`
		PowerHours         *uint64    `json:"power_on_hours"`
		BusyMinutes        *uint64    `json:"controller_busy_time"`
		CriticalWarning    *uint64    `json:"critical_warning"`
		Used               *float64   `json:"percentage_used"`
		MediaErrors        *uint64    `json:"media_errors"`
		Spare              *float64   `json:"available_spare"`
		SpareThreshold     *float64   `json:"available_spare_threshold"`
	} `json:"nvme_smart_health_information_log"`
	ATA *struct {
		Table []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
			Raw  struct {
				Value *uint64 `json:"value"`
			} `json:"raw"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	Temperature *struct {
		Current      *float64 `json:"current"`
		OperatingMax *float64 `json:"op_limit_max"`
		CriticalMax  *float64 `json:"critical_limit_max"`
	} `json:"temperature"`
}

func (s SMART) usable() bool {
	return (s.Status != nil && s.Status.Passed != nil) || (s.NVMe != nil && s.NVMe.CriticalWarning != nil) || s.ATA != nil
}
func ParseSMART(b []byte) (SMART, error) {
	var s SMART
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return s, err
	}
	invalid := false
	for key, dest := range map[string]any{
		"model_name": &s.Model, "in_smartctl_database": &s.InDatabase,
		"ata_smart_error_log": &s.ErrorLog, "ata_smart_self_test_log": &s.SelfTestLog,
	} {
		if raw, ok := fields[key]; ok && json.Unmarshal(raw, dest) != nil {
			invalid = true
			// Never evaluate partially decoded history.
			switch key {
			case "model_name":
				s.Model = ""
			case "in_smartctl_database":
				s.InDatabase = false
			case "ata_smart_error_log":
				s.ErrorLog = nil
			case "ata_smart_self_test_log":
				s.SelfTestLog = nil
			}
		}
	}
	for _, log := range s.SelfTestLog {
		if log.Total != nil && log.Outdated != nil && *log.Outdated > *log.Total {
			s.SelfTestLog = nil
			invalid = true
			break
		}
	}
	if raw, ok := fields["smart_status"]; ok {
		if json.Unmarshal(raw, &s.Status) != nil {
			s.Status = nil
			invalid = true
		}
	}
	if raw, ok := fields["nvme_smart_health_information_log"]; ok {
		if json.Unmarshal(raw, &s.NVMe) != nil {
			s.NVMe = nil
			invalid = true
		}
	}
	if raw, ok := fields["ata_smart_attributes"]; ok {
		if json.Unmarshal(raw, &s.ATA) != nil {
			s.ATA = nil
			invalid = true
		}
	}
	if raw, ok := fields["temperature"]; ok {
		if json.Unmarshal(raw, &s.Temperature) != nil {
			s.Temperature = nil
			invalid = true
		}
	}
	if n := s.NVMe; n != nil {
		if n.Used != nil && (*n.Used < 0 || *n.Used > 255) {
			n.Used = nil
			invalid = true
		}
		if n.Spare != nil && (*n.Spare < 0 || *n.Spare > 100) {
			n.Spare = nil
			invalid = true
		}
		if n.SpareThreshold != nil && (*n.SpareThreshold < 0 || *n.SpareThreshold > 100) {
			n.SpareThreshold = nil
			invalid = true
		}
	}
	if s.Temperature != nil && s.Temperature.Current != nil && (*s.Temperature.Current < -273.15 || *s.Temperature.Current > 1000) {
		s.Temperature = nil
		invalid = true
	}
	if s.Temperature != nil {
		for _, limit := range []**float64{&s.Temperature.OperatingMax, &s.Temperature.CriticalMax} {
			if *limit != nil && (**limit <= -273.15 || **limit > 1000) {
				*limit = nil
				invalid = true
			}
		}
	}
	if s.NVMe != nil {
		for i, temp := range s.NVMe.TemperatureSensors {
			if temp != nil && (*temp <= -273.15 || *temp > 1000) {
				s.NVMe.TemperatureSensors[i] = nil
				invalid = true
			}
		}
	}
	if s.NVMe != nil && s.NVMe.CriticalWarning != nil && *s.NVMe.CriticalWarning > 255 {
		s.NVMe.CriticalWarning = nil
		invalid = true
	}
	if invalid || !s.usable() {
		return s, fmt.Errorf("missing or invalid SMART fields")
	}
	return s, nil
}

func (c *Collector) evaluateSMART(id, name string, s SMART, code int) {
	invalidExit := code < 0 || code > 255
	if invalidExit {
		c.unknown(id+".exit", "Storage", "smartctl", "Command did not return a SMART bitmask")
		code = 0
	}
	sev := Unknown
	details := []string{name}
	why, next := "", ""
	history := []string{name}
	conditions := []string{}
	nvmeWarning := s.NVMe != nil && s.NVMe.CriticalWarning != nil && *s.NVMe.CriticalWarning != 0
	if s.Status != nil && s.Status.Passed != nil {
		sev = Pass
		details = append(details, fmt.Sprintf("overall SMART passed=%t", *s.Status.Passed))
		if !*s.Status.Passed && !nvmeWarning {
			sev = Critical
			conditions = append(conditions, "SMART overall failure")
		}
	}
	if code&16 != 0 || (code&8 != 0 && !nvmeWarning) {
		sev = Critical
		conditions = append(conditions, "failing/prefail SMART status")
		details = append(details, fmt.Sprintf("SMART failing/prefail status bits: %d", code))
	}
	warn := func(detail, condition string) {
		conditions = append(conditions, condition)
		details = append(details, detail)
		if sev != Critical {
			sev = Warning
		}
	}
	if s.NVMe != nil {
		n := s.NVMe
		if n.CriticalWarning != nil {
			if sev == Unknown && *n.CriticalWarning == 0 {
				sev = Pass
			}
			details = append(details, fmt.Sprintf("NVMe critical_warning=0x%x", *n.CriticalWarning))
			if *n.CriticalWarning != 0 {
				warn("controller warning bits: spare=0x01, temperature=0x02, reliability=0x04, read-only=0x08, volatile backup=0x10, persistent memory=0x20", "NVMe controller warning")
				if *n.CriticalWarning&0x3c != 0 {
					sev = Critical
				}
			}
		}
		if n.Used != nil {
			details = append(details, fmt.Sprintf("endurance used %.0f%%", *n.Used))
			if *n.Used >= 100 {
				warn("estimated endurance consumed; this alone does not mean failure", "estimated endurance consumed")
			}
		}
		if n.MediaErrors != nil {
			detail := fmt.Sprintf("media/data integrity errors=%d (lifetime)", *n.MediaErrors)
			if *n.MediaErrors > 0 {
				warn(detail, "lifetime media/data integrity errors")
			} else {
				details = append(details, detail)
			}
		}
		if n.Spare != nil && n.SpareThreshold != nil {
			details = append(details, fmt.Sprintf("spare %.0f%%; threshold %.0f%%", *n.Spare, *n.SpareThreshold))
		}
		if n.Spare != nil && n.SpareThreshold != nil && *n.Spare < *n.SpareThreshold {
			warn(fmt.Sprintf("available spare %.0f%% below device threshold %.0f%%", *n.Spare, *n.SpareThreshold), "spare below device threshold")
		}
		for _, item := range []struct {
			name  string
			value *uint64
		}{
			{"unsafe shutdowns", n.UnsafeShutdowns}, {"error log entries", n.ErrorEntries},
			{"power cycles", n.PowerCycles}, {"power-on hours", n.PowerHours}, {"controller busy minutes", n.BusyMinutes},
		} {
			if item.value != nil {
				history = append(history, fmt.Sprintf("%s=%d (lifetime)", item.name, *item.value))
			}
		}
	}
	if s.ATA != nil {
		for _, a := range s.ATA.Table {
			if a.Raw.Value == nil {
				continue
			}
			if a.ID == 199 && a.Name == "UDMA_CRC_Error_Count" && *a.Raw.Value > 0 {
				history = append(history, fmt.Sprintf("UDMA CRC errors=%d (lifetime transport/link counter, not media failure)", *a.Raw.Value))
			}
			// Restrict this vendor attribute to the validated family and database label.
			if s.InDatabase && strings.HasPrefix(s.Model, "WD Blue SA510 ") && a.ID == 174 && a.Name == "Unexpected_Power_Loss" {
				history = append(history, fmt.Sprintf("unexpected power losses=%d (lifetime)", *a.Raw.Value))
			}
			if a.ID == 5 && a.Name == "Reallocated_Sector_Ct" && *a.Raw.Value > 0 {
				history = append(history, fmt.Sprintf("reallocated sector raw count=%d; vendor semantics and trend require review", *a.Raw.Value))
			}
			if ((a.ID == 197 && a.Name == "Current_Pending_Sector") || (a.ID == 198 && a.Name == "Offline_Uncorrectable")) && *a.Raw.Value > 0 {
				warn(fmt.Sprintf("ATA pending/uncorrectable sector attribute %d=%d", a.ID, *a.Raw.Value), "pending/uncorrectable sector evidence")
			}
		}
	}
	for _, kind := range []string{"summary", "extended"} {
		if log, ok := s.ErrorLog[kind]; ok && log.Count != nil {
			history = append(history, fmt.Sprintf("ATA %s error log count=%d (lifetime)", kind, *log.Count))
		}
	}
	for _, kind := range []string{"standard", "extended"} {
		log, ok := s.SelfTestLog[kind]
		if !ok || log.Total == nil || log.Outdated == nil {
			continue
		}
		if *log.Total > 0 {
			history = append(history, fmt.Sprintf("ATA %s self-test failures=%d; superseded by successful extended test=%d", kind, *log.Total, *log.Outdated))
		}
		if *log.Total > *log.Outdated {
			warn("ATA self-test log contains failures not superseded by a successful extended test; age and current condition unknown", "unresolved ATA self-test failure")
		}
	}
	if code&224 != 0 {
		history = append(history, fmt.Sprintf("SMART historical attribute/error/self-test bits=%d; age and resolution unknown", code&224))
	}
	if s.Temperature != nil && s.Temperature.Current != nil {
		details = append(details, fmt.Sprintf("temperature %.0f°C (no universal drive limit applied)", *s.Temperature.Current))
	}
	if s.NVMe != nil {
		// These limits describe composite temperature, not each sensor's threshold.
		if temp := s.Temperature; temp != nil {
			for _, limit := range []struct {
				name  string
				value *float64
			}{{"warning", temp.OperatingMax}, {"critical", temp.CriticalMax}} {
				if limit.value == nil {
					continue
				}
				details = append(details, fmt.Sprintf("composite %s limit %.0f°C", limit.name, *limit.value))
				if temp.Current != nil && *temp.Current >= *limit.value {
					warn("composite temperature reached device "+limit.name+" limit", "NVMe temperature limit")
					if limit.name == "critical" {
						sev = Critical
					}
				}
			}
		}
		for i, temp := range s.NVMe.TemperatureSensors {
			if temp == nil {
				continue
			}
			details = append(details, fmt.Sprintf("sensor %d temperature %.0f°C", i+1, *temp))
			if s.Temperature != nil && s.Temperature.OperatingMax != nil && *temp >= *s.Temperature.OperatingMax {
				c.add(id+fmt.Sprintf(".sensor.%d", i+1), "Storage", Info, "NVMe sensor exceeds composite reference limit", fmt.Sprintf("%s: sensor %d=%.0f°C; composite warning limit=%.0f°C; sensor-specific limit unavailable", name, i+1, *temp, *s.Temperature.OperatingMax), "smartctl JSON", "A composite threshold is not a sensor-specific fault threshold; controller temperature warning bits are evaluated separately.", "Review controller temperature warnings and vendor sensor limits.")
			}
		}
	}
	if sev == Warning || sev == Critical {
		why = "The drive reports a health condition or historical errors that deserve investigation."
		next = "Verify backups first; review the full SMART report and error trends before deciding on replacement."
	}
	if sev == Pass && (code&7 != 0 || invalidExit) {
		sev = Unknown
	}
	if sev == Unknown {
		next = "Check device permissions, SMART support, and whether the device is asleep; no drive failure was established."
	}
	summary := "Drive health report"
	if len(conditions) > 0 {
		summary += ": " + strings.Join(conditions, ", ")
	}
	c.add(id, "Storage", sev, summary, strings.Join(details, "; "), "smartctl JSON", why, next)
	if len(history) > 1 {
		c.add(id+".history", "Storage", Info, "Drive lifetime/history counters", strings.Join(append(history, "no baseline stored; whether counters are increasing is unknown"), "; "), "smartctl JSON/status", "Cumulative counters alone do not establish a current failure.", "Compare trends and vendor documentation; no self-test is started by this tool.")
	}
	if code&7 != 0 {
		c.unknown(id+".coverage", "Storage", "smartctl", fmt.Sprintf("%s: incomplete query (status bits %d); device access, standby, or unsupported command", name, code&7))
	}
}
