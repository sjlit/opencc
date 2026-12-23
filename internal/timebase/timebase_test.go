package timebase

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestFormatUsesSystemLocationNotUTC(t *testing.T) {
	orig := time.Local
	defer func() { time.Local = orig }()
	loc := time.FixedZone("Test/System", 8*3600)
	time.Local = loc

	at := time.Date(2026, 12, 23, 9, 30, 0, 123456000, loc)
	got := Format(at)
	if !strings.HasPrefix(got, "2026-12-23T09:30:00.123456+08:00") {
		t.Fatalf("Format = %q", got)
	}
	if strings.HasSuffix(got, "Z") {
		t.Fatalf("system zone output must not use UTC suffix: %q", got)
	}
	if start := StartOfDay(at); !start.Equal(time.Date(2026, 12, 23, 0, 0, 0, 0, loc)) {
		t.Fatalf("StartOfDay = %v", start)
	}
	if Info().OffsetSeconds != 8*3600 {
		t.Fatalf("offset = %d", Info().OffsetSeconds)
	}
	_ = os.Unsetenv("TZ")
}
