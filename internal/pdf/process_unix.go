//go:build !windows

package pdf

import (
	"os/exec"
	"syscall"
	"time"
)

// prepareCommand sets up a new process group for the subprocess so all child
// processes (e.g. soffice) can be terminated together on cancellation.
func prepareCommand(cmd *exec.Cmd) {
	cmd.WaitDelay = 5 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// Send SIGKILL to negative PID (the process group)
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
