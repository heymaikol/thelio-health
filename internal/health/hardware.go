package health

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

func (c *Collector) network() {
	links := []string{}
	up := 0
	for _, p := range c.glob("/sys/class/net/*") {
		if filepath.Base(p) == "lo" {
			continue
		}
		s, e := c.read(p + "/operstate")
		if e != nil {
			continue
		}
		links = append(links, filepath.Base(p)+"="+s)
		if s == "up" {
			up++
		}
	}
	if len(links) == 0 {
		c.unknown("network.links", "Network", "sysfs net", "No readable non-loopback interfaces")
		return
	}
	sev := Info
	if up > 0 {
		sev = Pass
	}
	c.add("network.links", "Network", sev, "Local network link state", strings.Join(links, "; "), "sysfs net", "Link state does not establish Internet reachability. Unused/down interfaces are normal.", "")
}
func (c *Collector) hardware() {
	vendor, _ := c.read("/sys/class/dmi/id/sys_vendor")
	product, _ := c.read("/sys/class/dmi/id/product_name")
	bios, _ := c.read("/sys/class/dmi/id/bios_version")
	if vendor == "" && product == "" {
		c.unknown("hardware.platform", "Hardware", "sysfs DMI", "Platform identity unavailable")
	} else {
		c.add("hardware.platform", "Hardware", Info, "Hardware platform", vendor+" "+product+"; BIOS "+bios, "sysfs DMI", "", "")
	}
	c.add("hardware.inventory", "Hardware", Info, "Visible hardware buses", fmt.Sprintf("%d PCI functions; %d USB device entries", len(c.glob("/sys/bus/pci/devices/*")), len(c.glob("/sys/bus/usb/devices/*"))), "sysfs PCI/USB", "Enumeration does not prove that every device is functioning.", "")
	alarms := c.glob("/sys/class/hwmon/hwmon*/in*_alarm")
	if len(alarms) == 0 {
		c.unknown("power.supply", "Power", "sysfs hwmon", "No PSU/voltage alarm channels exposed; desktop power supply health cannot be established")
	}
	for i, p := range alarms {
		v, e := c.number(p)
		id := fmt.Sprintf("power.alarm.%d", i)
		if e != nil || (v != 0 && v != 1) {
			c.unknown(id, "Power", "sysfs hwmon", "Voltage alarm unreadable")
			continue
		}
		sev := Info
		why, next := "", ""
		if v != 0 {
			sev = Warning
			why = "A sensor reports a voltage alarm; motherboard scaling and configured limits need verification."
			next = "Compare with firmware monitoring and board documentation before diagnosing a PSU fault."
		}
		c.add(id, "Power", sev, "Voltage alarm channel", fmt.Sprintf("%s=%.0f", p, v), "sysfs hwmon", why, next)
	}
	if !c.Options.Full {
		c.add("hardware.firmware.skipped", "Hardware", Info, "Firmware metadata check not selected", "Use --full to query fwupd's existing local metadata without refreshing it", "mode", "", "")
		return
	}
	r := c.command("fwupdmgr", "get-updates", "--json", "--no-authenticate", "--no-metadata-check", "--no-remote-check", "--no-unreported-check")
	// fwupdmgr uses exit 2 when no updates are available; still require structured data.
	if r.Failure != "" || (r.Code != 0 && r.Code != 2) {
		c.unknown("hardware.firmware", "Hardware", "fwupdmgr", failure(r))
		return
	}
	var v struct {
		Devices []struct {
			Releases []json.RawMessage `json:"Releases"`
		} `json:"Devices"`
	}
	if json.Unmarshal(r.Stdout, &v) != nil || v.Devices == nil {
		c.unknown("hardware.firmware", "Hardware", "fwupdmgr", "No structured firmware update data; coverage and metadata freshness unknown")
		return
	}
	count := 0
	for _, d := range v.Devices {
		if len(d.Releases) > 0 {
			count++
		}
	}
	c.add("hardware.firmware", "Hardware", Info, "Cached firmware update metadata", fmt.Sprintf("%d devices with releases in local metadata; freshness is not verified", count), "fwupdmgr JSON", "Available firmware is not necessarily a health fault; offline metadata may be stale.", "Review vendor release notes locally before choosing any update.")
}
