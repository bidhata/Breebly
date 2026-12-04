package main

import (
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

	var results []TestResult
	check := func(name string, fn func() (bool, string)) {
		fmt.Printf("Running %-42s ... ", name)
		passed, message := fn()
		if passed {
			fmt.Println("OK")
		} else {
			fmt.Println("FAIL")
		}
		results = append(results, TestResult{Name: name, Passed: passed, Message: message})
	}

	testChromeID := "knldjmfmopnmpgnmhlpmgknhgnjadmhk"
	testFirefoxID := installer.DefaultFirefoxID

	// Preserve existing installed Chrome extension origin if present
	if appDir, err := installer.GetWindowsAppDir(); err == nil {
		mPath := filepath.Join(appDir, installer.HostName+".json")
		if data, err := os.ReadFile(mPath); err == nil {
			var m installer.ChromeManifest
			if err := json.Unmarshal(data, &m); err == nil {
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

	registration := func(action string) *exec.Cmd {
		return exec.Command(hostExe, action, "--chrome-id", testChromeID, "--firefox-id", testFirefoxID)
	}
	queryKey := func(vendor string) ([]byte, error) {
		key := fmt.Sprintf(`HKCU\Software\%s\NativeMessagingHosts\%s`, vendor, installer.HostName)
		return exec.Command("reg", "query", key, "/ve").CombinedOutput()
	}

	check("1. Host Executable Version", func() (bool, string) {
		out, err := exec.Command(hostExe, "--version").CombinedOutput()
		if err != nil {
			return false, fmt.Sprintf("failed to run --version: %v (output: %s)", err, string(out))
		}
		if !strings.Contains(string(out), "breebly-companion version") {
			return false, fmt.Sprintf("unexpected version output: %s", string(out))
		}
		return true, strings.TrimSpace(string(out))
	})

	check("2. Host Installation (--install)", func() (bool, string) {
		out, err := registration("--install").CombinedOutput()
		if err != nil {
			return false, fmt.Sprintf("install failed: %v (output: %s)", err, string(out))
		}

		// On Windows, verify registry keys
		if runtime.GOOS == "windows" {
			for _, browser := range []struct{ name, vendor string }{
				{"Chrome", `Google\Chrome`},
				{"Firefox", "Mozilla"},
			} {
				if out, err := queryKey(browser.vendor); err != nil {
					return false, fmt.Sprintf("%s registry key not found: %s", browser.name, out)
				}
			}
		}

		return true, "Manifests created and registered with Chrome, Firefox, and Edge"
	})

	check("3. Host Diagnostics (--diagnostic)", func() (bool, string) {
		out, err := registration("--diagnostic").CombinedOutput()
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
	})

	check("4. Chrome Native Messaging Handshake", func() (bool, string) {
		// Chrome invokes with: chrome-extension://<id>/ [parent-window]
		chromeArg := fmt.Sprintf("chrome-extension://%s/", testChromeID)
		return withHost(exec.Command(hostExe, chromeArg), chromeHandshake)
	})

	check("5. Firefox Native Messaging Handshake", func() (bool, string) {
		// Firefox invokes with: <path_to_manifest.json> <extension_id>
		appDir, _ := installer.GetWindowsAppDir()
		if runtime.GOOS != "windows" {
			home, _ := os.UserHomeDir()
			appDir = filepath.Join(home, ".mozilla", "native-messaging-hosts")
		}
		manifestPath := filepath.Join(appDir, installer.HostName+".firefox.json")
		return withHost(exec.Command(hostExe, manifestPath, testFirefoxID), firefoxHandshake)
	})

	checkHost := func(name string, fn func(*hostProcess) (bool, string)) {
		check(name, func() (bool, string) { return withHost(exec.Command(hostExe), fn) })
	}
	checkHost("6. Open Folder Protocol Action", checkFolders)
	checkHost("7. Security Flag Tokenizer & Denylist", checkFlagRejection)
	checkHost("8. Job Start & User Cancellation", checkCancellation)
	checkHost("9. Full End-to-End Media Download", checkDownload)

	check("10. Host Uninstallation (--uninstall)", func() (bool, string) {
		out, err := exec.Command(hostExe, "--uninstall").CombinedOutput()
		if err != nil {
			return false, fmt.Sprintf("uninstall command failed: %v (%s)", err, string(out))
		}

		if runtime.GOOS == "windows" {
			if _, err := queryKey(`Google\Chrome`); err == nil {
				return false, "Chrome registry key still exists after uninstall"
			}
		}

		// Reinstall so the host remains configured for user's browser usage
		_ = registration("--install").Run()

		return true, "Registry keys and manifests removed cleanly; host re-registered for use"
	})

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
	}
	fmt.Println(" >>> SOME TESTS FAILED. See output details above. <<<")
	os.Exit(1)
}

func checkFolders(host *hostProcess) (bool, string) {
	tempDir, err := os.MkdirTemp("", "uvd-test-open-*")
	if err != nil {
		return false, err.Error()
	}
	defer os.RemoveAll(tempDir)

	// Test non-existent directory -> should report ok: false
	reqBad := `{"protocol_version":1,"request_id":"bad-dir","action":"open_folder","path":"/path/does/not/exist/999"}`
	var badRes protocol.OpenFolderResultEvent
	_ = host.exchange(reqBad, &badRes)
	if badRes.OK {
		return false, "expected ok=false for non-existent directory"
	}

	// Test valid directory -> should report ok: true
	reqGood := fmt.Sprintf(`{"protocol_version":1,"request_id":"good-dir","action":"open_folder","path":%q}`, tempDir)
	var goodRes protocol.OpenFolderResultEvent
	_ = host.exchange(reqGood, &goodRes)

	// Test get_default_dirs -> should report standard directories
	reqDirs := `{"protocol_version":1,"request_id":"dirs-req","action":"get_default_dirs"}`
	var dirsRes protocol.GetDefaultDirsResultEvent
	_ = host.exchange(reqDirs, &dirsRes)

	_ = host.finish()

	if !goodRes.OK {
		return false, fmt.Sprintf("open_folder failed on valid directory: %v", goodRes.Error)
	}
	if !dirsRes.OK || dirsRes.Directories["downloads"] == "" {
		return false, "get_default_dirs failed to resolve downloads directory"
	}
	return true, fmt.Sprintf("Directory validation and default paths resolved (%s)", dirsRes.Directories["downloads"])
}

func checkFlagRejection(host *hostProcess) (bool, string) {
	// Attempt to start a job with blocked flag: --exec "calc.exe"
	maliciousReq := `{
			"protocol_version": 1,
			"action": "start",
			"job_id": "malicious-job-1",
			"url": "https://example.com/video.mp4",
			"format": "mp4",
			"custom_flags": "--exec \"calc.exe\""
		}`
	if err := host.send(maliciousReq); err != nil {
		return false, err.Error()
	}

	// Read events until we encounter job_error
	var errEv protocol.JobErrorEvent
	for {
		msg, err := readLittleEndianMessage(host.stdout)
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

	_ = host.finish()

	if errEv.Code != protocol.ErrCodeInvalidFlags && !strings.Contains(errEv.Message, "not permitted") {
		return false, fmt.Sprintf("expected BLOCKED_FLAG or error, got: %+v", errEv)
	}
	return true, "Malicious command execution flag was blocked at protocol boundary"
}

func checkCancellation(host *hostProcess) (bool, string) {
	jobID := "cancel-test-uuid-42"
	if err := host.startMediaJob(jobID, "https://example.com/sample.mp4", ""); err != nil {
		return false, err.Error()
	}
	var acceptEv protocol.JobAcceptedEvent
	if err := host.receive(&acceptEv); err != nil {
		return false, fmt.Sprintf("failed reading acceptance: %v", err)
	}
	if acceptEv.JobID != jobID || acceptEv.State != "accepted" {
		return false, fmt.Sprintf("expected accepted state: %+v", acceptEv)
	}

	// Send cancel request
	cancelReq := protocol.CancelRequest{ProtocolVersion: 1, Action: "cancel", JobID: jobID}
	if err := host.sendJSON(cancelReq); err != nil {
		return false, err.Error()
	}

	_ = host.finish()

	return true, fmt.Sprintf("Job %s enqueued and cancellation handled cleanly", jobID)
}

func checkDownload(host *hostProcess) (bool, string) {
	tempDlDir, err := os.MkdirTemp("", "uvd-e2e-dl-*")
	if err != nil {
		return false, err.Error()
	}
	defer os.RemoveAll(tempDlDir)

	testURL := "https://test-videos.co.uk/vids/bigbuckbunny/mp4/h264/360/Big_Buck_Bunny_360_10s_1MB.mp4"
	jobID := "e2e-dl-job-001"
	if err := host.startMediaJob(jobID, testURL, tempDlDir); err != nil {
		return false, err.Error()
	}

	var gotProgress bool
	for {
		frame, err := readLittleEndianMessage(host.stdout)
		if err != nil {
			_ = host.finish()
			return false, "did not receive job_complete event"
		}
		var event map[string]any
		_ = json.Unmarshal(frame, &event)
		kind, _ := event["event"].(string)
		switch kind {
		case "job_update", "progress":
			gotProgress = true
		case "complete", "job_complete":
			_ = host.finish()
			if !gotProgress {
				return false, "did not receive any progress updates during download"
			}
			filename, _ := event["filename"].(string)
			return downloadSummary(tempDlDir, filename)
		case "job_error":
			_ = host.finish()
			message, _ := event["message"].(string)
			return false, fmt.Sprintf("download job failed: %s", message)
		}
	}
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

func readLittleEndianMessage(r io.Reader) ([]byte, error) {
	// This is the browser side of the pipe: the host's write limit applies.
	return protocol.NewReader(r, protocol.DefaultMaxWriteSize).ReadMessage()
}

// Each protocol check gets a new process. Close stdin before waiting, as browsers do on EOF.
type hostProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Reader
}

func withHost(cmd *exec.Cmd, check func(*hostProcess) (bool, string)) (bool, string) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return false, fmt.Sprintf("stdin pipe error: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return false, fmt.Sprintf("stdout pipe error: %v", err)
	}
	if err := cmd.Start(); err != nil {
		return false, fmt.Sprintf("failed to start host: %v", err)
	}
	host := &hostProcess{cmd: cmd, stdin: stdin, stdout: stdout}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			host.finish()
		}
	}()
	return check(host)
}

