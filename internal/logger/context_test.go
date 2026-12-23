package logger

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestFromIncludesFieldsAndAllowsOverride(t *testing.T) {
	var buf bytes.Buffer
	base := slog.New(slog.NewJSONHandler(&buf, nil))
	ctx := WithFields(context.Background(), "request_id", "req-1", "domain", "a.example.com")
	ctx = WithFields(ctx, "domain", "b.example.com", "call_id", "call-9")
	From(ctx, base).Info("hello", "node", "fs1")
	line := buf.String()
	for _, want := range []string{
		`"request_id":"req-1"`,
		`"domain":"b.example.com"`,
		`"call_id":"call-9"`,
		`"node":"fs1"`,
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("missing %s in %s", want, line)
		}
	}
}

func TestFromWithoutFieldsReturnsBase(t *testing.T) {
	var buf bytes.Buffer
	base := slog.New(slog.NewJSONHandler(&buf, nil))
	if got := From(context.Background(), base); got != base {
		t.Fatal("expected base logger when context has no fields")
	}
}

func TestMaskNumberAndSecret(t *testing.T) {
	cases := map[string]string{
		"15626585645": "*******5645",
		"1001":        "**01",
		"123456":      "****56",
		"123":         "*23",
		"12345":       "***45",
		"12":          "*2",
		"1":           "*",
		"":            "",
	}
	for input, want := range cases {
		if got := MaskNumber(input); got != want {
			t.Fatalf("MaskNumber(%q) = %q, want %q", input, got, want)
		}
	}
	if got := MaskSecret("Pwd#1001"); got != "***" {
		t.Fatalf("MaskSecret = %q", got)
	}
	if got := MaskSecret(""); got != "" {
		t.Fatalf("empty secret = %q", got)
	}
}
