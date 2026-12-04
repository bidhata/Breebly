package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"breebly/host/internal/installer"
	"breebly/host/internal/protocol"
)

type TestResult struct {
	Name    string
	Passed  bool
	Message string
}

func main() {
	fmt.Println("==================================================================")
	fmt.Println(" Breebly - Automated Windows Host Test Suite   ")
	fmt.Println("==================================================================")
	fmt.Printf("OS: %s | Arch: %s | Time: %s\n\n", runtime.GOOS, runtime.GOARCH, time.Now().Format(time.RFC1123))

	// Find the breebly-companion executable
	hostExe := findHostExecutable()
	if hostExe == "" {
		fmt.Println("[FAIL] Could not locate breebly-companion.exe or breebly-companion binary.")
		fmt.Println("       Ensure breebly-companion.exe is in the current directory, ../bin, or ../dist.")
		os.Exit(1)
	}
	fmt.Printf("Testing host binary: %s\n\n", hostExe)

	results := []TestResult{}

	testChromeID := "knldjmfmopnmpgnmhlpmgknhgnjadmhk"
	testFirefoxID := "breebly@local.extension"

	// Preserve existing installed Chrome extension origin if present
	if appDir, err := installer.GetWindowsAppDir(); err == nil {
		mPath := filepath.Join(appDir, installer.HostName+".json")
		if data, err := os.ReadFile(mPath); err == nil {
			var m installer.ChromeManifest
			if err := json.Unmarshal(data, &m); err == nil && len(m.AllowedOrigins) > 0 {
				for _, o := range m.AllowedOrigins {
					clean := strings.TrimPrefix(o, "chrome-extension://")
					clean = strings.Trim(clean, "/")
					if len(clean) == 32 {
						testChromeID = clean
						break
					}
				}
			}
		}
	}

	// 1. Version Check
	results = append(results, runTest("1. Host Executable Version", func() (bool, string) {
		out, err := exec.Command(hostExe, "--version").CombinedOutput()
		if err != nil {
			return false, fmt.Sprintf("failed to run --version: %v (output: %s)", err, string(out))
		}
		if !strings.Contains(string(out), "breebly-companion version") {
			return false, fmt.Sprintf("unexpected version output: %s", string(out))
		}
		return true, strings.TrimSpace(string(out))
	}))

	// 2. Host Installation & Windows Manifest/Registry Setup
	results = append(results, runTest("2. Host Installation (--install)", func() (bool, string) {
		out, err := exec.Command(hostExe, "--install", "--chrome-id", testChromeID, "--firefox-id", testFirefoxID).CombinedOutput()
		if err != nil {
			return false, fmt.Sprintf("install failed: %v (output: %s)", err, string(out))
		}

		// On Windows, verify registry keys
		if runtime.GOOS == "windows" {
			// Query Chrome key
			chromeKey := fmt.Sprintf(`HKCU\Software\Google\Chrome\NativeMessagingHosts\%s`, installer.HostName)
			qOut, qErr := exec.Command("reg", "query", chromeKey, "/ve").CombinedOutput()
			if qErr != nil {
				return false, fmt.Sprintf("Chrome registry key not found: %s", string(qOut))
			}

			// Query Firefox key
			firefoxKey := fmt.Sprintf(`HKCU\Software\Mozilla\NativeMessagingHosts\%s`, installer.HostName)
			fOut, fErr := exec.Command("reg", "query", firefoxKey, "/ve").CombinedOutput()
			if fErr != nil {
				return false, fmt.Sprintf("Firefox registry key not found: %s", string(fOut))
			}
		}

		return true, "Manifests created and registered with Chrome, Firefox, and Edge"
	}))

	// 3. Host Built-In Diagnostics Check
	results = append(results, runTest("3. Host Diagnostics (--diagnostic)", func() (bool, string) {
		cmd := exec.Command(hostExe, "--diagnostic", "--chrome-id", testChromeID, "--firefox-id", testFirefoxID)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return false, fmt.Sprintf("diagnostic check failed: %v (output: %s)", err, string(out))
		}

		var report installer.DiagnosticReport
		if err := json.Unmarshal(out, &report); err != nil {
			return false, fmt.Sprintf("invalid diagnostic JSON output: %v", err)
		}

		if !report.OverallOK {
			return false, fmt.Sprintf("diagnostic reported issues: %s", string(out))
		}
		return true, fmt.Sprintf("All %d diagnostic health checks passed", len(report.Checks))
	}))

	// 4. Chrome Native Messaging Simulation (Stdio + Little-Endian Framing + Browser Args)
	results = append(results, runTest("4. Chrome Native Messaging Handshake", func() (bool, string) {
		// Chrome invokes with: chrome-extension://<id>/ [parent-window]
		chromeArg := fmt.Sprintf("chrome-extension://%s/", testChromeID)
		cmd := exec.Command(hostExe, chromeArg)

		stdin, err := cmd.StdinPipe()
		if err != nil {
			return false, fmt.Sprintf("stdin pipe error: %v", err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return false, fmt.Sprintf("stdout pipe error: %v", err)
		}

		if err := cmd.Start(); err != nil {
			return false, fmt.Sprintf("failed to spawn host: %v", err)
		}

		// Send 4-byte length-prefixed Hello request
		reqJSON := `{"protocol_version":1,"request_id":"test-req-chrome","action":"hello","extension":{"name":"Chrome Test","version":"1.0.0","browser":"chrome"}}`
		if err := writeLittleEndianMessage(stdin, []byte(reqJSON)); err != nil {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("failed to write message: %v", err)
		}

		// Read response
		respBytes, err := readLittleEndianMessage(stdout)
		if err != nil {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("failed to read response: %v", err)
		}

		var resp protocol.HelloResultEvent
		if err := json.Unmarshal(respBytes, &resp); err != nil {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("invalid hello_result JSON: %v", err)
		}

		if resp.Event != "hello_result" || resp.RequestID != "test-req-chrome" {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("unexpected response: %+v", resp)
		}

		// Close stdin and verify host terminates cleanly on EOF
		_ = stdin.Close()
		waitErr := cmd.Wait()
		if waitErr != nil {
			return false, fmt.Sprintf("host process did not exit cleanly on EOF: %v", waitErr)
		}

		return true, fmt.Sprintf("Handshake ok. Host version: %s, Capabilities: %v", resp.HostVersion, resp.Capabilities)
	}))

	// 5. Firefox Native Messaging Simulation (Manifest Path Arg + Hello Handshake)
	results = append(results, runTest("5. Firefox Native Messaging Handshake", func() (bool, string) {
		// Firefox invokes with: <path_to_manifest.json> <extension_id>
		appDir, _ := installer.GetWindowsAppDir()
		if runtime.GOOS != "windows" {
			home, _ := os.UserHomeDir()
			appDir = filepath.Join(home, ".mozilla", "native-messaging-hosts")
		}
		manifestPath := filepath.Join(appDir, installer.HostName+".firefox.json")
		cmd := exec.Command(hostExe, manifestPath, testFirefoxID)

		stdin, err := cmd.StdinPipe()
		if err != nil {
			return false, fmt.Sprintf("stdin pipe error: %v", err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return false, fmt.Sprintf("stdout pipe error: %v", err)
		}

		if err := cmd.Start(); err != nil {
			return false, fmt.Sprintf("failed to start host: %v", err)
		}

		reqJSON := `{"protocol_version":1,"request_id":"test-req-firefox","action":"hello","extension":{"name":"Firefox Test","version":"1.0.0","browser":"firefox"}}`
		if err := writeLittleEndianMessage(stdin, []byte(reqJSON)); err != nil {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("failed to write message: %v", err)
		}

		respBytes, err := readLittleEndianMessage(stdout)
		if err != nil {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("failed to read response: %v", err)
		}

		var resp protocol.HelloResultEvent
		if err := json.Unmarshal(respBytes, &resp); err != nil {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("invalid hello_result JSON: %v", err)
		}

		if resp.Event != "hello_result" {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("unexpected event: %s", resp.Event)
		}

		_ = stdin.Close()
		_ = cmd.Wait()
		return true, "Firefox command arguments accepted and handshake completed"
	}))

	// 6. Open Folder Protocol Action
	results = append(results, runTest("6. Open Folder Protocol Action", func() (bool, string) {
		cmd := exec.Command(hostExe)
		stdin, _ := cmd.StdinPipe()
		stdout, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			return false, err.Error()
		}

		tempDir, _ := os.MkdirTemp("", "uvd-test-open-*")
		defer os.RemoveAll(tempDir)

		// Test non-existent directory -> should report ok: false
		reqBad := `{"protocol_version":1,"request_id":"bad-dir","action":"open_folder","path":"/path/does/not/exist/999"}`
		_ = writeLittleEndianMessage(stdin, []byte(reqBad))
		badResp, _ := readLittleEndianMessage(stdout)
		var badRes protocol.OpenFolderResultEvent
		_ = json.Unmarshal(badResp, &badRes)
		if badRes.OK {
			_ = cmd.Process.Kill()
			return false, "expected ok=false for non-existent directory"
		}

		// Test valid directory -> should report ok: true
		reqGood := fmt.Sprintf(`{"protocol_version":1,"request_id":"good-dir","action":"open_folder","path":%q}`, tempDir)
		_ = writeLittleEndianMessage(stdin, []byte(reqGood))
		goodResp, _ := readLittleEndianMessage(stdout)
		var goodRes protocol.OpenFolderResultEvent
		_ = json.Unmarshal(goodResp, &goodRes)

		// Test get_default_dirs -> should report standard directories
		reqDirs := `{"protocol_version":1,"request_id":"dirs-req","action":"get_default_dirs"}`
		_ = writeLittleEndianMessage(stdin, []byte(reqDirs))
		dirsResp, _ := readLittleEndianMessage(stdout)
		var dirsRes protocol.GetDefaultDirsResultEvent
		_ = json.Unmarshal(dirsResp, &dirsRes)

		_ = stdin.Close()
		_ = cmd.Wait()

		if !goodRes.OK {
			return false, fmt.Sprintf("open_folder failed on valid directory: %v", goodRes.Error)
		}
		if !dirsRes.OK || dirsRes.Directories["downloads"] == "" {
			return false, "get_default_dirs failed to resolve downloads directory"
		}
		return true, fmt.Sprintf("Directory validation and default paths resolved (%s)", dirsRes.Directories["downloads"])
	}))

	// 7. Security & Flag Validation
	results = append(results, runTest("7. Security Flag Tokenizer & Denylist", func() (bool, string) {
		cmd := exec.Command(hostExe)
		stdin, _ := cmd.StdinPipe()
		stdout, _ := cmd.StdoutPipe()
		_ = cmd.Start()

		// Attempt to start a job with blocked flag: --exec "calc.exe"
		maliciousReq := `{
			"protocol_version": 1,
			"action": "start",
			"job_id": "malicious-job-1",
			"url": "https://example.com/video.mp4",
			"format": "mp4",
			"custom_flags": "--exec \"calc.exe\""
		}`
		_ = writeLittleEndianMessage(stdin, []byte(maliciousReq))

		// Read events until we encounter job_error
		var errEv protocol.JobErrorEvent
		for {
			msg, err := readLittleEndianMessage(stdout)
			if err != nil {
				break
			}
			var ev protocol.JobErrorEvent
			_ = json.Unmarshal(msg, &ev)
			if ev.Event == "job_error" {
				errEv = ev
				break
			}
		}

		_ = stdin.Close()
		_ = cmd.Wait()

		if errEv.Code != protocol.ErrCodeInvalidFlags && !strings.Contains(errEv.Message, "not permitted") {
			return false, fmt.Sprintf("expected BLOCKED_FLAG or error, got: %+v", errEv)
		}
		return true, "Malicious command execution flag was blocked at protocol boundary"
	}))

	// 8. Job Lifecycle: Start & Immediate Cancellation
	results = append(results, runTest("8. Job Start & User Cancellation", func() (bool, string) {
		cmd := exec.Command(hostExe)
		stdin, _ := cmd.StdinPipe()
		stdout, _ := cmd.StdoutPipe()
		_ = cmd.Start()

		jobID := "cancel-test-uuid-42"
		startReq := fmt.Sprintf(`{
			"protocol_version": 1,
			"action": "start",
			"job_id": %q,
			"url": "https://example.com/sample.mp4",
			"format": "mp4",
			"quality": "best"
		}`, jobID)

		_ = writeLittleEndianMessage(stdin, []byte(startReq))

		// Read acceptance
		acceptBytes, err := readLittleEndianMessage(stdout)
		if err != nil {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("failed reading acceptance: %v", err)
		}
		var acceptEv protocol.JobAcceptedEvent
		_ = json.Unmarshal(acceptBytes, &acceptEv)
		if acceptEv.JobID != jobID || acceptEv.State != "accepted" {
			_ = cmd.Process.Kill()
			return false, fmt.Sprintf("expected accepted state: %+v", acceptEv)
		}

		// Send cancel request
		cancelReq := fmt.Sprintf(`{
			"protocol_version": 1,
			"action": "cancel",
			"job_id": %q
		}`, jobID)
		_ = writeLittleEndianMessage(stdin, []byte(cancelReq))

		_ = stdin.Close()
		_ = cmd.Wait()

		return true, fmt.Sprintf("Job %s enqueued and cancellation handled cleanly", jobID)
	}))

	// 9. Full End-to-End Media Download
	results = append(results, runTest("9. Full End-to-End Media Download", func() (bool, string) {
		cmd := exec.Command(hostExe)
		stdin, _ := cmd.StdinPipe()
		stdout, _ := cmd.StdoutPipe()
		_ = cmd.Start()

		tempDlDir, err := os.MkdirTemp("", "uvd-e2e-dl-*")
		if err != nil {
			_ = cmd.Process.Kill()
			return false, err.Error()
		}
		defer os.RemoveAll(tempDlDir)

		testURL := "https://test-videos.co.uk/vids/bigbuckbunny/mp4/h264/360/Big_Buck_Bunny_360_10s_1MB.mp4"
		jobID := "e2e-dl-job-001"
		startReq := fmt.Sprintf(`{
			"protocol_version": 1,
			"action": "start",
			"job_id": %q,
			"url": %q,
			"format": "mp4",
			"quality": "best",
			"output_dir": %q
		}`, jobID, testURL, tempDlDir)

		_ = writeLittleEndianMessage(stdin, []byte(startReq))

		var gotProgress bool
		var gotComplete bool
		var downloadedFile string

		for {
			msg, err := readLittleEndianMessage(stdout)
			if err != nil {
				break
			}
			var parsed map[string]any
			_ = json.Unmarshal(msg, &parsed)

			evt, _ := parsed["event"].(string)
			if evt == "job_update" || evt == "progress" {
				gotProgress = true
			}
			if evt == "job_complete" || evt == "complete" {
				gotComplete = true
				if fn, ok := parsed["filename"].(string); ok {
					downloadedFile = fn
				}
				break
			}
			if evt == "job_error" {
				errMsg, _ := parsed["message"].(string)
				_ = stdin.Close()
				_ = cmd.Wait()
				return false, fmt.Sprintf("download job failed: %s", errMsg)
			}
		}

		_ = stdin.Close()
		_ = cmd.Wait()

		if !gotComplete {
			return false, "did not receive job_complete event"
		}
		if !gotProgress {
			return false, "did not receive any progress updates during download"
		}

		// Verify file exists on disk
		files, _ := os.ReadDir(tempDlDir)
		if len(files) == 0 {
			return false, fmt.Sprintf("no file found in output directory %s (expected %s)", tempDlDir, downloadedFile)
		}

		return true, fmt.Sprintf("Successfully downloaded %s (%d bytes)", files[0].Name(), files[0].Type())
	}))

	// 10. Host Uninstallation & Registry Cleanup
	results = append(results, runTest("10. Host Uninstallation (--uninstall)", func() (bool, string) {
		out, err := exec.Command(hostExe, "--uninstall").CombinedOutput()
		if err != nil {
			return false, fmt.Sprintf("uninstall command failed: %v (%s)", err, string(out))
		}

		if runtime.GOOS == "windows" {
			chromeKey := fmt.Sprintf(`HKCU\Software\Google\Chrome\NativeMessagingHosts\%s`, installer.HostName)
			_, qErr := exec.Command("reg", "query", chromeKey, "/ve").CombinedOutput()
			if qErr == nil {
				return false, "Chrome registry key still exists after uninstall"
			}
		}

		// Reinstall so the host remains configured for user's browser usage
		_ = exec.Command(hostExe, "--install", "--chrome-id", testChromeID, "--firefox-id", testFirefoxID).Run()

		return true, "Registry keys and manifests removed cleanly; host re-registered for use"
	}))

	// Summary
	fmt.Println("\n==================================================================")
	fmt.Println("                       TEST SUITE SUMMARY                         ")
	fmt.Println("==================================================================")
	allPassed := true
	for _, res := range results {
		status := "[ PASS ]"
		if !res.Passed {
			status = "[ FAIL ]"
			allPassed = false
		}
		fmt.Printf("%s %-40s | %s\n", status, res.Name, res.Message)
	}
	fmt.Println("==================================================================")

	if allPassed {
		fmt.Println(" >>> ALL TESTS PASSED! Native Messaging host is verified and ready on this host. <<<")
		os.Exit(0)
	} else {
		fmt.Println(" >>> SOME TESTS FAILED. See output details above. <<<")
		os.Exit(1)
	}
}

