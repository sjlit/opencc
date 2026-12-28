package callerlist

import (
	"errors"
	"strings"
	"testing"
)

func TestParseEntriesCSV(t *testing.T) {
	csv := "\ufeffnumber,note\n 13800138000 ,VIP\n13900139000,\n\n13800138000,dup\n"
	entries, err := ParseEntriesCSV(csv)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := NormalizeEntries(entries)
	if err != nil {
		t.Fatal(err)
	}
	if len(normalized) != 2 {
		t.Fatalf("entries = %+v, want 2 unique", normalized)
	}
	if normalized[0].Number != "13800138000" || normalized[0].Note != "dup" {
		t.Fatalf("duplicate last-wins failed: %+v", normalized[0])
	}
	if normalized[1].Number != "13900139000" || normalized[1].Note != "" {
		t.Fatalf("second entry = %+v", normalized[1])
	}
	rendered := EntriesCSV(normalized)
	if !strings.HasPrefix(rendered, "number,note\n") || !strings.Contains(rendered, "13800138000,dup") {
		t.Fatalf("rendered csv = %q", rendered)
	}
	if _, err := ParseEntriesCSV("number,note\n123,ok,extra\n"); !errors.Is(err, ErrCallerListInvalid) {
		t.Fatalf("three-column CSV error = %v", err)
	}
	if _, err := ParseEntriesCSV("bad number,x\n"); !errors.Is(err, ErrCallerListInvalid) {
		t.Fatalf("invalid number error = %v", err)
	}
}