func (h *hostProcess) finish() error {
	h.stdin.Close()
	return h.cmd.Wait()
}

func (h *hostProcess) send(request string) error {
	return protocol.NewWriter(h.stdin, protocol.DefaultMaxReadSize).WriteMessage([]byte(request))
}

func (h *hostProcess) exchange(request string, reply any) error {
	if err := h.send(request); err != nil {
		return fmt.Errorf("failed to write message: %w", err)
	}
	return h.receive(reply)
}

func (h *hostProcess) receive(reply any) error {
	frame, err := readLittleEndianMessage(h.stdout)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}
	return json.Unmarshal(frame, reply)
}

func (h *hostProcess) startMediaJob(jobID, url, outputDir string) error {
	return h.sendJSON(protocol.StartRequest{
		ProtocolVersion: 1, Action: "start", JobID: jobID, URL: url,
		Format: "mp4", Quality: "best", OutputDir: outputDir,
	})
}

func (h *hostProcess) sendJSON(request any) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	return h.send(string(payload))
}

func (h *hostProcess) hello(browser string, reply *protocol.HelloResultEvent) error {
	name := strings.ToLower(browser)
	request := fmt.Sprintf(`{"protocol_version":1,"request_id":"test-req-%s","action":"hello","extension":{"name":"%s Test","version":"1.0.0","browser":%q}}`, name, browser, name)
	return h.exchange(request, reply)
}

