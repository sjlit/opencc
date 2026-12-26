package authz

import (
	"strings"
	"testing"
)

func TestCatalogInvariants(t *testing.T) {
	if err := Validate(); err != nil {
		t.Fatalf("catalog invalid: %v", err)
	}
	if len(Groups()) != 8 {
		t.Fatalf("groups = %d, want 8", len(Groups()))
	}
	seen := map[string]bool{}
	for _, page := range Pages() {
		if page.View != ViewCode(page.Path) {
			t.Fatalf("page %s view = %s, want derived %s", page.Path, page.View, ViewCode(page.Path))
		}
		if seen[page.View] {
			t.Fatalf("duplicate view %s", page.View)
		}
		seen[page.View] = true
	}
	for _, action := range Actions() {
		if len(action.Endpoints) == 0 {
			t.Fatalf("action %s has no endpoints", action.Code)
		}
		if len(action.Pages) == 0 {
			t.Fatalf("action %s is not referenced by any page", action.Code)
		}
		if strings.HasSuffix(action.Code, ".view") {
			t.Fatalf("action %s uses reserved .view suffix", action.Code)
		}
	}
}

func TestSharedMonitorActionsHaveOneCode(t *testing.T) {
	codes := map[string]int{}
	for _, action := range Actions() {
		codes[action.Code]++
	}
	if codes["monitor.listen"] != 1 || codes["monitor.whisper"] != 1 || codes["monitor.barge"] != 1 || codes["monitor.stop"] != 1 {
		t.Fatalf("shared monitor actions must be defined exactly once: %+v", codes)
	}
	for _, code := range []string{"monitor.listen", "monitor.whisper", "monitor.barge", "monitor.stop"} {
		action := findAction(t, code)
		if len(action.Pages) < 2 {
			t.Fatalf("action %s pages = %v, want shared pages", code, action.Pages)
		}
	}
}

func TestResolvePageInheritsLongestParent(t *testing.T) {
	cases := map[string]string{
		"/monitor/call/fs1/call-1":  "/monitor/call",
		"/record/cdr/fs1/cdr-1":     "/record/cdr",
		"/record/queue-attempt":     "/record/queue-attempt",
		"/route/flow/support":       "/route/flow",
		"/monitor/agent/extra/path": "/monitor/agent",
	}
	for path, want := range cases {
		page, ok := ResolvePage(path)
		if !ok || page.Path != want {
			t.Fatalf("ResolvePage(%q) = %q (%v), want %q", path, page.Path, ok, want)
		}
	}
	if _, ok := ResolvePage("/unknown"); ok {
		t.Fatal("unknown path resolved to a page")
	}
}

func TestNormalizeGrantedAddsPageView(t *testing.T) {
	got, err := NormalizeGranted([]string{"monitor.listen"})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got, ",")
	// A shared action adds all of its entry page views when none is present.
	for _, want := range []string{"monitor.listen", "monitor.agent.view", "monitor.call.view"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("normalized %v missing %s", got, want)
		}
	}

	got, err = NormalizeGranted([]string{"monitor.listen", "monitor.agent.view"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(got, ","), "monitor.call.view") {
		t.Fatalf("explicit single entry view was overwritten: %v", got)
	}

	if _, err := NormalizeGranted([]string{"not.a.permission"}); err == nil {
		t.Fatal("unknown permission accepted")
	}
}

func TestExpandBootstrapWildcard(t *testing.T) {
	got, err := ExpandBootstrapPermissions([]string{"*"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < len(Pages())+len(Actions()) {
		t.Fatalf("wildcard expansion too small: %d", len(got))
	}
}

func findAction(t *testing.T, code string) Action {
	t.Helper()
	for _, action := range Actions() {
		if action.Code == code {
			return action
		}
	}
	t.Fatalf("action %s not found", code)
	return Action{}
}
