package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseCallerEntriesCSV(t *testing.T) {
	csv := "\ufeffnumber,note\n 13800138000 ,VIP\n13900139000,\n\n13800138000,dup\n"
	entries, err := ParseCallerEntriesCSV(csv)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := normalizeCallerEntries(entries)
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
	rendered := CallerEntriesCSV(normalized)
	if !strings.HasPrefix(rendered, "number,note\n") || !strings.Contains(rendered, "13800138000,dup") {
		t.Fatalf("rendered csv = %q", rendered)
	}
	if _, err := ParseCallerEntriesCSV("number,note\n123,ok,extra\n"); err == nil {
		t.Fatal("three-column CSV accepted")
	}
	if _, err := ParseCallerEntriesCSV("bad number,x\n"); err == nil {
		t.Fatal("invalid number accepted")
	}
}

func TestConfigSnapshotInCallerList(t *testing.T) {
	enabled := CallerList{ID: 1, Domain: "example.com", Name: "vip", Enabled: true}
	disabled := CallerList{ID: 2, Domain: "example.com", Name: "off", Enabled: false}
	snapshot := &ConfigSnapshot{
		callerLists: map[string]map[string]CallerList{
			"example.com": {"vip": enabled, "off": disabled},
		},
		callerEntries: map[string]map[string]map[string]struct{}{
			"example.com": {
				"vip": {"13800138000": {}},
				"off": {"13900139000": {}},
			},
		},
	}
	if member, found, err := snapshot.InCallerList("example.com", "vip", " 13800138000 "); err != nil || !found || !member {
		t.Fatalf("vip member = %v found %v err %v", member, found, err)
	}
	if member, found, err := snapshot.InCallerList("example.com", "vip", "10086"); err != nil || !found || member {
		t.Fatalf("vip non-member = %v found %v err %v", member, found, err)
	}
	if member, found, err := snapshot.InCallerList("example.com", "off", "13900139000"); err != nil || !found || member {
		t.Fatalf("disabled list = %v found %v err %v", member, found, err)
	}
	if member, found, err := snapshot.InCallerList("example.com", "missing", "1"); err != nil || found || member {
		t.Fatalf("missing list = %v found %v err %v", member, found, err)
	}
}

func TestCreateCallerListWithEntriesValidatesBeforeWriting(t *testing.T) {
	repo := &CallerListRepository{}
	_, err := repo.CreateCallerListWithEntries(context.Background(), CallerList{
		Domain: "example.com", Name: "vip", Enabled: true,
	}, []CallerEntry{{Number: "bad number"}})
	if !errors.Is(err, ErrCallerListInvalid) {
		t.Fatalf("invalid entry error = %v, want ErrCallerListInvalid", err)
	}
}
