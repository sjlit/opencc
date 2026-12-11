package ivr

import (
	"errors"
	"strings"
	"testing"
)

func flowWithFallback(nodes ...Node) *Flow {
	all := append([]Node{}, nodes...)
	all = append(all, Node{ID: "fallback", Runnable: "hangup"})
	return &Flow{ID: "test", Start: "start", Fallback: "fallback", Nodes: all}
}

func findIssue(issues []Issue, nodeID, code string) bool {
	for _, issue := range issues {
		if issue.NodeID == nodeID && issue.Code == code {
			return true
		}
	}
	return false
}

func TestDefaultFlowLint(t *testing.T) {
	flow := DefaultFlow()
	if err := flow.Validate(); err != nil {
		t.Fatal(err)
	}
	result := flow.Lint()
	if !result.Valid() {
		t.Fatalf("default flow lint errors: %+v", result.Errors)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("default flow lint warnings: %+v", result.Warnings)
	}
}

func TestFlowValidateRejectsMissingSound(t *testing.T) {
	flow := &Flow{Start: "start", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "play"}}},
		{ID: "play", Runnable: "playback", Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}}},
		{ID: "hangup", Runnable: "hangup"},
	}}
	err := flow.Validate()
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v, want ValidationError", err)
	}
	if !findIssue(validationErr.Issues, "play", "MISSING_SOUND") {
		t.Fatalf("issues = %+v, want MISSING_SOUND", validationErr.Issues)
	}
}

func TestFlowValidateRejectsInvalidDigitArguments(t *testing.T) {
	flow := &Flow{Start: "start", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "menu"}}},
		{ID: "menu", Runnable: "menu", Arguments: map[string]any{
			"sound":          "spec/welcome.wav",
			"min":            40,
			"max":            1,
			"store_variable": "bad-name",
			"regexp":         "(",
			"terminator":     "abc",
		}, Transitions: []Transition{{Result: ResultError, Next: "hangup"}}},
		{ID: "hangup", Runnable: "hangup"},
	}}
	err := flow.Validate()
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v, want ValidationError", err)
	}
	for _, code := range []string{
		"INVALID_MIN", "INVALID_STORE_VARIABLE", "INVALID_REGEXP", "INVALID_TERMINATOR",
	} {
		if !findIssue(validationErr.Issues, "menu", code) {
			t.Errorf("issues = %+v, want %s", validationErr.Issues, code)
		}
	}
}

func TestFlowValidateAcceptsJSONNumbersAndNumericStrings(t *testing.T) {
	flow := flowWithFallback(
		Node{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "menu"}}},
		Node{ID: "menu", Runnable: "menu", Arguments: map[string]any{
			"sound":         "spec/welcome.wav",
			"min":           float64(1),
			"max":           "2",
			"tries":         float64(2),
			"timeout_ms":    "5000",
			"regexp":        "[12]",
			"terminator":    "#",
			"invalid_sound": "silence_stream://250",
		}, Transitions: []Transition{{Result: ResultError, Next: "fallback"}}},
	)
	if err := flow.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestFlowValidateRejectsMissingFallbackNode(t *testing.T) {
	flow := &Flow{Start: "start", Fallback: "missing", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}}},
		{ID: "hangup", Runnable: "hangup"},
	}}
	err := flow.Validate()
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v, want ValidationError", err)
	}
	if !findIssue(validationErr.Issues, "", "MISSING_FALLBACK_NODE") {
		t.Fatalf("issues = %+v, want MISSING_FALLBACK_NODE", validationErr.Issues)
	}
}

func TestFlowValidateRejectsDuplicateTransitionResult(t *testing.T) {
	flow := &Flow{Start: "start", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{
			{Result: ResultSuccess, Next: "hangup"},
			{Result: ResultSuccess, Next: "other"},
		}},
		{ID: "hangup", Runnable: "hangup"},
		{ID: "other", Runnable: "hangup"},
	}}
	err := flow.Validate()
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v, want ValidationError", err)
	}
	if !findIssue(validationErr.Issues, "start", "DUPLICATE_TRANSITION_RESULT") {
		t.Fatalf("issues = %+v, want DUPLICATE_TRANSITION_RESULT", validationErr.Issues)
	}
}

