package health

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

var storageDeviceName = regexp.MustCompile(`^(sd[a-z]+|hd[a-z]+|nvme[0-9]+n[0-9]+)$`)
var nvmeName = regexp.MustCompile(`^(nvme[0-9]+)n[0-9]+$`)

// ExecuteStorage is the entire privileged subprocess surface. It accepts only
// the two read-only queries used by driveHealth, not arbitrary caller arguments.
func ExecuteStorage(ctx context.Context, name string, args ...string) Result {
	path := ""
	switch {
	case name == "lsblk" && strings.Join(args, "\x00") == "--json\x00--nodeps\x00--output\x00NAME,TYPE":
		path = "/usr/bin/lsblk"
	case name == "smartctl" && len(args) > 0 && slices.Equal(args, smartArgs(filepath.Base(args[len(args)-1]))):
		path = "/usr/sbin/smartctl"
		if !validStorageDevice(args[len(args)-1]) {
			return Result{Failure: "unsafe or unavailable device path"}
		}
	default:
		return Result{Failure: "command not allowed in privileged storage mode"}
	}
	resolved, err := trustedExecutable(path)
	if os.IsNotExist(err) {
		return Result{Failure: "tool unavailable"}
	}
	if err != nil {
		return Result{Failure: "unsafe privileged executable path"}
	}
	return execute(ctx, true, resolved, args...)
}

// System directories and the resolved binary must be root-owned and not
// writable by other users. A trusted root administrator remains the boundary.
func trustedExecutable(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	for _, start := range []string{path, resolved} {
		for p := start; ; p = filepath.Dir(p) {
			st, err := os.Stat(p)
			if err != nil {
				return "", err
			}
			stat, ok := st.Sys().(*syscall.Stat_t)
			if !ok || stat.Uid != 0 || st.Mode().Perm()&0022 != 0 {
				return "", fmt.Errorf("untrusted owner or permissions")
			}
			if p == start && (!st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0) {
				return "", fmt.Errorf("not an executable file")
			}
			if p == "/" {
				break
			}
		}
	}
	return resolved, nil
}

func validStorageDevice(path string) bool {
	name := strings.TrimPrefix(path, "/dev/")
	if path != "/dev/"+name || !storageDeviceName.MatchString(name) {
		return false
	}
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&os.ModeDevice == 0 || st.Mode()&(os.ModeCharDevice|os.ModeSymlink) != 0 {
		return false
	}
	// The node must describe the whole block device discovered through sysfs.
	if _, err := os.Stat("/sys/class/block/" + name + "/partition"); !os.IsNotExist(err) {
		return false
	}
	raw, err := os.ReadFile("/sys/class/block/" + name + "/dev")
	if err != nil {
		return false
	}
	stat, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	major := (stat.Rdev>>8)&0xfff | (stat.Rdev>>32)&0xfffff000
	minor := stat.Rdev&0xff | (stat.Rdev>>12)&0xffffff00
	return strings.TrimSpace(string(raw)) == fmt.Sprintf("%d:%d", major, minor)
}

func smartArgs(name string) []string {
	args := []string{"-n", "standby,2", "-H", "-A", "-j", "-i", "-c"}
	// Force controller-wide data even when newer smartctl supports per-namespace logs.
	if nvmeName.MatchString(name) {
		args = append(args, "-d", "nvme,0xffffffff")
	} else {
		args = append(args, "-l", "error", "-l", "selftest")
	}
	return append(args, "--", "/dev/"+name)
}
