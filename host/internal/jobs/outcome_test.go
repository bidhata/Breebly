package jobs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"breebly/host/internal/protocol"
	"breebly/host/internal/storage"
)

type observeWrite func([]byte) (int, error)

func (write observeWrite) Write(frame []byte) (int, error) { return write(frame) }

func TestManagerCommitsBeforeTerminalEvent(t *testing.T) {
	for _, scenario := range []string{"complete", "unknown filename", "invalid flags", "cancel", "history write fails"} {
		t.Run(scenario, func(t *testing.T) {
			p := propNewMgr(t, false)
			history := t.TempDir()
			store, err := storage.NewStateStore(history, 50)
			if err != nil {
				t.Fatal(err)
			}
			p.m.store = store
			expectedDir := filepath.Join(p.dir, "playlist")
			if err := os.Mkdir(expectedDir, 0o700); err != nil {
				t.Fatal(err)
			}
			expectedFile := filepath.Join(expectedDir, "track.mp3")
			p.m.ytdlpPath = propFake(t, fmt.Sprintf("echo '[download] Destination: part.webm'\necho '[ExtractAudio] Destination: %s'\ntouch %q\n", expectedFile, expectedFile))
			req := &protocol.StartRequest{JobID: "outcome", URL: "https://h/test", OutputDir: p.dir}
			switch scenario {
			case "unknown filename":
				p.m.ytdlpPath = propFake(t, "exit 0\n")
			case "invalid flags":
				flags := `--sub-langs "unfinished`
				req.CustomFlags = &flags
			case "cancel":
				p.m.ytdlpPath = propFake(t, "exec sleep 5\n")
			case "history write fails":
				// The fake child has started, so acceptance and downloading are on disk.
				// Preserve that file and make replacement fail even when tests run as root.
				file := filepath.Join(history, "jobs.json")
				p.m.ytdlpPath = propFake(t, fmt.Sprintf("mv %q %q && mkdir %q && touch %q && echo '[download] Destination: %s'\n", file, file+".previous", file, expectedFile, expectedFile))
			}
			terminal := 0
			writer := protocol.NewWriter(observeWrite(func(frame []byte) (int, error) {
				var ev map[string]any
				if err := json.Unmarshal(frame[4:], &ev); err != nil {
					t.Error(err)
					return len(frame), nil
				}
				if !propIsTerminalEvent(ev) {
					return len(frame), nil
				}
				terminal++
				if scenario == "history write fails" {
					if ev["event"] != "job_error" || ev["code"] != protocol.ErrCodeInternalError || !strings.Contains(fmt.Sprint(ev["message"]), "Check the output folder") {
						t.Errorf("misreported save failure: %v", ev)
					}
					if _, err := os.Stat(expectedFile); err != nil {
						t.Errorf("finished output no longer exists: %v", err)
					}
					return len(frame), nil
				}
				records, err := store.LoadAll()
				if err != nil || len(records) != 1 {
					t.Errorf("at terminal write: records=%v err=%v", records, err)
					return len(frame), nil
				}
				record := records[0]
				if record.JobID != ev["job_id"] || record.State != ev["state"] {
					t.Errorf("record=%+v event=%v", record, ev)
				}
				switch scenario {
				case "complete":
					if record.OutputDir != expectedDir || record.Filename != "track.mp3" || record.OutputDir != ev["output_dir"] || record.Filename != ev["filename"] || record.CompletedAt == "" || record.CompletedAt != ev["completed_at"] {
						t.Errorf("record=%+v event=%v", record, ev)
					}
				case "unknown filename":
					if record.State != "completed" || record.Filename != "" || ev["filename"] != nil {
						t.Errorf("invented a filename: record=%+v event=%v", record, ev)
					}
				case "invalid flags", "cancel":
					code := protocol.ErrCodeInvalidFlags
					if scenario == "cancel" {
						code = protocol.ErrCodeCancelled
					}
					if record.ErrorCode != code || ev["code"] != code || record.ErrorMessage != ev["message"] {
						t.Errorf("record=%+v event=%v", record, ev)
					}
				}
				return len(frame), nil
			}), 0)
			if err := p.m.HandleStart(t.Context(), req, writer, propLogger()); err != nil {
				t.Fatal(err)
			}
			if scenario == "cancel" {
				if err := p.m.HandleCancel(t.Context(), req.JobID, writer, propLogger()); err != nil {
					t.Fatal(err)
				}
			}
			p.waitIdle(t)
			if terminal != 1 {
				t.Fatalf("got %d terminals", terminal)
			}
			if scenario == "history write fails" {
				previous, err := os.ReadFile(filepath.Join(history, "jobs.json.previous"))
				if err != nil {
					t.Fatal(err)
				}
				var records []*storage.PersistedJob
				if err := json.Unmarshal(previous, &records); err != nil || len(records) != 1 || records[0].State != "downloading" {
					t.Errorf("unexpected prior state: %s", previous)
				}
			}
		})
	}
}
