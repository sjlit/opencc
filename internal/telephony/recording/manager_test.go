package recording

import (
	"strings"
	"testing"
)

func TestSafePathComponent(t *testing.T) {
	cases := map[string]string{
		"example.com": "example.com",
		"../etc":      ".._etc",
		"..":          "unknown",
		"":            "unknown",
		"fs/1":        "fs_1",
	}
	for input, want := range cases {
		if got := safePathComponent(input); got != want {
			t.Errorf("safePathComponent(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestRecordingPathUsesSafeComponents(t *testing.T) {
	m := &Manager{opts: Options{Root: "/recordings"}}
	path := m.recordingPath("example.com", CallKey{Node: "../fs1", ID: "call-1"}, "rec-1")
	if strings.Contains(path, "/../") || strings.HasSuffix(path, "/..") {
		t.Fatalf("path contains traversal: %s", path)
	}
	if !strings.Contains(path, "example.com") || !strings.Contains(path, "call-1") || !strings.Contains(path, "rec-1.wav") {
		t.Fatalf("unexpected path: %s", path)
	}
}

func TestIsAgentLeg(t *testing.T) {
	cases := []struct {
		leg  LegInfo
		want bool
	}{
		{LegInfo{LegRole: "agent", DeviceNumber: "1001"}, true},
		{LegInfo{LegRole: "callee", DeviceNumber: "1001"}, false},
		{LegInfo{LegRole: "caller", DeviceNumber: "1001"}, false},
		{LegInfo{LegRole: "supervisor", DeviceNumber: "1001"}, false},
		{LegInfo{LegRole: "agent"}, false},
	}
	for _, item := range cases {
		if got := isAgentLeg(item.leg); got != item.want {
			t.Errorf("isAgentLeg(%+v) = %v, want %v", item.leg, got, item.want)
		}
	}
}