func TestFlowValidateRejectsInvalidTransferTarget(t *testing.T) {
	flow := flowWithFallback(
		Node{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "transfer"}}},
		Node{ID: "transfer", Runnable: "transfer", Arguments: map[string]any{
			"target":        "1001 1002",
			"transfer_mode": "device",
		}, Transitions: []Transition{{Result: ResultError, Next: "fallback"}}},
	)
	err := flow.Validate()
	if err == nil {
		t.Fatal("expected invalid transfer target")
	}
}

func TestFlowLintRequiresErrorHandling(t *testing.T) {
	flow := &Flow{Start: "start", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "play"}}},
		{ID: "play", Runnable: "playback", Arguments: map[string]any{"sound": "spec/welcome.wav"},
			Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}}},
		{ID: "hangup", Runnable: "hangup"},
	}}
	result := flow.Lint()
	if result.Valid() {
		t.Fatal("lint should reject a failing node without @error or fallback")
	}
	if !findIssue(result.Errors, "play", "NO_ERROR_EDGE") {
		t.Fatalf("errors = %+v, want NO_ERROR_EDGE", result.Errors)
	}
	if !findIssue(result.Warnings, "", "NO_FALLBACK") {
		t.Fatalf("warnings = %+v, want NO_FALLBACK", result.Warnings)
	}
}

func TestFlowLintAcceptsFallbackInsteadOfErrorEdge(t *testing.T) {
	flow := flowWithFallback(
		Node{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "play"}}},
		Node{ID: "play", Runnable: "playback", Arguments: map[string]any{"sound": "spec/welcome.wav"},
			Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}}},
		Node{ID: "hangup", Runnable: "hangup"},
	)
	result := flow.Lint()
	if !result.Valid() {
		t.Fatalf("lint errors = %+v", result.Errors)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("lint warnings = %+v", result.Warnings)
	}
}

func TestFlowLintUnreachableNode(t *testing.T) {
	flow := flowWithFallback(
		Node{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}}},
		Node{ID: "hangup", Runnable: "hangup"},
		Node{ID: "orphan", Runnable: "hangup"},
	)
	result := flow.Lint()
	if !findIssue(result.Errors, "orphan", "UNREACHABLE_NODE") {
		t.Fatalf("errors = %+v, want UNREACHABLE_NODE", result.Errors)
	}
}

func TestFlowLintConditionWithoutComparison(t *testing.T) {
	flow := flowWithFallback(
		Node{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "check"}}},
		Node{ID: "check", Runnable: "condition", Arguments: map[string]any{"variable": "vip"},
			Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}}},
		Node{ID: "hangup", Runnable: "hangup"},
	)
	result := flow.Lint()
	if !findIssue(result.Errors, "check", "CONDITION_NO_COMPARISON") {
		t.Fatalf("errors = %+v, want CONDITION_NO_COMPARISON", result.Errors)
	}
}

func TestFlowLintWarnsUnknownArgumentAndLongSleep(t *testing.T) {
	flow := flowWithFallback(
		Node{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "sleep"}}},
		Node{ID: "sleep", Runnable: "sleep", Arguments: map[string]any{"seconds": 600, "typo": true},
			Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}}},
		Node{ID: "hangup", Runnable: "hangup"},
	)
	result := flow.Lint()
	if !result.Valid() {
		t.Fatalf("lint errors = %+v", result.Errors)
	}
	if !findIssue(result.Warnings, "sleep", "SLEEP_TOO_LONG") {
		t.Fatalf("warnings = %+v, want SLEEP_TOO_LONG", result.Warnings)
	}
	if !findIssue(result.Warnings, "sleep", "UNKNOWN_ARGUMENT") {
		t.Fatalf("warnings = %+v, want UNKNOWN_ARGUMENT", result.Warnings)
	}
}

