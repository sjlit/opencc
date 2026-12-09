package telephony

import "testing"

func TestExtensionInfoContainsAgentState(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	if _, err := mgr.Devices().Login(testDomain, "1001"); err != nil {
		t.Fatal(err)
	}
	svc := NewService(mgr, nil, testLogger())
	info, err := svc.Extension(ctx, testDomain, "1001")
	if err != nil {
		t.Fatal(err)
	}
	if info.Agent == nil || info.Agent.State != AgentAvailable {
		t.Fatalf("extension agent state missing: %+v", info)
	}
}
