package health

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func ThermalSeverity(value, max, crit float64) Severity {
	if crit > 0 && crit <= 200 && value >= crit {
		return Critical
	}
	if max > 0 && max <= 200 && value >= max {
		return Warning
	}
	if max > 0 && max <= 200 || crit > 0 && crit <= 200 {
		return Pass
	}
	return Info
}

// Alarm attributes are optional. An exposed unreadable or non-boolean flag is
// unknown, rather than implicitly clear. Keep exact asserted flags as evidence.
func (c *Collector) sensorFlags(base string, suffixes []string) (Severity, []string, bool) {
	severity := Info
	var flags []string
	invalid := false
	for _, suffix := range suffixes {
		raw, err := c.read(base + "_" + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || (raw != "0" && raw != "1") {
			invalid = true
			continue
		}
		if raw == "1" {
			flags = append(flags, filepath.Base(base)+"_"+suffix+"=1")
			if strings.Contains(suffix, "crit") || suffix == "emergency_alarm" {
				severity = Critical
			} else if severity != Critical {
				severity = Warning
			}
		}
	}
	return severity, flags, invalid
}
func (c *Collector) thermals() {
	count := 0
	for _, d := range c.glob("/sys/class/hwmon/hwmon*") {
		name, _ := c.read(d + "/name")
		for _, p := range c.glob(d + "/temp*_input") {
			id := fmt.Sprintf("thermals.temperature.%d", count)
			count++
			base := strings.TrimSuffix(p, "_input")
			alarm, flags, incomplete := c.sensorFlags(base, []string{"alarm", "min_alarm", "max_alarm", "lcrit_alarm", "crit_alarm", "emergency_alarm"})
			if incomplete {
				c.unknown(id+".alarms", "Thermals", "sysfs hwmon", "An exposed temperature alarm is unreadable or invalid")
			}
			v, err := c.number(p)
			typ, _ := c.read(base + "_type")
			enabled, _ := c.read(base + "_enable")
			fault, _ := c.read(base + "_fault")
			label, _ := c.read(base + "_label")
			if label == "" {
				label = filepath.Base(base)
			}
			valid := err == nil && v >= -100000 && v <= 200000 && typ != "4" && enabled != "0" && (fault == "" || fault == "0") && (enabled == "" || enabled == "1")
			if !valid {
				c.unknown(id+".reading", "Thermals", "sysfs hwmon", name+" / "+label+": unreadable, disabled, faulty, or unconverted temperature sensor")
				if alarm == Info {
					continue
				}
			}
			max, _ := c.number(base + "_max")
			crit, _ := c.number(base + "_crit")
			max /= 1000
			crit /= 1000
			v /= 1000
			severity := Info
			evidence := name + " / " + label + ": temperature unavailable"
			if valid {
				severity = ThermalSeverity(v, max, crit)
				limits := []string{}
				if max > 0 && max <= 200 {
					limits = append(limits, fmt.Sprintf("max %.1f°C", max))
				}
				if crit > 0 && crit <= 200 {
					limits = append(limits, fmt.Sprintf("critical %.1f°C", crit))
				}
				if len(limits) == 0 {
					limits = append(limits, "no usable hardware limit")
				}
				evidence = fmt.Sprintf("%s / %s: %.1f°C; %s", name, label, v, strings.Join(limits, "; "))
			}
			if alarm == Critical || (alarm == Warning && severity != Critical) {
				severity = alarm
			}
			if len(flags) > 0 {
				evidence += "; " + strings.Join(flags, ", ")
			}
			why, next := "", ""
			if severity == Warning || severity == Critical {
				why = "A device-exposed temperature limit was reached or an alarm is asserted. Alarms may latch historical events; this does not by itself prove current overheating."
				next = "Compare current readings under load and inspect airflow and fans; check the sensor driver's alarm semantics."
			}
			c.add(id, "Thermals", severity, "Temperature sensor", evidence, "sysfs hwmon", why, next)
		}
		for _, p := range c.glob(d + "/fan*_input") {
			id := fmt.Sprintf("thermals.fan.%d", count)
			count++
			base := strings.TrimSuffix(p, "_input")
			severity, flags, incomplete := c.sensorFlags(base, []string{"fault", "alarm", "min_alarm", "max_alarm"})
			if incomplete {
				c.unknown(id+".alarms", "Thermals", "sysfs hwmon", "An exposed fan flag is unreadable or invalid")
			}
			v, err := c.number(p)
			evidence := fmt.Sprintf("%s / %s: %.0f RPM", name, filepath.Base(base), v)
			if err != nil || v < 0 {
				c.unknown(id+".reading", "Thermals", "sysfs hwmon", "Fan speed unreadable")
				if severity == Info {
					continue
				}
				evidence = name + " / " + filepath.Base(base) + ": RPM unavailable"
			}
			if len(flags) > 0 {
				evidence += "; " + strings.Join(flags, ", ")
			}
			why, next := "", ""
			if severity == Warning {
				why = "The controller reports a fan alarm or input fault; a faulty tachometer reading does not prove the fan has stopped."
				next = "Inspect the fan, tachometer connection and configured limits; zero RPM alone can be intentional."
			}
			c.add(id, "Thermals", severity, "Fan speed", evidence, "sysfs hwmon", why, next)
		}
	}
	if count == 0 {
		c.unknown("thermals.sensors", "Thermals", "sysfs hwmon", "No readable temperature or fan channels exposed")
	}
}
