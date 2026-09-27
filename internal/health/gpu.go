package health

import (
	"encoding/csv"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type GPU struct {
	Name                                  string
	Temperature, Utilization, Used, Total float64
}

func ParseGPU(b []byte) ([]GPU, error) {
	rows, e := csv.NewReader(strings.NewReader(string(b))).ReadAll()
	if e != nil || len(rows) == 0 {
		return nil, fmt.Errorf("invalid GPU CSV")
	}
	var gpus []GPU
	for _, r := range rows {
		if len(r) != 5 {
			return nil, fmt.Errorf("invalid GPU field count")
		}
		g := GPU{Name: strings.TrimSpace(r[0])}
		if g.Name == "" {
			return nil, fmt.Errorf("missing GPU name")
		}
		for i, p := range []*float64{&g.Temperature, &g.Utilization, &g.Used, &g.Total} {
			field := strings.TrimSpace(r[i+1])
			if field == "N/A" || field == "[N/A]" || field == "[Not Supported]" {
				*p = math.NaN()
				continue
			}
			n, e := number(field)
			if e != nil || n < 0 {
				return nil, fmt.Errorf("GPU metric unavailable")
			}
			*p = n
		}
		if g.Utilization > 100 || g.Total <= 0 || g.Used > g.Total || g.Temperature > 200 {
			return nil, fmt.Errorf("invalid GPU metric")
		}
		gpus = append(gpus, g)
	}
	return gpus, nil
}
func (c *Collector) gpu() {
	pci := c.glob("/sys/bus/pci/devices/*")
	if len(pci) == 0 {
		c.unknown("gpu.presence", "GPU", "sysfs PCI", "PCI inventory inaccessible")
		return
	}
	nvidia := false
	displays := 0
	incomplete := false
	for _, p := range pci {
		class, e := c.read(p + "/class")
		if e != nil {
			incomplete = true
			continue
		}
		classNumber, parseErr := strconv.ParseUint(class, 0, 24)
		if parseErr != nil {
			incomplete = true
			continue
		}
		if classNumber>>16 == 3 {
			displays++
			vendor, err := c.read(p + "/vendor")
			vendorNumber, parseErr := strconv.ParseUint(vendor, 0, 16)
			if err != nil || parseErr != nil {
				incomplete = true
				continue
			}
			if vendorNumber == 0x10de {
				nvidia = true
			}
		}
	}
	if incomplete {
		c.unknown("gpu.inventory", "GPU", "sysfs PCI", "Some PCI class/vendor attributes are inaccessible")
	}
	if !nvidia && incomplete {
		return
	}
	if !nvidia {
		c.add("gpu.presence", "GPU", Info, "No NVIDIA display adapter detected", fmt.Sprintf("%d display adapters; NVIDIA checks not applicable", displays), "sysfs PCI", "Other GPU vendors have journal and hwmon coverage only.", "")
		return
	}
	r := c.command("nvidia-smi", "--query-gpu=name,temperature.gpu,utilization.gpu,memory.used,memory.total", "--format=csv,noheader,nounits")
	if r.Failure != "" || r.Code != 0 {
		c.unknown("gpu.driver", "GPU", "nvidia-smi", failure(r)+"; NVIDIA PCI device present, but driver health is unconfirmed")
		return
	}
	gs, e := ParseGPU(r.Stdout)
	if e != nil {
		c.unknown("gpu.metrics", "GPU", "nvidia-smi", "Malformed or unsupported GPU metrics; independent limit query still attempted")
	}
	for i, g := range gs {
		if math.IsNaN(g.Temperature) || math.IsNaN(g.Utilization) || math.IsNaN(g.Used) || math.IsNaN(g.Total) {
			c.unknown(fmt.Sprintf("gpu.metrics.%d.coverage", i), "GPU", "nvidia-smi", "Some GPU metrics are unsupported (N/A)")
		}
		c.add(fmt.Sprintf("gpu.metrics.%d", i), "GPU", Pass, "NVIDIA driver responded", fmt.Sprintf("%s: %s°C; utilization %s%%; VRAM %s / %s MiB", g.Name, gpuMetric(g.Temperature), gpuMetric(g.Utilization), gpuMetric(g.Used), gpuMetric(g.Total)), "nvidia-smi CSV", "High utilization and VRAM use are workload information, not hardware faults.", "")
	}
	r = c.command("nvidia-smi", "--query-gpu=clocks_event_reasons.sw_thermal_slowdown,clocks_event_reasons.hw_thermal_slowdown,clocks_event_reasons.hw_power_brake_slowdown", "--format=csv,noheader,nounits")
	if r.Code != 0 && r.Failure == "" {
		r = c.command("nvidia-smi", "--query-gpu=clocks_throttle_reasons.sw_thermal_slowdown,clocks_throttle_reasons.hw_thermal_slowdown,clocks_throttle_reasons.hw_power_brake_slowdown", "--format=csv,noheader,nounits")
	}
	if r.Failure != "" || r.Code != 0 {
		c.unknown("gpu.limits", "GPU", "nvidia-smi", failure(r))
		return
	}
	rows, e := csv.NewReader(strings.NewReader(string(r.Stdout))).ReadAll()
	if e != nil || len(rows) == 0 || (len(gs) > 0 && len(rows) != len(gs)) {
		c.unknown("gpu.limits", "GPU", "nvidia-smi", "Malformed performance-limit response")
		return
	}
	for i, row := range rows {
		if len(row) != 3 {
			c.unknown(fmt.Sprintf("gpu.limits.%d.coverage", i), "GPU", "nvidia-smi", "Invalid performance-limit field count")
			continue
		}
		sev := Pass
		valid := true
		for _, s := range row {
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "active":
				sev = Warning
			case "not active":
			default:
				valid = false
			}
		}
		id := fmt.Sprintf("gpu.limits.%d", i)
		if !valid {
			c.unknown(id+".coverage", "GPU", "nvidia-smi", "Some performance-limit reasons are unsupported")
			if sev != Warning {
				continue
			}
		}
		why, next := "", ""
		if sev == Warning {
			why = "The GPU reports thermal slowdown or a hardware power-brake signal."
			next = "Inspect airflow, temperature trends, and GPU power connections after safely powering down if physical inspection is needed."
		}
		c.add(id, "GPU", sev, "NVIDIA thermal and power limits", fmt.Sprintf("GPU %d: software thermal / hardware thermal / power brake: %s", i, strings.Join(row, ", ")), "nvidia-smi CSV", why, next)
	}
}

func gpuMetric(v float64) string {
	if math.IsNaN(v) {
		return "N/A"
	}
	return fmt.Sprintf("%.0f", v)
}
