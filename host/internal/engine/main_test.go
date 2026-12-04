package engine

import (
	"context"
	"errors"
	"os"
	"testing"
)

// No test in this package may reach the internet by accident. The one test that downloads on purpose
// (TestRealNetworkInstallFFmpeg, opt-in) calls installFFmpegFrom directly and is not affected.
func TestMain(m *testing.M) {
	ffmpegInstaller = func(context.Context, string, ProgressCallback) (string, error) {
		return "", errors.New("downloads are disabled in tests")
	}
	warmVersionCache = false
	os.Exit(m.Run())
}
