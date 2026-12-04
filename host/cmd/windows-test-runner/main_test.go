package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"breebly/host/internal/protocol"
)

func TestPropHostResponseFrames(t *testing.T) {
	// Build the wire representation independently of the protocol package.
	for _, size := range []int{1, 255, 256, 65535, 65536, int(protocol.DefaultMaxReadSize) + 1, int(protocol.DefaultMaxWriteSize)} {
		payload := bytes.Repeat([]byte("x"), size)
		frame := binary.LittleEndian.AppendUint32(nil, uint32(size))
		got, err := readLittleEndianMessage(bytes.NewReader(append(frame, payload...)))
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("frame size %d: got %d bytes, %v", size, len(got), err)
		}
	}
	for _, tc := range []struct {
		size uint32
		want error
	}{{0, protocol.ErrZeroLength}, {protocol.DefaultMaxWriteSize + 1, protocol.ErrMessageTooLarge}} {
		header := binary.LittleEndian.AppendUint32(nil, tc.size)
		if _, err := readLittleEndianMessage(bytes.NewReader(header)); !errors.Is(err, tc.want) {
			t.Errorf("size %d: got %v, want %v", tc.size, err, tc.want)
		}
	}
}

// The child is this test binary running just the fixture function. Its stdout is
// reserved for frames; it never invokes the companion, registration or a browser.
func TestSyntheticHandshakes(t *testing.T) {
	for _, tc := range []struct {
		browser, event, id string
		exit               int
		want               bool
	}{
		{"Chrome", "hello_result", "test-req-chrome", 0, true},
		{"Chrome", "hello_result", "different", 0, false},
		{"Chrome", "other", "test-req-chrome", 0, false},
		{"Chrome", "hello_result", "test-req-chrome", 3, false},
		{"Firefox", "hello_result", "different", 3, true},
		{"Firefox", "other", "test-req-firefox", 0, false},
	} {
		t.Run(tc.browser+"/"+tc.event+"/"+tc.id+"/"+strconv.Itoa(tc.exit), func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHandshakeFixture$")
			cmd.Env = append(os.Environ(), "BREEBLY_TEST_BROWSER="+tc.browser, "BREEBLY_TEST_EVENT="+tc.event,
				"BREEBLY_TEST_ID="+tc.id, "BREEBLY_TEST_EXIT="+strconv.Itoa(tc.exit))
			check := chromeHandshake
			if tc.browser == "Firefox" {
				check = firefoxHandshake
			}
			passed, msg := withHost(cmd, check)
			if passed != tc.want || cmd.ProcessState == nil {
				t.Fatalf("got passed=%v, process state=%v: %s", passed, cmd.ProcessState, msg)
			}
		})
	}
}

