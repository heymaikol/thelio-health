package health

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

func ParseMeminfo(s string) (map[string]float64, error) {
	m := map[string]float64{}
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		key := strings.TrimSuffix(f[0], ":")
		if key != "MemTotal" && key != "MemAvailable" && key != "SwapTotal" && key != "SwapFree" {
			continue
		}
		if len(f) != 3 || f[2] != "kB" {
			return nil, fmt.Errorf("invalid memory units or value")
		}
		if _, ok := m[key]; ok {
			return nil, fmt.Errorf("duplicate memory field")
		}
		v, err := number(f[1])
		if err != nil || v < 0 {
			return nil, fmt.Errorf("invalid memory value")
		}
		m[key] = v
	}
	total, t := m["MemTotal"]
	available, a := m["MemAvailable"]
	if !t || !a || total <= 0 || available > total {
		return nil, fmt.Errorf("missing or invalid RAM capacity")
	}
	swap, st := m["SwapTotal"]
	free, sf := m["SwapFree"]
	if st != sf || (st && free > swap) {
		return nil, fmt.Errorf("invalid swap capacity")
	}
	return m, nil
}

func ParsePSI(s, kind string) (float64, error) {
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) > 1 && f[0] == kind {
			for _, v := range f[1:] {
				if strings.HasPrefix(v, "avg60=") {
					n, e := number(strings.TrimPrefix(v, "avg60="))
					if e != nil || n < 0 || n > 100 {
						return 0, fmt.Errorf("invalid PSI")
					}
					return n, nil
				}
			}
		}
	}
	return 0, fmt.Errorf("missing PSI avg60")
}
func MemorySeverity(available, fullPSI float64) Severity {
	if available < 2 && fullPSI >= 10 {
		return Critical
	}
	if (available < 10 && fullPSI >= 1) || fullPSI >= 10 {
		return Warning
	}
	return Pass
}
func (c *Collector) cpu() {
	s, e := c.read("/proc/cpuinfo")
	if e != nil {
		c.unknown("cpu.topology", "CPU", "/proc/cpuinfo", "CPU information inaccessible")
	} else {
		model := "unknown"
		threads := 0
		cores := map[string]bool{}
		socket := ""
		core := ""
		for _, line := range strings.Split(s+"\n\n", "\n") {
			p := strings.SplitN(line, ":", 2)
			if len(p) == 2 {
				v := strings.TrimSpace(p[1])
				switch strings.TrimSpace(p[0]) {
				case "model name":
					model = v
				case "processor":
					threads++
				case "physical id":
					socket = v
				case "core id":
					core = v
				}
			} else if line == "" && core != "" {
				cores[socket+":"+core] = true
				core = ""
				socket = ""
			}
		}
		coreText := "physical core count unavailable"
		if len(cores) > 0 {
			coreText = fmt.Sprintf("%d reported cores", len(cores))
		}
		c.add("cpu.topology", "CPU", Info, "CPU topology", fmt.Sprintf("%s; %d logical CPUs; %s", model, threads, coreText), "/proc/cpuinfo", "", "")
		load, err := c.read("/proc/loadavg")
		v := strings.Fields(load)
		if err != nil || len(v) < 3 || threads == 0 {
			c.unknown("cpu.load", "CPU", "/proc/loadavg", "Load data unavailable")
		} else {
			a, e1 := number(v[0])
			b, e2 := number(v[1])
			d, e3 := number(v[2])
			if e1 != nil || e2 != nil || e3 != nil || a < 0 || b < 0 || d < 0 {
				c.unknown("cpu.load", "CPU", "/proc/loadavg", "Malformed load data")
			} else {
				sev := Pass
				why, next := "", ""
				if b > float64(threads)*1.5 && d > float64(threads)*1.5 {
					sev = Warning
					why = "Runnable or uninterruptible tasks have substantially exceeded CPU capacity over 5 and 15 minutes; I/O can also cause load."
					next = "Inspect CPU and I/O consumers with top; compare storage and pressure findings."
				}
				c.add("cpu.load", "CPU", sev, "CPU load averages", fmt.Sprintf("1m %.2f; 5m %.2f; 15m %.2f; %d logical CPUs", a, b, d, threads), "/proc/loadavg", why, next)
			}
		}
	}
	policies := c.glob("/sys/devices/system/cpu/cpufreq/policy*")
	for i, p := range policies {
		gov, eg := c.read(p + "/scaling_governor")
		min, e1 := c.number(p + "/scaling_min_freq")
		max, e2 := c.number(p + "/scaling_max_freq")
		if eg != nil || e1 != nil || e2 != nil || min <= 0 || max <= 0 {
			c.unknown(fmt.Sprintf("cpu.frequency.%d", i), "CPU", "sysfs cpufreq", "Frequency policy unreadable or invalid")
			continue
		}
		sev := Info
		why, next := "", ""
		if e1 == nil && e2 == nil && min > max {
			sev = Warning
			why = "The exposed frequency policy has inconsistent limits."
			next = "Inspect the CPU frequency driver and power profile."
		}
		if i == 0 || sev == Warning {
			c.add(fmt.Sprintf("cpu.frequency.%d", i), "CPU", sev, "CPU frequency policy", fmt.Sprintf("governor %s; limits %.0f–%.0f kHz; %d policies", gov, min, max, len(policies)), "sysfs cpufreq", why, next)
		}
	}
	if len(policies) == 0 {
		c.unknown("cpu.frequency", "CPU", "sysfs cpufreq", "No CPU frequency policy exposed")
	}
	count := 0
	maxCount := 0.0
	for _, p := range c.glob("/sys/devices/system/cpu/cpu*/thermal_throttle/*throttle_count") {
		v, e := c.number(p)
		if e == nil && v >= 0 && v == float64(uint64(v)) {
			count++
			if v > maxCount {
				maxCount = v
			}
		}
	}
	if count == 0 {
		c.unknown("cpu.throttle", "CPU", "sysfs thermal_throttle", "No readable thermal throttling counters")
	} else {
		c.add("cpu.throttle", "CPU", Info, "Thermal throttling history", fmt.Sprintf("Largest exposed counter %.0f since boot; shared counters are not summed", maxCount), "sysfs thermal_throttle", "A cumulative counter alone does not establish current throttling.", "")
	}
}
func (c *Collector) memory() {
	defer c.memoryECC()
	s, e := c.read("/proc/meminfo")
	m, err := ParseMeminfo(s)
	if e != nil || err != nil {
		c.unknown("memory.capacity", "Memory", "/proc/meminfo", "Missing or malformed memory data")
		return
	}
	a := m["MemAvailable"] / m["MemTotal"] * 100
	if _, ok := m["SwapTotal"]; !ok {
		c.unknown("memory.swap", "Memory", "/proc/meminfo", "Swap counters unavailable")
	}
	swapText := "swap unavailable"
	if _, ok := m["SwapTotal"]; ok {
		swapText = fmt.Sprintf("%.1f GiB swap used", (m["SwapTotal"]-m["SwapFree"])/1048576)
	}
	c.add("memory.capacity", "Memory", Info, "Available memory and swap", fmt.Sprintf("%.1f GiB total; %.1f GiB available (%.1f%%); %s", m["MemTotal"]/1048576, m["MemAvailable"]/1048576, a, swapText), "/proc/meminfo", "MemAvailable accounts for reclaimable cache; swap use alone is not a fault.", "")
	s, e = c.read("/proc/pressure/memory")
	psi, err := ParsePSI(s, "full")
	if e != nil || err != nil {
		c.unknown("memory.pressure", "Memory", "/proc/pressure/memory", "Memory pressure data unavailable")
	} else {
		sev := MemorySeverity(a, psi)
		why, next := "", ""
		if sev != Pass {
			why = "Memory pressure is causing sustained stalls affecting all non-idle tasks."
			next = "Inspect memory consumers; reduce workload or add memory if pressure persists."
		}
		c.add("memory.pressure", "Memory", sev, "Memory pressure", fmt.Sprintf("full avg60 %.2f%%; available %.1f%%", psi, a), "/proc/pressure/memory", why, next)
	}
}
func (c *Collector) memoryECC() {
	edac := c.glob("/sys/devices/system/edac/mc/mc*/[cu]e_count")
	if len(edac) == 0 {
		c.unknown("memory.ecc", "Memory", "sysfs EDAC", "No ECC error counters exposed; ECC capability cannot be inferred")
	}
	for i, p := range edac {
		v, e := c.number(p)
		if e != nil || v < 0 || v != float64(uint64(v)) {
			c.unknown(fmt.Sprintf("memory.ecc.%d", i), "Memory", "sysfs EDAC", "Unreadable ECC counter")
			continue
		}
		sev := Pass
		why, next := "", ""
		if v > 0 {
			sev = Warning
			if filepath.Base(p) == "ue_count" {
				sev = Critical
			}
			why = "The memory controller recorded hardware errors; counters are historical."
			next = "Save work, review EDAC/kernel logs and hardware diagnostics; verify whether errors recur."
		}
		c.add("memory.ecc."+strconv.Itoa(i), "Memory", sev, "Memory controller error counter", fmt.Sprintf("%s: %.0f", p, v), "sysfs EDAC", why, next)
	}
}