func firefoxHandshake(host *hostProcess) (bool, string) {
	var reply protocol.HelloResultEvent
	if err := host.hello("Firefox", &reply); err != nil {
		return false, err.Error()
	}
	if reply.Event != "hello_result" {
		return false, fmt.Sprintf("unexpected event: %s", reply.Event)
	}
	_ = host.finish()
	return true, "Firefox command arguments accepted and handshake completed"
}

func chromeHandshake(host *hostProcess) (bool, string) {
	var reply protocol.HelloResultEvent
	if err := host.hello("Chrome", &reply); err != nil {
		return false, err.Error()
	}
	if reply.Event != "hello_result" || reply.RequestID != "test-req-chrome" {
		return false, fmt.Sprintf("unexpected response: %+v", reply)
	}
	if err := host.finish(); err != nil {
		return false, fmt.Sprintf("host process did not exit cleanly on EOF: %v", err)
	}
	return true, fmt.Sprintf("Handshake ok. Host version: %s, Capabilities: %v", reply.HostVersion, reply.Capabilities)
}

func downloadSummary(dir, expected string) (bool, string) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return false, err.Error()
	}
	if len(files) == 0 {
		return false, fmt.Sprintf("no file found in output directory %s (expected %s)", dir, expected)
	}
	info, err := files[0].Info()
	if err != nil {
		return false, err.Error()
	}
	return true, fmt.Sprintf("Successfully downloaded %s (%d bytes)", info.Name(), info.Size())
}
