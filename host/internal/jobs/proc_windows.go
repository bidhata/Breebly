//go:build windows

package jobs

import (
	"os/exec"
	"time"
)

// superviseProcess on Windows only bounds how long ExecuteJob waits for yt-dlp's output after a cancel.
// exec.CommandContext terminates yt-dlp itself, but NOT a child process it started: the whole-tree stop used
// on Unix (see proc_unix.go) has no equivalent here yet, so after a cancel the real yt-dlp may still rewrite
// its cookie file. Not verified on Windows.
func superviseProcess(cmd *exec.Cmd) {
	cmd.WaitDelay = processKillGrace + time.Second
}
