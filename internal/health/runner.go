package health

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Result struct {
	Stdout, Stderr []byte
	Code           int
	Failure        string
}
type Runner func(context.Context, string, ...string) Result

// Limit each stream without blocking a child that continues writing.
type cappedBuffer struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	overflow bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	remaining := 4*1024*1024 - b.buf.Len()
	if len(p) > remaining {
		p = p[:remaining]
		b.overflow = true
	}
	b.buf.Write(p)
	return n, nil
}
func Execute(ctx context.Context, name string, args ...string) Result {
	return execute(ctx, false, name, args...)
}

func execute(ctx context.Context, secure bool, name string, args ...string) Result {
	cmd := exec.CommandContext(ctx, name, args...)
	// Kill the process group on timeout, including helpers inheriting output pipes.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 250 * time.Millisecond
	if secure {
		cmd.Dir = "/"
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin", "HOME=/", "LC_ALL=C", "LANG=C"}
	} else {
		for _, v := range os.Environ() {
			if !strings.HasPrefix(v, "LC_") && !strings.HasPrefix(v, "LANG=") {
				cmd.Env = append(cmd.Env, v)
			}
		}
		cmd.Env = append(cmd.Env, "LC_ALL=C", "LANG=C", "SYSTEMD_PAGER=cat", "SYSTEMD_COLORS=0")
	}
	var out, errout cappedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &errout
	err := cmd.Run()
	r := Result{Stdout: out.buf.Bytes(), Stderr: errout.buf.Bytes()}
	switch {
	case ctx.Err() != nil:
		r.Failure = "timed out or canceled"
	case errors.Is(err, exec.ErrNotFound):
		r.Failure = "tool unavailable"
	case errors.Is(err, os.ErrPermission):
		r.Failure = "permission denied"
	case errors.Is(err, exec.ErrWaitDelay):
		// The leader may exit before a helper closes inherited output pipes.
		// WaitDelay bounds the pipes; also terminate that surviving process group.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		r.Failure = "command output pipes remained open"
	case out.overflow || errout.overflow:
		r.Failure = "output limit exceeded"
	case err != nil:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			r.Code = ee.ExitCode()
		} else {
			r.Failure = "could not start command"
		}
	}
	text := strings.ToLower(string(r.Stderr) + string(r.Stdout))
	if r.Code != 0 && (strings.Contains(text, "permission denied") || strings.Contains(text, "operation not permitted") || strings.Contains(text, "access denied")) {
		r.Failure = "permission denied"
	}
	return r
}
