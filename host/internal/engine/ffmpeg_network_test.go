package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"breebly/host/internal/protocol"
)

// Opt-in: downloads the real ffmpeg for this platform (60-115 MB), verifies its published checksum, installs it and runs it.
//
//	BREEBLY_NETWORK_TESTS=1 go test -count=1 -run TestRealNetwork ./host/internal/engine/
func TestRealNetworkInstallFFmpeg(t *testing.T) {
	if os.Getenv("BREEBLY_NETWORK_TESTS") != "1" {
		t.Skip("set BREEBLY_NETWORK_TESTS=1 to download the real ffmpeg")
	}
	src, err := GetFFmpegSource(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("no automatic download on this platform: %v", err)
	}
	bin := t.TempDir()
	var last protocol.BootstrapEvent
	got, err := installFFmpegFrom(context.Background(), bin, src, runtime.GOOS, func(e protocol.BootstrapEvent) { last = e })
	if err != nil {
		t.Fatalf("real install failed: %v", err)
	}
	out, err := exec.Command(got, "-version").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ffmpeg version") {
		t.Fatalf("installed ffmpeg does not run: %v %q", err, out)
	}
	probe := filepath.Join(bin, ffmpegBinaryNames(runtime.GOOS)[1])
	if out, err := exec.CommandContext(t.Context(), probe, "-version").CombinedOutput(); err != nil || !strings.Contains(string(out), "ffprobe version") {
		t.Fatalf("installed ffprobe does not run: %v %q", err, out)
	}
	if last.Status != "ready" {
		t.Errorf("last progress event = %+v", last)
	}
	t.Logf("installed %s: %s", got, strings.SplitN(string(out), "\n", 2)[0])
}
