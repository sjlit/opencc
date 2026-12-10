package control

import "testing"

func TestDeviceInfoContainsAcdState(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	if _, err := mgr.Devices().AgentLogin(testDomain, 101, "1001"); err != nil {
		t.Fatal(err)
	}
	svc := NewService(mgr, nil, testLogger())
	info, err := svc.Device(ctx, testDomain, "1001")
	if err != nil {
		t.Fatal(err)
	}
	if info.CurrentUser == nil || info.CurrentUser.ACDState != AcdAvailable {
		t.Fatalf("device agent state missing: %+v", info)
	}
}