func TestFlowValidateRejectsLongNodeMetadata(t *testing.T) {
	longID := strings.Repeat("n", 65)
	longTitle := strings.Repeat("t", 129)
	flow := flowWithFallback(
		Node{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: longID}}},
		Node{ID: longID, Title: longTitle, Runnable: "hangup"},
	)
	err := flow.Validate()
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v, want ValidationError", err)
	}
	if !findIssue(validationErr.Issues, longID, "NODE_TITLE_TOO_LONG") {
		t.Fatalf("issues = %+v, want NODE_TITLE_TOO_LONG", validationErr.Issues)
	}
	if !findIssue(validationErr.Issues, longID, "INVALID_NODE_ID") {
		t.Fatalf("issues = %+v, want INVALID_NODE_ID", validationErr.Issues)
	}
}

func TestFlowValidateRejectsUnsafeESLArguments(t *testing.T) {
	flow := flowWithFallback(
		Node{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "play"}}},
		Node{ID: "play", Runnable: "playback", Arguments: map[string]any{
			"sound": `spec/welcome.wav" extra`,
		}, Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}, {Result: ResultError, Next: "fallback"}}},
		Node{ID: "hangup", Runnable: "hangup"},
	)
	err := flow.Validate()
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v, want ValidationError", err)
	}
	if !findIssue(validationErr.Issues, "play", "INVALID_SOUND") {
		t.Fatalf("issues = %+v, want INVALID_SOUND", validationErr.Issues)
	}
}

func TestFlowValidateRejectsDigitRange(t *testing.T) {
	flow := flowWithFallback(
		Node{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "menu"}}},
		Node{ID: "menu", Runnable: "menu", Arguments: map[string]any{
			"sound": "spec/welcome.wav", "min": 2, "max": 1,
		}, Transitions: []Transition{{Result: "1", Next: "hangup"}, {Result: ResultError, Next: "fallback"}}},
		Node{ID: "hangup", Runnable: "hangup"},
	)
	err := flow.Validate()
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v, want ValidationError", err)
	}
	if !findIssue(validationErr.Issues, "menu", "INVALID_DIGIT_RANGE") {
		t.Fatalf("issues = %+v, want INVALID_DIGIT_RANGE", validationErr.Issues)
	}
}

func TestFlowValidateRejectsWhitespaceTransitionResult(t *testing.T) {
	flow := &Flow{Start: "start", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{{Result: " @success", Next: "hangup"}}},
		{ID: "hangup", Runnable: "hangup"},
	}}
	err := flow.Validate()
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v, want ValidationError", err)
	}
	if !findIssue(validationErr.Issues, "start", "INVALID_TRANSITION_RESULT") {
		t.Fatalf("issues = %+v, want INVALID_TRANSITION_RESULT", validationErr.Issues)
	}
}

func TestFlowLintConditionRequiresErrorEdge(t *testing.T) {
	flow := &Flow{Start: "start", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "check"}}},
		{ID: "check", Runnable: "condition", Arguments: map[string]any{"variable": "vip", "equals": "1"},
			Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}}},
		{ID: "hangup", Runnable: "hangup"},
	}}
	result := flow.Lint()
	if !findIssue(result.Errors, "check", "NO_ERROR_EDGE") {
		t.Fatalf("errors = %+v, want NO_ERROR_EDGE", result.Errors)
	}
}

func TestFlowLintMissingSuccessEdge(t *testing.T) {
	flow := &Flow{Start: "start", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultError, Next: "hangup"}}},
		{ID: "hangup", Runnable: "hangup"},
	}}
	result := flow.Lint()
	if !findIssue(result.Warnings, "start", "MISSING_SUCCESS_EDGE") {
		t.Fatalf("warnings = %+v, want MISSING_SUCCESS_EDGE", result.Warnings)
	}
}

func TestFlowLintMissingInputEdge(t *testing.T) {
	flow := &Flow{Start: "start", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "menu"}}},
		{ID: "menu", Runnable: "menu", Arguments: map[string]any{"sound": "spec/welcome.wav"},
			Transitions: []Transition{{Result: ResultError, Next: "hangup"}}},
		{ID: "hangup", Runnable: "hangup"},
	}}
	result := flow.Lint()
	if !findIssue(result.Errors, "menu", "MISSING_INPUT_EDGE") {
		t.Fatalf("errors = %+v, want MISSING_INPUT_EDGE", result.Errors)
	}
}
