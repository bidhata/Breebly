package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"breebly/host/internal/jobs"
	"breebly/host/internal/protocol"
)

// The selected URL can have no filename extension. Both wire formats must carry
// the player's source type all the way to extractor selection (c1a94d7).
func TestRegOpaqueManifestWireFormats(t *testing.T) {
	const mediaURL = "https://customer-demo.cloudflarestream.com/lesson/playlist?part=a%2Bb&part=a+b"
	for _, shape := range []string{"flat", "nested"} {
		for _, sourceType := range []string{"HLS", "DASH", "page", ""} {
			t.Run(shape+"/"+sourceType, func(t *testing.T) {
				wire := fmt.Sprintf(`{"action":"start","job_id":"lesson","url":%q,"source_type":%q}`, mediaURL, sourceType)
				if shape == "nested" {
					wire = fmt.Sprintf(`{"action":"start","job":{"job_id":"lesson","source":{"url":%q,"type":%q}}}`, mediaURL, sourceType)
				}
				var request protocol.StartRequest
				if err := json.Unmarshal([]byte(wire), &request); err != nil {
					t.Fatal(err)
				}
				spec, err := request.Normalize()
				if err != nil {
					t.Fatal(err)
				}
				args, err := jobs.BuildArgs(spec, "", "")
				if err != nil {
					t.Fatal(err)
				}
				if len(args) < 2 || !slices.Equal(args[len(args)-2:], []string{"--", mediaURL}) {
					t.Fatalf("selected URL changed: %q", args)
				}
				index := slices.Index(args, "--use-extractors")
				if sourceType == "HLS" || sourceType == "DASH" {
					if index < 0 || args[index+1] != "generic" {
						t.Fatalf("lost detected playlist type: %q", args)
					}
				} else if index >= 0 {
					t.Fatalf("forced manifest reader for a page: %q", args)
				}
			})
		}
	}
}

// v1.0.3 supplied dedicated toolbar artwork including fractional scaling sizes.
// Check the actual PNGs selected by each manifest, independently of their filenames.
func TestRegBrowserToolbarAssets(t *testing.T) {
	root := filepath.Join("..", "..", "extension")
	for _, browser := range []string{"chrome", "firefox"} {
		t.Run(browser, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root, "manifest_"+browser+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var manifest struct {
				Icons  map[int]string `json:"icons"`
				Action struct {
					Icons map[int]string `json:"default_icon"`
				} `json:"action"`
			}
			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}
			for _, size := range []int{16, 20, 24, 32, 48, 64, 128} {
				path := manifest.Action.Icons[size]
				if path == "" || path == manifest.Icons[size] {
					t.Errorf("no dedicated %dpx toolbar asset: %q", size, path)
					continue
				}
				data, err := os.ReadFile(filepath.Join(root, path))
				if err != nil {
					t.Fatal(err)
				}
				img, err := png.Decode(bytes.NewReader(data))
				if err != nil {
					t.Fatalf("%s: %v", path, err)
				}
				if img.Bounds().Dx() != size || img.Bounds().Dy() != size {
					t.Errorf("%s: dimensions %v, want %dx%d", path, img.Bounds(), size, size)
				}
			}
		})
	}
}
