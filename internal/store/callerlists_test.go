package store

import (
	"context"
	"errors"
	"testing"
)

func TestCreateCallerListWithEntriesValidatesBeforeWriting(t *testing.T) {
	repo := &CallerListRepository{}
	_, err := repo.CreateCallerListWithEntries(context.Background(), CallerList{
		Domain: "example.com", Name: "vip", Enabled: true,
	}, []CallerEntry{{Number: "bad number"}})
	if !errors.Is(err, ErrCallerListInvalid) {
		t.Fatalf("invalid entry error = %v, want ErrCallerListInvalid", err)
	}
}