func TestHandshakeFixture(t *testing.T) {
	browser := os.Getenv("BREEBLY_TEST_BROWSER")
	if browser == "" {
		return
	}
	var size uint32
	if err := binary.Read(os.Stdin, binary.LittleEndian, &size); err != nil || size > 512 {
		os.Exit(10)
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(os.Stdin, payload); err != nil {
		os.Exit(11)
	}
	name := strings.ToLower(browser)
	want := fmt.Sprintf(`{"protocol_version":1,"request_id":"test-req-%s","action":"hello","extension":{"name":"%s Test","version":"1.0.0","browser":"%s"}}`, name, browser, name)
	if string(payload) != want {
		os.Exit(12)
	}
	reply := fmt.Sprintf(`{"event":%q,"request_id":%q}`, os.Getenv("BREEBLY_TEST_EVENT"), os.Getenv("BREEBLY_TEST_ID"))
	frame := binary.LittleEndian.AppendUint32(nil, uint32(len(reply)))
	if _, err := os.Stdout.Write(append(frame, reply...)); err != nil {
		os.Exit(13)
	}
	// Completion is only possible if the parent closes stdin before waiting.
	if trailing, err := io.ReadAll(os.Stdin); err != nil || len(trailing) != 0 {
		os.Exit(14)
	}
	code, err := strconv.Atoi(os.Getenv("BREEBLY_TEST_EXIT"))
	if err != nil {
		os.Exit(15)
	}
	os.Exit(code)
}

func TestPropDownloadSummaryReportsFileSize(t *testing.T) {
	dir := t.TempDir()
	if ok, _ := downloadSummary(dir, "fixture"); ok {
		t.Fatal("empty directory passed")
	}
	for _, size := range []int{0, 1, 255, 65537} {
		if err := os.WriteFile(filepath.Join(dir, "fixture"), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("Successfully downloaded fixture (%d bytes)", size)
		if ok, got := downloadSummary(dir, "fixture"); !ok || got != want {
			t.Fatalf("got (%v, %q), want (true, %q)", ok, got, want)
		}
	}
}

func TestMediaRequestEquivalence(t *testing.T) {
	for _, dir := range []string{"", `C:\folder with space\x`, "café"} {
		var wire bytes.Buffer
		host := hostProcess{stdin: bufferPipe{&wire}}
		if err := host.startMediaJob("fixture", "https://example.test/movie", dir); err != nil {
			t.Fatal(err)
		}
		var size uint32
		if err := binary.Read(&wire, binary.LittleEndian, &size); err != nil || int(size) != wire.Len() {
			t.Fatalf("bad request frame: %d, %v", size, err)
		}
		want := map[string]any{"protocol_version": float64(1), "action": "start", "job_id": "fixture", "url": "https://example.test/movie", "format": "mp4", "quality": "best"}
		if dir != "" {
			want["output_dir"] = dir
		}
		var got map[string]any
		if err := json.Unmarshal(wire.Bytes(), &got); err != nil || !reflect.DeepEqual(want, got) {
			t.Fatalf("request %s: want %v, error %v", wire.Bytes(), want, err)
		}
	}
}

type bufferPipe struct{ *bytes.Buffer }

func (bufferPipe) Close() error { return nil }

func TestSyntheticProtocolChecks(t *testing.T) {
	for _, tc := range []struct {
		name    string
		check   func(*hostProcess) (bool, string)
		message string
	}{
		{"folders", checkFolders, "Directory validation and default paths resolved (fixture)"},
		{"flags", checkFlagRejection, "Malicious command execution flag was blocked at protocol boundary"},
		{"cancel", checkCancellation, "Job cancel-test-uuid-42 enqueued and cancellation handled cleanly"},
		{"download", checkDownload, "Successfully downloaded fixture.bin (7 bytes)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestScriptedHostFixture$")
			cmd.Env = append(os.Environ(), "BREEBLY_TEST_SCRIPT="+tc.name)
			passed, msg := withHost(cmd, tc.check)
			if !passed || msg != tc.message || !cmd.ProcessState.Success() {
				t.Fatalf("passed=%v, exit=%v, message=%q", passed, cmd.ProcessState, msg)
			}
		})
	}
}

func TestScriptedHostFixture(t *testing.T) {
	script := os.Getenv("BREEBLY_TEST_SCRIPT")
	if script == "" {
		return
	}
	reader := protocol.NewReader(os.Stdin, 0)
	writer := protocol.NewWriter(os.Stdout, 0)
	read := func(action string) map[string]any {
		frame, err := reader.ReadMessage()
		var request map[string]any
		if err != nil || json.Unmarshal(frame, &request) != nil || request["action"] != action || request["protocol_version"] != float64(1) {
			os.Exit(20)
		}
		return request
	}
	reply := func(message string) {
		if err := writer.WriteMessage([]byte(message)); err != nil {
			os.Exit(21)
		}
	}
	switch script {
	case "folders":
		if read("open_folder")["request_id"] != "bad-dir" {
			os.Exit(22)
		}
		reply(`{"ok":false}`)
		if read("open_folder")["request_id"] != "good-dir" {
			os.Exit(23)
		}
		reply(`{"ok":true}`)
		read("get_default_dirs")
		reply(`{"ok":true,"directories":{"downloads":"fixture"}}`)
	case "flags":
		read("start") // Treat the request as data; never interpret flags or launch jobs.
		reply(`{"event":"job_accepted"}`)
		reply(`{"event":"job_error","message":"not permitted"}`)
	case "cancel":
		start := read("start")
		reply(`{"job_id":"cancel-test-uuid-42","state":"accepted"}`)
		if read("cancel")["job_id"] != start["job_id"] {
			os.Exit(24)
		}
	case "download":
		dir, ok := read("start")["output_dir"].(string)
		if !ok || filepath.Dir(dir) != filepath.Clean(os.TempDir()) || !strings.HasPrefix(filepath.Base(dir), "uvd-e2e-dl-") {
			os.Exit(25)
		}
		if err := os.WriteFile(filepath.Join(dir, "fixture.bin"), []byte("fixture"), 0o600); err != nil {
			os.Exit(26)
		}
		reply(`{"event":"progress"}`)
		reply(`{"event":"job_complete","filename":"fixture.bin"}`)
	default:
		os.Exit(27)
	}
	if _, err := reader.ReadMessage(); !errors.Is(err, io.EOF) {
		os.Exit(28)
	}
	os.Exit(0)
}
