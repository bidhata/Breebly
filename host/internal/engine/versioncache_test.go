package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeEngines puts a counting fake yt-dlp and ffmpeg on PATH and isolates the config dir.
// Each launch appends one line to the returned counter file.
func fakeEngines(t *testing.T, ytdlpVersion string) (binDir, counter string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses shell-script fakes")
	}
	binDir, counter = t.TempDir(), filepath.Join(t.TempDir(), "launches")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", binDir)
	writeFake(t, binDir, counter, "yt-dlp", ytdlpVersion)
	writeFake(t, binDir, counter, "ffmpeg", "ffmpeg version 9.9.9 Copyright (c) test")
	return binDir, counter
}

func writeFake(t *testing.T, dir, counter, name, output string) {
	t.Helper()
	script := fmt.Sprintf("#!/bin/sh\necho %s >> %q\necho %q\n", name, counter, output)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func launches(t *testing.T, counter string) int {
	t.Helper()
	data, err := os.ReadFile(counter)
	if err != nil {
		return 0
	}
	return len(strings.Fields(string(data)))
}

func TestDetectEngineStatusDoesNotRelaunchUnchangedBinaries(t *testing.T) {
	_, counter := fakeEngines(t, "2026.11.23")

	first := DetectEngineStatus(context.Background())
	if first.Ytdlp.Version != "2026.11.23" || first.FFmpeg.Version != "9.9.9" {
		t.Fatalf("unexpected versions on a cold start: %+v", first)
	}
	if n := launches(t, counter); n != 2 {
		t.Fatalf("cold start should launch each engine once, launched %d", n)
	}

	// A second host process (a fresh DetectEngineStatus call) must be served from the cache.
	start := time.Now()
	for i := 0; i < 50; i++ {
		again := DetectEngineStatus(context.Background())
		if again != first {
			t.Fatalf("cached status differs from the probed one:\n got %+v\nwant %+v", again, first)
		}
	}
	if n := launches(t, counter); n != 2 {
		t.Errorf("warm calls launched the engines again: %d launches in total, want 2", n)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("50 cached detections took %v; the cache is not doing its job", d)
	}
}

// The invariant that makes the cache safe: a replaced binary is never reported with the old version.
func TestVersionCacheInvalidatesWhenBinaryChanges(t *testing.T) {
	binDir, counter := fakeEngines(t, "1.0.0")
	if v := DetectEngineStatus(context.Background()).Ytdlp.Version; v != "1.0.0" {
		t.Fatalf("version = %q", v)
	}

	// An update replaces the file (different size and time).
	writeFake(t, binDir, counter, "yt-dlp", "2.0.0-with-a-longer-version-string")
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filepath.Join(binDir, "yt-dlp"), future, future)

	if v := DetectEngineStatus(context.Background()).Ytdlp.Version; v != "2.0.0-with-a-longer-version-string" {
		t.Errorf("stale version reported after the binary changed: %q", v)
	}

	// Same size but newer mtime must also invalidate.
	writeFake(t, binDir, counter, "yt-dlp", "2.0.0-with-a-longer-version-strinX")
	later := future.Add(5 * time.Second)
	_ = os.Chtimes(filepath.Join(binDir, "yt-dlp"), later, later)
	if v := DetectEngineStatus(context.Background()).Ytdlp.Version; v != "2.0.0-with-a-longer-version-strinX" {
		t.Errorf("same-size replacement served a stale version: %q", v)
	}
}

func TestVersionCacheSurvivesCorruptionAndNeverCachesFailures(t *testing.T) {
	_, counter := fakeEngines(t, "3.1.4")
	DetectEngineStatus(context.Background())

	if err := os.WriteFile(versionCachePath(), []byte("{ this is not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if v := DetectEngineStatus(context.Background()).Ytdlp.Version; v != "3.1.4" {
		t.Errorf("a corrupt cache must be rebuilt, got version %q", v)
	}

	// A probe that yields nothing must not be remembered as a version.
	called := 0
	bin := filepath.Join(t.TempDir(), "x")
	_ = os.WriteFile(bin, []byte("x"), 0o755)
	for i := 0; i < 2; i++ {
		if v := cachedVersion(bin, func() string { called++; return "" }); v != "" {
			t.Errorf("empty probe returned %q", v)
		}
	}
	if called != 2 {
		t.Errorf("failed probes were cached: probe ran %d times, want 2", called)
	}
	_ = counter
}
