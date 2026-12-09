package esl

import "testing"

func TestNodeManagerCoalescesReconnectNotifications(t *testing.T) {
	manager := NewNodeManager(1)
	manager.enqueueReconnect("fs1")
	manager.enqueueReconnect("fs1")
	manager.enqueueReconnect("fs2")

	manager.reconnectMutex.Lock()
	pending := len(manager.reconnectPending)
	manager.reconnectMutex.Unlock()
	if pending != 2 {
		t.Fatalf("pending reconnect nodes = %d, want 2", pending)
	}
}
