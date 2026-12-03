//go:build unix

package cmd

import (
	"os/exec"
	"sync/atomic"
	"syscall"
)

// ownGroup starts c in a process group of its own, cancels it by killing the
// whole group, and returns a cleanup function that kills any remaining
// members once c has been waited for when Cancel did not already run.
func ownGroup(c *exec.Cmd) func() {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var killed atomic.Bool
	c.Cancel = func() error {
		killed.Store(true)
		return syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
	return func() {
		if !killed.Load() && c.Process != nil {
			_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		}
	}
}
