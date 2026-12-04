package jobs

import (
	"slices"
	"strings"
	"testing"

	"breebly/host/internal/protocol"
)

func TestCloudflareManifestArgs(t *testing.T) {
	for _, tc := range []struct {
		url    string
		direct bool
	}{
		{"https://customer-demo.cloudflarestream.com/one/manifest/video.m3u8?example=a%2Bb", true},
		{"https://videodelivery.net/two/manifest/video.mpd", true},
		{"https://watch.bytehighway.net/three/manifest/video.m3u8", true},
		{"https://customer-demo.cloudflarestream.com/one/iframe?src=video.m3u8", false},
		{"https://cloudflarestream.com.example.org/manifest/video.m3u8", false},
		{"https://example.org/course", false},
	} {
		args, err := BuildArgs(&protocol.CanonicalJobSpec{URL: tc.url, Format: "mp4", OutputDir: t.TempDir()}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(args[len(args)-2:], []string{"--", tc.url}) {
			t.Errorf("URL not preserved: %q", args)
		}
		i := slices.Index(args, "--use-extractors")
		if (i >= 0) != tc.direct || (i >= 0 && args[i+1] != "generic") {
			t.Errorf("wrong extractor for %s: %q", tc.url, args)
		}
	}
	const opaque = "https://customer-demo.cloudflarestream.com/one/playlist?demo=1"
	if cloudflareManifestName(opaque, "HLS") == "" || cloudflareManifestName(opaque, "") != "" {
		t.Fatal("opaque Cloudflare URLs should use the manifest reader only with a detected manifest type")
	}
	const base = "https://customer-demo.cloudflarestream.com/one/manifest/video.m3u8"
	name := cloudflareManifestName(base, "")
	if name == cloudflareManifestName(strings.Replace(base, "/one/", "/two/", 1), "") || name != cloudflareManifestName(base+"?token=renewed", "") {
		t.Error("generic manifest names should distinguish videos but ignore query parameters")
	}
}
