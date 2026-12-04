//go:build !windows

package jobs

import (
	"os/exec"
	"syscall"
	"time"
)

// superviseProcess makes a cancel stop yt-dlp's whole process tree, politely first.
//
// The yt-dlp release binary is a small launcher that runs the real program as a child process. Killing only
// the launcher (exec.CommandContext's default) orphans that child, which then keeps running and, while
// shutting down, writes the user's session cookies back to disk. So yt-dlp runs in its own process group,
// a cancel sends SIGTERM to the group (yt-dlp exits cleanly on it), and anything still alive after a short
// grace period is killed.
func superviseProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		go func() {
			time.Sleep(processKillGrace)
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}()
		return nil
	}
	cmd.WaitDelay = processKillGrace + time.Second
}
