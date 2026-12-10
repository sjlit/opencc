package call

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

func newRegistrationTestManager(t *testing.T) *Manager {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewManager(context.Background(), logger, ManagerOptions{DefaultDomain: testDomain})
	t.Cleanup(m.Close)
	return m
}

func TestManagerHandlesSofiaRegisterEvents(t *testing.T) {
	m := newRegistrationTestManager(t)

	register := esl.NewEvent()
	register.Node = "fs1"
	register.Set("Event-Name", "CUSTOM")
	register.Set("Event-Subclass", "sofia::register")
	register.Set("from-user", "1001")
	register.Set("from-host", testDomain)
	register.Set("contact", "sip:1001@192.168.6.76:5062")
	register.Set("expires", "3600")
	register.Set("user-agent", "pjsua")
	register.Set("profile-name", "default")
	register.Set("network-ip", "192.168.6.76")
	register.Set("network-port", "5062")
	m.HandleEvent(register)

	reg, ok := m.Devices().Registration(testDomain, "1001")
	if !ok || !reg.Registered {
		t.Fatalf("registration not stored: %+v, ok=%v", reg, ok)
	}
	if reg.Contact != "sip:1001@192.168.6.76:5062" || reg.UserAgent != "pjsua" || reg.Registrar != "fs1" {
		t.Fatalf("unexpected registration: %+v", reg)
	}
	if reg.NetworkIP != "192.168.6.76" || reg.NetworkPort != 5062 {
		t.Fatalf("unexpected network details: %+v", reg)
	}
	if reg.ExpiresAt == nil || time.Until(*reg.ExpiresAt) < 59*time.Minute {
		t.Fatalf("unexpected expiry: %+v", reg.ExpiresAt)
	}

	unregister := esl.NewEvent()
	unregister.Node = "fs1"
	unregister.Set("Event-Name", "sofia::unregister")
	unregister.Set("from-user", "1001")
	unregister.Set("from-host", testDomain)
	m.HandleEvent(unregister)

	if _, ok := m.Devices().Registration(testDomain, "1001"); ok {
		t.Fatal("registration should be removed after unregister")
	}
}

func TestManagerHandlesExpiresZeroAsUnregister(t *testing.T) {
	m := newRegistrationTestManager(t)

	register := esl.NewEvent()
	register.Node = "fs1"
	register.Set("Event-Name", "CUSTOM")
	register.Set("Event-Subclass", "sofia::register")
	register.Set("from-user", "1002")
	register.Set("from-host", testDomain)
	register.Set("expires", "3600")
	m.HandleEvent(register)
	if _, ok := m.Devices().Registration(testDomain, "1002"); !ok {
		t.Fatal("registration should exist")
	}

	unregister := esl.NewEvent()
	unregister.Node = "fs1"
	unregister.Set("Event-Name", "CUSTOM")
	unregister.Set("Event-Subclass", "sofia::register")
	unregister.Set("from-user", "1002")
	unregister.Set("from-host", testDomain)
	unregister.Set("expires", "0")
	m.HandleEvent(unregister)

	if _, ok := m.Devices().Registration(testDomain, "1002"); ok {
		t.Fatal("expires=0 should remove the registration")
	}
}

func TestManagerFallsBackToSIPURIParts(t *testing.T) {
	m := newRegistrationTestManager(t)

	register := esl.NewEvent()
	register.Node = "fs1"
	register.Set("Event-Name", "sofia::register")
	register.Set("from-host", testDomain)
	register.Set("contact", "\"1003\" <sip:1003@192.168.6.76:5064>")
	register.Set("expires", "60")
	m.HandleEvent(register)

	reg, ok := m.Devices().Registration(testDomain, "1003")
	if !ok || reg.Contact != "\"1003\" <sip:1003@192.168.6.76:5064>" {
		t.Fatalf("unexpected registration: %+v, ok=%v", reg, ok)
	}
}
