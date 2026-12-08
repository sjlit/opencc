package esl

import "testing"

// FreeSWITCH treats the tokens after CUSTOM as custom-event subclass filters.
// HEARTBEAT must therefore come before CUSTOM, and the sofia custom events
// must come after it.
func TestDefaultSubscriptionOrder(t *testing.T) {
	index := make(map[string]int, len(defaultSubscriptions))
	for i, name := range defaultSubscriptions {
		index[name] = i
	}
	custom, ok := index["CUSTOM"]
	if !ok {
		t.Fatal("CUSTOM is not subscribed")
	}
	if heartbeat, ok := index["HEARTBEAT"]; !ok || heartbeat > custom {
		t.Fatalf("HEARTBEAT must be before CUSTOM: heartbeat=%d custom=%d", heartbeat, custom)
	}
	for _, name := range []string{"sofia::register", "sofia::unregister", "sofia::expire"} {
		position, ok := index[name]
		if !ok || position < custom {
			t.Fatalf("%s must follow CUSTOM: position=%d custom=%d", name, position, custom)
		}
	}
}
