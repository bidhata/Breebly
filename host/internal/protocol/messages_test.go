package protocol

import (
	"encoding/json"
	"testing"
)

func TestHelloMessageSerialization(t *testing.T) {
	reqJSON := `{
		"protocol_version": 1,
		"request_id": "test-req-123",
		"action": "hello",
		"extension": {
			"name": "Breebly",
			"version": "1.0.0",
			"browser": "chrome"
		}
	}`

	var req HelloRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		t.Fatalf("failed to unmarshal HelloRequest: %v", err)
	}

	if req.Action != "hello" || req.RequestID != "test-req-123" || req.Extension.Browser != "chrome" {
		t.Errorf("unexpected HelloRequest values: %+v", req)
	}

	engine := EngineStatus{
		Ytdlp: EngineComponentStatus{
			Installed: true,
			Version:   "2026.01.01",
			Path:      "/usr/local/bin/yt-dlp",
		},
		FFmpeg: EngineComponentStatus{
			Installed: true,
			Version:   "7.0",
			Path:      "/usr/bin/ffmpeg",
		},
	}

	resp := NewHelloResult(req.RequestID, engine)
	data, err := MarshalEvent(resp)
	if err != nil {
		t.Fatalf("failed to marshal HelloResult: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("failed to parse back HelloResult: %v", err)
	}

	if parsed["event"] != "hello_result" {
		t.Errorf("expected event=hello_result, got %v", parsed["event"])
	}
	if parsed["protocol_version"].(float64) != 1 {
		t.Errorf("expected protocol_version=1, got %v", parsed["protocol_version"])
	}
}

func TestStartRequestNormalization(t *testing.T) {
	// Test 1: Flat Spec 1.0 format
	flatJSON := `{
		"action": "start",
		"job_id": "job-flat-1",
		"url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"format": "mp4",
		"quality": "1080p",
		"output_dir": "~/Downloads",
		"playlist": false,
		"user_agent": "Mozilla/5.0",
		"referer": "https://www.youtube.com",
		"origin": "https://www.youtube.com",
		"custom_flags": "--embed-thumbnail"
	}`

	var flatReq StartRequest
	if err := json.Unmarshal([]byte(flatJSON), &flatReq); err != nil {
		t.Fatalf("unmarshal flat start request failed: %v", err)
	}

	spec1, err := flatReq.Normalize()
	if err != nil {
		t.Fatalf("normalize flat failed: %v", err)
	}

	if spec1.JobID != "job-flat-1" || spec1.Format != "mp4" || spec1.Quality != "1080p" {
		t.Errorf("flat spec values incorrect: %+v", spec1)
	}
	if spec1.CustomFlags != "--embed-thumbnail" {
		t.Errorf("custom flags mismatch: got %q", spec1.CustomFlags)
	}

	// Test 2: Nested Spec 2.0 format
	nestedJSON := `{
		"protocol_version": 1,
		"request_id": "req-nested-2",
		"action": "start",
		"job": {
			"job_id": "job-nested-2",
			"source": {
				"type": "page",
				"url": "https://vimeo.com/12345678",
				"title": "Sample Vimeo Video"
			},
			"format": {
				"kind": "video",
				"container_preference": "mp4",
				"quality": "720p"
			},
			"playlist": {
				"enabled": true,
				"items": "1-3",
				"subfolder": true
			},
			"output": {
				"directory": "/tmp/videos"
			},
			"options": {
				"embed_thumbnail": true
			},
			"authentication": {
				"mode": "browser_cookies"
			},
			"media_context": {
				"user_agent": "CustomAgent/1.0",
				"referer": "https://vimeo.com",
				"origin": "https://vimeo.com"
			}
		}
	}`

	var nestedReq StartRequest
	if err := json.Unmarshal([]byte(nestedJSON), &nestedReq); err != nil {
		t.Fatalf("unmarshal nested start request failed: %v", err)
	}

	spec2, err := nestedReq.Normalize()
	if err != nil {
		t.Fatalf("normalize nested failed: %v", err)
	}

	if spec2.JobID != "job-nested-2" || spec2.Format != "mp4" || spec2.Quality != "720p" {
		t.Errorf("nested spec mismatch: %+v", spec2)
	}
	if !spec2.Playlist || spec2.PlaylistItems != "1-3" || !spec2.Subfolder {
		t.Errorf("nested playlist mismatch: %+v", spec2)
	}
}

func TestValidateURL(t *testing.T) {
	valid := []string{
		"http://example.com/video.mp4",
		"https://youtube.com/watch?v=123",
		"https://sub.domain.co.uk:8080/path?query=val#hash",
	}

	for _, u := range valid {
		if err := ValidateURL(u); err != nil {
			t.Errorf("expected valid URL for %q, got error: %v", u, err)
		}
	}

	invalid := []string{
		"file:///etc/passwd",
		"ftp://example.com/test",
		"javascript:alert(1)",
		"data:text/html,test",
		"/just/a/path",
		"",
		"://missing-scheme",
		"http://",
	}

	for _, u := range invalid {
		if err := ValidateURL(u); err == nil {
			t.Errorf("expected invalid URL for %q, got nil error", u)
		}
	}
}
