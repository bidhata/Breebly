package main

import "testing"

func TestPropBrowserInvocationUsesOnlyFirstArgument(t *testing.T) {
	for _, tc := range []struct {
		first string
		want  bool
	}{
		{"chrome-extension://fixture/", true}, {"path with spaces/fixture.json", true}, {"--parent-window=0", true},
		{"", false}, {"--version", false}, {"--diagnostic", false}, {"manifest.json.bak", false},
	} {
		for _, tail := range [][]string{nil, {"fixture@test"}, {"--install"}, {"chrome-extension://fixture/", "fixture.json"}} {
			args := append([]string{tc.first}, tail...)
			if got := isBrowserInvocation(args); got != tc.want {
				t.Errorf("args %q: got %v, want %v", args, got, tc.want)
			}
		}
	}
	if isBrowserInvocation(nil) {
		t.Error("empty argument list detected as browser invocation")
	}
}
