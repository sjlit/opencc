package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDeviceRepositoryCRUD(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.Devices()

	domain := "device-test.example.com"
	extension := "1001"
	ensureTestDomain(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = repo.DeleteDevice(cleanupCtx, domain, extension)
		testExec(t, st, cleanupCtx, `DELETE FROM roles WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM domains WHERE name = ?`, domain)
	})

	device := Device{
		Domain:         domain,
		Number:         extension,
		DisplayName:    "Test 1001",
		Password:       "Pwd#1001",
		CallTimeout:    30,
		UserContext:    "default",
		CallerIDName:   "Test 1001",
		CallerIDNumber: extension,
		Enabled:        true,
	}
	if err := repo.CreateDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateDevice(ctx, device); !errors.Is(err, ErrDeviceExists) {
		t.Fatalf("expected duplicate error, got %v", err)
	}

	got, err := repo.GetDevice(ctx, domain, extension)
	if err != nil {
		t.Fatal(err)
	}
	if got.Password != device.Password || got.CallTimeout != 30 || !got.Enabled {
		t.Fatalf("unexpected device: %+v", got)
	}
	if got.Revision != 1 {
		t.Fatalf("device version = %d, want 1", got.Revision)
	}

	device.DisplayName = "Updated"
	device.CallTimeout = 60
	if err := repo.UpdateDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	got, err = repo.GetDevice(ctx, domain, extension)
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName != "Updated" || got.CallTimeout != 60 {
		t.Fatalf("device not updated: %+v", got)
	}

	list, err := repo.ListDevices(ctx, domain)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Number != extension {
		t.Fatalf("unexpected device list: %+v", list)
	}

	if err := repo.DeleteDevice(ctx, domain, extension); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetDevice(ctx, domain, extension); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}
