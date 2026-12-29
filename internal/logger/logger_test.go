package logger

import (
	"bytes"
	"strings"
	"testing"
)

func TestOptionsFormatLevelAndOutput(t *testing.T) {
	var buf bytes.Buffer
	log := New(Options{Level: "debug", Format: "json", Output: &buf})
	log.Debug("hello", "k", "v")
	out := buf.String()
	if !strings.Contains(out, `"level":"DEBUG"`) || !strings.Contains(out, `"msg":"hello"`) || !strings.Contains(out, `"k":"v"`) {
		t.Fatalf("json debug output=%q", out)
	}
	buf.Reset()
	log = New(Options{Level: "error", Format: "text", AddSource: true, Output: &buf})
	log.Warn("hidden")
	if buf.Len() != 0 {
		t.Fatalf("warn not filtered: %q", buf.String())
	}
	log.Error("visible")
	if !strings.Contains(buf.String(), "source=") {
		t.Fatalf("missing source: %q", buf.String())
	}
}
