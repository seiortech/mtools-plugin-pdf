//go:build windows

package pdf

import (
	"context"
	"os/exec"
	"strconv"
	"time"
)

// prepareCommand configures process tree termination for Windows.
func prepareCommand(cmd *exec.Cmd) {
	cmd.WaitDelay = 5 * time.Second
	setCmdHideWindow(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// taskkill /F /T terminates the process and all child processes
		killCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		killCmd := exec.CommandContext(killCtx, "taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid))
		setCmdHideWindow(killCmd)
		if err := killCmd.Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