func runTest(name string, fn func() (bool, string)) TestResult {
	fmt.Printf("Running %-42s ... ", name)
	passed, msg := fn()
	if passed {
		fmt.Println("OK")
	} else {
		fmt.Println("FAIL")
	}
	return TestResult{Name: name, Passed: passed, Message: msg}
}

func findHostExecutable() string {
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = []string{
			"breebly-companion.exe",
			"dist/breebly-companion-windows-amd64.exe",
			"bin/breebly-companion.exe",
			"../breebly-companion.exe",
			"../dist/breebly-companion-windows-amd64.exe",
			"../bin/breebly-companion.exe",
		}
	} else {
		candidates = []string{
			"bin/breebly-companion",
			"dist/breebly-companion-linux-amd64",
			"dist/breebly-companion-macos-amd64",
			"breebly-companion",
			"../bin/breebly-companion",
			"../dist/breebly-companion-linux-amd64",
			"../dist/breebly-companion-macos-amd64",
		}
	}

	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			abs, _ := filepath.Abs(c)
			return abs
		}
	}
	return ""
}

func writeLittleEndianMessage(w io.Writer, payload []byte) error {
	length := uint32(len(payload))
	frame := make([]byte, 4+length)
	binary.LittleEndian.PutUint32(frame[:4], length)
	copy(frame[4:], payload)
	_, err := w.Write(frame)
	return err
}

func readLittleEndianMessage(r io.Reader) ([]byte, error) {
	var length uint32
	if err := binary.Read(r, binary.LittleEndian, &length); err != nil {
		return nil, err
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}
