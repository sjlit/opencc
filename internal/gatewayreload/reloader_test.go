package gatewayreload

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	"github.com/sjlit/opencc/internal/routing"
)

func TestGatewayReloaderTracksDesiredGeneration(t *testing.T) {
	r := NewGatewayReloader(nil, nil)
	r.SetDesired(2, []routing.Trunk{{Profile: "default", GatewayName: "gw-a", Name: "a"}})

	status := r.Status()
	if status.DesiredGeneration != 2 || !status.Pending {
		t.Fatalf("unexpected status after SetDesired: %+v", status)
	}

	r.Close()
	r.SetDesired(3, []routing.Trunk{{Profile: "default", GatewayName: "gw-b", Name: "b"}})
	status = r.Status()
	if status.DesiredGeneration != 2 {
		t.Fatalf("SetDesired after Close changed generation: %+v", status)
	}
}

func TestParseGatewayStatus(t *testing.T) {
	output := `    Profile::Gateway-Name	                        Data    	State	Ping Time	IB Calls(F/T)	OB Calls(F/T)
=================================================================================================
default::cc_test.local_sim-carrier	sip:carrier-test@192.168.9.199:5060	FAIL_WAIT	  0.00	0/0	0/1 (retry: NEVER)
     default::43136100186	  sip:FreeSWITCH@10.0.12.12:5060	NOREG	  0.00	0/0	0/0
          default::666666	sip:FreeSWITCH@192.168.10.150:5060	NOREG	  0.00	0/0	0/0
=================================================================================================
3 gateways: Inbound(Failed/Total): 0/0,Outbound(Failed/Total):0/1`
	got := parseGatewayStatus(output)
	for _, key := range []gatewayKey{
		{profile: "default", gateway: "cc_test.local_sim-carrier"},
		{profile: "default", gateway: "43136100186"},
		{profile: "default", gateway: "666666"},
	} {
		if _, ok := got[key]; !ok {
			t.Fatalf("missing gateway %+v in %+v", key, got)
		}
	}
	if len(got) != 3 {
		t.Fatalf("parsed gateways = %+v, want 3", got)
	}
}

func TestGatewayReloaderAppliesDiffAndCleansStaleGateways(t *testing.T) {
	oldDebounce, oldInitial, oldMax, oldPending := gatewayDebounceDelay, gatewayRetryInitial, gatewayRetryMax, gatewayPendingRetry
	gatewayDebounceDelay = 10 * time.Millisecond
	gatewayRetryInitial = 10 * time.Millisecond
	gatewayRetryMax = 50 * time.Millisecond
	gatewayPendingRetry = 10 * time.Millisecond
	t.Cleanup(func() {
		gatewayDebounceDelay, gatewayRetryInitial, gatewayRetryMax, gatewayPendingRetry = oldDebounce, oldInitial, oldMax, oldPending
	})

	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	var (
		mu       sync.Mutex
		commands []string
		gateways = "default::old_gw sip:old@192.0.2.1 NOREG 0 0/0 0/0\n"
	)
	server.APIHandler = func(command string) (string, error) {
		mu.Lock()
		commands = append(commands, command)
		output := gateways
		mu.Unlock()
		if command == "sofia status gateway" {
			return output, nil
		}
		return "+OK", nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: logger,
	})
	nodes := esl.NewNodeManager(16, client)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nodes.Close)
	deadline := time.Now().Add(time.Second)
	for !client.Connected() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !client.Connected() {
		t.Fatal("fake ESL node did not connect")
	}

	reloader := NewGatewayReloader(nodes, logger)
	reloader.SetReadyCheck(func(string) bool { return true })
	done := make(chan struct{})
	go func() {
		reloader.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	reloader.SetDesired(1, []routing.Trunk{{
		Profile: "default", GatewayName: "new_gw", Name: "new",
		TrunkMode: routing.TrunkModePeer, Proxy: "192.0.2.2:5060", Enabled: true,
	}})
	waitForTest(t, 2*time.Second, func() bool {
		status := reloader.Status()
		return status.AppliedGeneration == 1 && !status.Pending
	})
	status := reloader.Status()
	if status.LastAttemptAt.IsZero() {
		t.Fatal("last_attempt_at was not recorded on successful reconcile")
	}

	mu.Lock()
	got := append([]string(nil), commands...)
	gateways = "default::new_gw sip:new@192.0.2.2 NOREG 0 0/0 0/0\n"
	mu.Unlock()
	want := map[string]bool{
		"reloadxml":                           false,
		"sofia profile default killgw old_gw": false,
		"sofia profile default rescan":        false,
	}
	for _, command := range got {
		if _, ok := want[command]; ok {
			want[command] = true
		}
	}
	for command, seen := range want {
		if !seen {
			t.Fatalf("missing command %q in %v", command, got)
		}
	}

	reloader.SetDesired(2, nil)
	waitForTest(t, 2*time.Second, func() bool {
		status := reloader.Status()
		return status.AppliedGeneration == 2 && !status.Pending
	})
	mu.Lock()
	got = append([]string(nil), commands...)
	mu.Unlock()
	foundKill := false
	for _, command := range got {
		if command == "sofia profile default killgw new_gw" {
			foundKill = true
			break
		}
	}
	if !foundKill {
		t.Fatalf("removing gateway did not kill new_gw: %v", got)
	}
}

func waitForTest(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}
