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
	r = c.command("lsblk", "--json", "--nodeps", "--output", "NAME,TYPE")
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
	for _, d := range devices.Devices {
		if d.Type != "disk" || strings.HasPrefix(d.Name, "zram") || strings.HasPrefix(d.Name, "loop") || !regexp.MustCompile(`^[a-zA-Z0-9_-]+$`).MatchString(d.Name) {
			continue
		}
		id := fmt.Sprintf("storage.smart.%d", count)
		count++
		r = c.command("smartctl", "-n", "standby", "-H", "-A", "-j", "/dev/"+d.Name)
		smart, err := ParseSMART(r.Stdout)
		failingBits := r.Code >= 0 && r.Code <= 255 && r.Code&24 != 0
		if r.Failure != "" && !smart.usable() && !failingBits {
			c.unknown(id, "Storage", "smartctl", d.Name+": "+failure(r))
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
		c.evaluateSMART(id, d.Name, smart, r.Code)
	}
	if count == 0 {
		c.unknown("storage.devices", "Storage", "lsblk", "No physical disks visible")
	}
}

type SMART struct {
	Status *struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	NVMe *struct {
		CriticalWarning *uint64  `json:"critical_warning"`
		Used            *float64 `json:"percentage_used"`
		MediaErrors     *uint64  `json:"media_errors"`
		Spare           *float64 `json:"available_spare"`
		SpareThreshold  *float64 `json:"available_spare_threshold"`
	} `json:"nvme_smart_health_information_log"`
	ATA *struct {
		Table []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
			Raw  struct {
				Value uint64 `json:"value"`
			} `json:"raw"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	Temperature *struct {
		Current float64 `json:"current"`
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
	if invalid || !s.usable() {
		return s, fmt.Errorf("missing or invalid SMART fields")
	}
	return s, nil
}

func (c *Collector) evaluateSMART(id, name string, s SMART, code int) {
	if code < 0 || code > 255 {
		c.unknown(id+".exit", "Storage", "smartctl", "Command did not return a SMART bitmask")
		code = 0
	}
	sev := Unknown
	details := []string{name}
	why, next := "", ""
	if s.Status != nil && s.Status.Passed != nil {
		sev = Pass
		details = append(details, fmt.Sprintf("overall SMART passed=%t", *s.Status.Passed))
		if !*s.Status.Passed {
			sev = Critical
		}
	}
	if code&24 != 0 {
		sev = Critical
		details = append(details, fmt.Sprintf("SMART failing/prefail status bits: %d", code))
	}
	warn := func(detail string) {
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
				sev = Critical
			}
		}
		if n.Used != nil {
			details = append(details, fmt.Sprintf("endurance used %.0f%%", *n.Used))
			if *n.Used >= 100 {
				warn("estimated endurance consumed; this alone does not mean failure")
			}
		}
		if n.MediaErrors != nil && *n.MediaErrors > 0 {
			warn(fmt.Sprintf("media/data integrity errors=%d (lifetime)", *n.MediaErrors))
		}
		if n.Spare != nil && n.SpareThreshold != nil && *n.Spare < *n.SpareThreshold {
			warn("available spare below device threshold")
		}
	}
	if s.ATA != nil {
		for _, a := range s.ATA.Table {
			if ((a.ID == 197 && a.Name == "Current_Pending_Sector") || (a.ID == 198 && a.Name == "Offline_Uncorrectable")) && a.Raw.Value > 0 {
				warn(fmt.Sprintf("ATA pending/uncorrectable sector attribute %d=%d", a.ID, a.Raw.Value))
			}
		}
	}
	if code&224 != 0 {
		warn(fmt.Sprintf("SMART historical attribute/error/self-test bits=%d", code&224))
	}
	if s.Temperature != nil {
		details = append(details, fmt.Sprintf("temperature %.0f°C (no universal drive limit applied)", s.Temperature.Current))
	}
	if sev == Warning || sev == Critical {
		why = "The drive reports a health condition or historical errors that deserve investigation."
		next = "Verify backups first; review the full SMART report and error trends before deciding on replacement."
	}
	if sev == Unknown {
		next = "Check device permissions, SMART support, and whether the device is asleep; no drive failure was established."
	}
	c.add(id, "Storage", sev, "Drive health report", strings.Join(details, "; "), "smartctl JSON", why, next)
	if code&7 != 0 {
		c.unknown(id+".coverage", "Storage", "smartctl", fmt.Sprintf("%s: incomplete query (status bits %d); device access, standby, or unsupported command", name, code&7))
	}
}
