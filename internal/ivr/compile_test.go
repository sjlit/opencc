package ivr

import (
	"encoding/json"
	"fmt"
	"github.com/sjlit/opencc/internal/flow"
	"strconv"
	"strings"
	"testing"
)

// compileDef compiles a JSON definition.
func compileDef(t *testing.T, definition string) (*Flow, LintResult) {
	t.Helper()
	var def FlowDef
	if err := json.Unmarshal([]byte(definition), &def); err != nil {
		t.Fatalf("decode definition: %v", err)
	}
	return Compile(&def)
}

// codes lists the issues as "NODE:CODE", sorted the way Compile sorts them.
func codes(issues []Issue) string {
	parts := make([]string, 0, len(issues))
	for _, issue := range issues {
		parts = append(parts, issue.NodeID+":"+issue.Code)
	}
	return strings.Join(parts, " ")
}

func hasCode(issues []Issue, code string) bool {
	for _, issue := range issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

const supportFlow = `{
  "id":"support","name":"support","start":"play","fallback":"hangup",
  "nodes":[
    {"id":"play","runnable":"playback","arguments":{"sound":"spec/welcome.wav"},
     "transitions":[{"result":"@success","next":"hangup"},{"result":"@error","next":"hangup"}]},
    {"id":"hangup","runnable":"hangup"}
  ]
}`

func TestDefaultFlowCompiles(t *testing.T) {
	flow, lint := Compile(flow.DefaultFlow())
	if flow == nil || len(lint.Errors) > 0 || len(lint.Warnings) > 0 {
		t.Fatalf("default flow: flow=%v errors=%v warnings=%v", flow, lint.Errors, lint.Warnings)
	}
	if flow.Start() == nil || flow.Start().ID != "welcome" {
		t.Fatalf("start = %+v, want welcome", flow.Start())
	}
	menu := flow.Node("menu")
	if next, ok := flow.Next(menu, "1"); !ok || next.ID != "pressed" {
		t.Fatalf("menu result 1 -> %+v, ok=%v", next, ok)
	}
	if next, ok := flow.Next(menu, ResultTimeout); !ok || next.ID != "hangup" {
		t.Fatalf("menu timeout -> %+v, ok=%v", next, ok)
	}
	if next, ok := flow.Next(menu, ResultInvalid); !ok || next.ID != "hangup" {
		t.Fatalf("menu invalid input -> %+v, ok=%v", next, ok)
	}
	if _, ok := flow.Next(flow.Node("hangup"), ResultSuccess); ok {
		t.Fatal("hangup must route nowhere")
	}
}

func TestCompileCleanFlow(t *testing.T) {
	flow, lint := compileDef(t, supportFlow)
	if flow == nil || len(lint.Errors) > 0 || len(lint.Warnings) > 0 {
		t.Fatalf("flow=%v errors=%v warnings=%v", flow, lint.Warnings, lint.Errors)
	}
	if flow.ID != "support" || len(flow.Nodes()) != 2 || flow.Node("hangup") == nil {
		t.Fatalf("unexpected compiled flow: %+v", flow)
	}
	if lint.Errors == nil || lint.Warnings == nil {
		t.Fatal("issue lists must be empty slices, not nil, so they encode as []")
	}
}

func TestCompileOwnsItsDefinition(t *testing.T) {
	var def FlowDef
	if err := json.Unmarshal([]byte(supportFlow), &def); err != nil {
		t.Fatal(err)
	}
	flow, _ := Compile(&def)
	const originalArguments = `{"sound":"spec/welcome.wav"}`
	def.Nodes[0].ID = "renamed"
	def.Nodes[0].Arguments[0] = 'x'
	def.Nodes[0].Transitions[0].Next = "renamed"
	if flow.Node("play") == nil || flow.Start().ID != "play" {
		t.Fatal("compiled flow must not alias the caller's definition")
	}
	if got := string(flow.Start().Arguments); got != originalArguments {
		t.Fatalf("arguments = %q, want %q", got, originalArguments)
	}
	if next, ok := flow.Next(flow.Start(), ResultSuccess); !ok || next.ID != "hangup" {
		t.Fatalf("transition = %q -> %+v, ok=%v; the caller's mutation leaked", ResultSuccess, next, ok)
	}
}

func TestCompileNilDefinition(t *testing.T) {
	flow, lint := Compile(nil)
	if flow != nil {
		t.Fatalf("a nil definition compiled a flow: %+v", flow)
	}
	if !hasCode(lint.Errors, "NO_NODES") {
		t.Fatalf("errors = %s, want NO_NODES", codes(lint.Errors))
	}
}

func TestCompileFlowLevelErrors(t *testing.T) {
	cases := []struct {
		name string
		def  string
		code string
	}{
		{"no nodes", `{"id":"x","name":"x","start":"a","nodes":[]}`, "NO_NODES"},
		{"no start", `{"id":"x","name":"x","nodes":[{"id":"a","runnable":"hangup"}]}`, "MISSING_START"},
		{"missing start node", `{"id":"x","name":"x","start":"nope","nodes":[{"id":"a","runnable":"hangup"}]}`, "MISSING_START_NODE"},
		{"missing fallback node", `{"id":"x","name":"x","start":"a","fallback":"nope","nodes":[{"id":"a","runnable":"hangup"}]}`, "MISSING_FALLBACK_NODE"},
		{"missing node id", `{"id":"x","name":"x","start":"a","nodes":[{"runnable":"hangup"}]}`, "MISSING_NODE_ID"},
		{"invalid node id", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a b","runnable":"hangup"}]}`, "INVALID_NODE_ID"},
		{"duplicate node id", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"hangup"},{"id":"a","runnable":"hangup"}]}`, "DUPLICATE_NODE_ID"},
		{"long title", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","title":"` + strings.Repeat("t", 129) + `","runnable":"hangup"}]}`, "NODE_TITLE_TOO_LONG"},
		{"missing runnable", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a"}]}`, "MISSING_RUNNABLE"},
		{"unknown runnable", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"menu"}]}`, "UNKNOWN_RUNNABLE"},
		{"start runnable is gone", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"start"}]}`, "UNKNOWN_RUNNABLE"},
		{"too many nodes", `{"id":"x","name":"x","start":"n0","nodes":[` + hangupNodes(MaxFlowNodes+1) + `]}`, "TOO_MANY_NODES"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow, lint := compileDef(t, tc.def)
			if flow != nil {
				t.Fatalf("flow compiled despite %s", tc.code)
			}
			if !hasCode(lint.Errors, tc.code) {
				t.Fatalf("errors = %s, want %s", codes(lint.Errors), tc.code)
			}
		})
	}
}

func hangupNodes(count int) string {
	parts := make([]string, 0, count)
	for i := range count {
		parts = append(parts, `{"id":"n`+strconv.Itoa(i)+`","runnable":"hangup"}`)
	}
	return strings.Join(parts, ",")
}

func TestCompileArgumentErrors(t *testing.T) {
	cases := []struct {
		name string
		args string
		code string
	}{
		{"missing sound", `{}`, "MISSING_SOUND"},
		{"blank sound", `{"sound":"  "}`, "MISSING_SOUND"},
		{"sound with space", `{"sound":"spec/welcome.wav extra"}`, "INVALID_SOUND"},
		{"sound with quote", `{"sound":"spec/we\"lcome.wav"}`, "INVALID_SOUND"},
		{"sound is a number", `{"sound":5}`, "INVALID_SOUND"},
		{"unknown argument", `{"sound":"spec/a.wav","soudn":"spec/b.wav"}`, "UNKNOWN_ARGUMENT"},
		{"timeout out of range", `{"sound":"spec/a.wav","timeout_seconds":301}`, "INVALID_TIMEOUT_SECONDS"},
		{"timeout is not an integer", `{"sound":"spec/a.wav","timeout_seconds":"60"}`, "INVALID_TIMEOUT_SECONDS"},
		{"arguments not an object", `["spec/a.wav"]`, "INVALID_ARGUMENTS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := `{"id":"x","name":"x","start":"a","fallback":"hangup","nodes":[
				{"id":"a","runnable":"playback","arguments":` + tc.args + `,"transitions":[{"result":"@success","next":"hangup"}]},
				{"id":"hangup","runnable":"hangup"}]}`
			flow, lint := compileDef(t, def)
			if flow != nil {
				t.Fatalf("flow compiled despite %s", tc.code)
			}
			if !hasCode(lint.Errors, tc.code) {
				t.Fatalf("errors = %s, want %s", codes(lint.Errors), tc.code)
			}
		})
	}
}

func TestCompileInputArgumentErrors(t *testing.T) {
	cases := []struct {
		name string
		args string
		code string
	}{
		{"min above max", `{"min":2,"max":1}`, "INVALID_DIGIT_RANGE"},
		{"min zero", `{"min":0}`, "INVALID_MIN"},
		{"tries too many", `{"tries":11}`, "INVALID_TRIES"},
		{"timeout too short", `{"timeout_ms":999}`, "INVALID_TIMEOUT_MS"},
		{"digit timeout too long", `{"digit_timeout_ms":60001}`, "INVALID_DIGIT_TIMEOUT_MS"},
		{"bad terminator", `{"terminator":"abc"}`, "INVALID_TERMINATOR"},
		{"bad regexp", `{"regexp":"("}`, "INVALID_REGEXP"},
		{"regexp with space", `{"regexp":"1 2"}`, "INVALID_REGEXP"},
		{"bad variable", `{"store_variable":"bad-name"}`, "INVALID_STORE_VARIABLE"},
		{"transfer_on_failure is gone", `{"transfer_on_failure":"1001"}`, "UNKNOWN_ARGUMENT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := `{"id":"x","name":"x","start":"a","fallback":"hangup","nodes":[
				{"id":"a","runnable":"input","arguments":{"sound":"spec/a.wav",` + strings.TrimSuffix(strings.TrimPrefix(tc.args, "{"), "}") + `},
				 "transitions":[{"result":"@success","next":"hangup"}]},
				{"id":"hangup","runnable":"hangup"}]}`
			flow, lint := compileDef(t, def)
			if flow != nil {
				t.Fatalf("flow compiled despite %s", tc.code)
			}
			if !hasCode(lint.Errors, tc.code) {
				t.Fatalf("errors = %s, want %s", codes(lint.Errors), tc.code)
			}
		})
	}
}

func TestCompileTransitionErrors(t *testing.T) {
	cases := []struct {
		name string
		def  string
		code string
	}{
		{"empty result", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			"transitions":[{"result":"","next":"a"}]}]}`, "EMPTY_TRANSITION_RESULT"},
		{"padded result", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			"transitions":[{"result":" @success","next":"a"}]}]}`, "INVALID_TRANSITION_RESULT"},
		{"duplicate result", `{"id":"x","name":"x","start":"a","fallback":"hangup","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			"transitions":[{"result":"@success","next":"a"},{"result":"@success","next":"hangup"}]},{"id":"hangup","runnable":"hangup"}]}`, "DUPLICATE_TRANSITION_RESULT"},
		{"missing target", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			"transitions":[{"result":"@success","next":"nope"}]}]}`, "MISSING_TRANSITION_TARGET"},
		{"target of undecodable node", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{},
			"transitions":[{"result":"@success","next":"nope"}]}]}`, "MISSING_TRANSITION_TARGET"},
		{"return has transitions", `{"id":"x","name":"x","start":"ret","nodes":[{"id":"ret","runnable":"return",
			"transitions":[{"result":"@success","next":"bye"}]},{"id":"bye","runnable":"hangup"}]}`, "RETURN_HAS_TRANSITIONS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow, lint := compileDef(t, tc.def)
			if flow != nil {
				t.Fatalf("flow compiled despite %s", tc.code)
			}
			if !hasCode(lint.Errors, tc.code) {
				t.Fatalf("errors = %s, want %s", codes(lint.Errors), tc.code)
			}
		})
	}
}

func TestCompileImpossibleTransition(t *testing.T) {
	cases := []struct {
		name string
		def  string
	}{
		{"queue unknown result", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"queue","arguments":{"queue_name":"q"},
			"transitions":[{"result":"@connected","next":"b"},{"result":"@error","next":"b"}]},{"id":"b","runnable":"hangup"}]}`},
		{"playback overflow", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			"transitions":[{"result":"@overflow","next":"b"},{"result":"@error","next":"b"},{"result":"@success","next":"b"}]},{"id":"b","runnable":"hangup"}]}`},
		{"digit on playback", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			"transitions":[{"result":"1","next":"b"},{"result":"@error","next":"b"},{"result":"@success","next":"b"}]},{"id":"b","runnable":"hangup"}]}`},
		{"error on sleep", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"sleep","arguments":{"seconds":1},
			"transitions":[{"result":"@error","next":"a"},{"result":"@success","next":"a"}]}]}`},
		{"error on condition", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"condition","arguments":{"variable":"call.caller_number","empty":true},
			"transitions":[{"result":"@error","next":"a"},{"result":"@true","next":"a"},{"result":"@false","next":"a"}]}]}`},
		{"digit outside regexp", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"input","arguments":{"sound":"spec/a.wav","regexp":"[12]"},
			"transitions":[{"result":"3","next":"a"}]}]}`},
		{"digit longer than max", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"input","arguments":{"sound":"spec/a.wav","min":1,"max":1},
			"transitions":[{"result":"12","next":"a"}]}]}`},
		{"digit shorter than min", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"input","arguments":{"sound":"spec/a.wav","min":4,"max":4},
			"transitions":[{"result":"12","next":"a"}]}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow, lint := compileDef(t, tc.def)
			if flow != nil {
				t.Fatalf("flow compiled: errors = %s", codes(lint.Errors))
			}
			if !hasCode(lint.Errors, "IMPOSSIBLE_TRANSITION") {
				t.Fatalf("errors = %s, want IMPOSSIBLE_TRANSITION", codes(lint.Errors))
			}
		})
	}
}

func TestCompileOutcomeCoverage(t *testing.T) {
	cases := []struct {
		name string
		def  string
		code string
	}{
		{"no error handling", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			"transitions":[{"result":"@success","next":"b"}]},{"id":"b","runnable":"hangup"}]}`, "NO_ERROR_EDGE"},
		{"no success edge", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			"transitions":[{"result":"@error","next":"b"}]},{"id":"b","runnable":"hangup"}]}`, "MISSING_SUCCESS_EDGE"},
		{"no false edge", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"condition","arguments":{"variable":"call.caller_number","empty":true},
			"transitions":[{"result":"@true","next":"a"}]}]}`, "MISSING_FALSE_EDGE"},
		{"no true edge", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"condition","arguments":{"variable":"call.caller_number","empty":true},
			"transitions":[{"result":"@false","next":"a"}]}]}`, "MISSING_TRUE_EDGE"},
		{"input routes nothing", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"input","arguments":{"sound":"spec/a.wav"},
			"transitions":[{"result":"@error","next":"a"}]}]}`, "MISSING_INPUT_EDGE"},
		{"queue dtmf digit has no edge", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"queue","arguments":{"queue_name":"q","dtmf":true},
			"transitions":[{"result":"@error","next":"b"}]},{"id":"b","runnable":"hangup"}]}`, "MISSING_DIGIT_EDGE"},
		{"unreachable node", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"hangup"},{"id":"b","runnable":"hangup"}]}`, "UNREACHABLE_NODE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow, lint := compileDef(t, tc.def)
			if flow != nil {
				t.Fatalf("flow compiled despite %s", tc.code)
			}
			if !hasCode(lint.Errors, tc.code) {
				t.Fatalf("errors = %s, want %s", codes(lint.Errors), tc.code)
			}
		})
	}
}

func TestCompileFallbackCoversMissingEdges(t *testing.T) {
	def := `{"id":"x","name":"x","start":"a","fallback":"hangup","nodes":[
		{"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},"transitions":[{"result":"@success","next":"b"}]},
		{"id":"b","runnable":"condition","arguments":{"variable":"call.caller_number","empty":true},
		 "transitions":[{"result":"@true","next":"c"}]},
		{"id":"c","runnable":"input","arguments":{"sound":"spec/a.wav"},"transitions":[{"result":"1","next":"hangup"}]},
		{"id":"hangup","runnable":"hangup"}]}`
	flow, lint := compileDef(t, def)
	if flow == nil || len(lint.Errors) > 0 {
		t.Fatalf("flow=%v errors=%s", flow, codes(lint.Errors))
	}
	if len(lint.Warnings) > 0 {
		t.Fatalf("warnings = %s", codes(lint.Warnings))
	}
}

func TestCompileFallbackNodeChecks(t *testing.T) {
	cases := []struct {
		name string
		def  string
		code string
	}{
		{"fallback without exit", `{"id":"x","name":"x","start":"a","fallback":"fb","nodes":[
			{"id":"a","runnable":"hangup"},
			{"id":"fb","runnable":"playback","arguments":{"sound":"spec/a.wav"}}]}`, "FALLBACK_NO_EXIT"},
		{"fallback can fail", `{"id":"x","name":"x","start":"a","fallback":"fb","nodes":[
			{"id":"a","runnable":"hangup"},
			{"id":"fb","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			 "transitions":[{"result":"@success","next":"a"}]}]}`, "FALLBACK_NO_ERROR_EDGE"},
		{"fallback with a timeout edge only", `{"id":"x","name":"x","start":"a","fallback":"fb","nodes":[
			{"id":"a","runnable":"hangup"},
			{"id":"fb","runnable":"playback","arguments":{"sound":"spec/a.wav"},
			 "transitions":[{"result":"@success","next":"a"},{"result":"@timeout","next":"a"}]}]}`, "FALLBACK_NO_ERROR_EDGE"},
		{"fallback input without success", `{"id":"x","name":"x","start":"a","fallback":"fb","nodes":[
			{"id":"a","runnable":"hangup"},
			{"id":"fb","runnable":"input","arguments":{"sound":"spec/a.wav"},
			 "transitions":[{"result":"1","next":"a"},{"result":"@error","next":"a"}]}]}`, "FALLBACK_NO_EXIT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow, lint := compileDef(t, tc.def)
			if flow != nil {
				t.Fatalf("flow compiled despite %s", tc.code)
			}
			if !hasCode(lint.Errors, tc.code) {
				t.Fatalf("errors = %s, want %s", codes(lint.Errors), tc.code)
			}
		})
	}
}

func TestCompileUnknownVariable(t *testing.T) {
	cases := []struct {
		name string
		def  string
	}{
		{"template in sound", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/${nope}.wav"},
			"transitions":[{"result":"@error","next":"a"}]}]}`},
		{"condition reference", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"condition","arguments":{"variable":"nope","empty":true},
			"transitions":[{"result":"@true","next":"a"},{"result":"@false","next":"a"}]}]}`},
		{"unknown call attribute", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"condition","arguments":{"variable":"call.nope","empty":true},
			"transitions":[{"result":"@true","next":"a"},{"result":"@false","next":"a"}]}]}`},
		{"malformed template", `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"playback","arguments":{"sound":"spec/${caller_number}.wav"},
			"transitions":[{"result":"@error","next":"a"}]}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow, lint := compileDef(t, tc.def)
			if flow != nil || !hasCode(lint.Errors, "UNKNOWN_VARIABLE") {
				t.Fatalf("flow=%v errors = %s, want UNKNOWN_VARIABLE", flow, codes(lint.Errors))
			}
		})
	}
}

func TestCompileVariablesResolve(t *testing.T) {
	def := `{"id":"x","name":"x","start":"a","nodes":[
		{"id":"a","runnable":"input","arguments":{"sound":"spec/a.wav","store_variable":"account","max":6},
		 "transitions":[{"result":"1","next":"b"},{"result":"@success","next":"b"},{"result":"@error","next":"b"}]},
		{"id":"b","runnable":"assignment","arguments":{"variable":"greeting","value":"${call.caller_number} chose ${account}"},
		 "transitions":[{"result":"@success","next":"c"},{"result":"@error","next":"c"}]},
		{"id":"c","runnable":"condition","arguments":{"variable":"greeting","matches":"^1"},
		 "transitions":[{"result":"@true","next":"d"},{"result":"@false","next":"d"}]},
		{"id":"d","runnable":"playback","arguments":{"sound":"spec/${call.domain}/${account}.wav"},
		 "transitions":[{"result":"@success","next":"e"},{"result":"@error","next":"e"}]},
		{"id":"e","runnable":"transfer","arguments":{"target":"${account}","transfer_mode":"dialplan"},
		 "transitions":[{"result":"@error","next":"e"}]}]}`
	flow, lint := compileDef(t, def)
	if flow == nil {
		t.Fatalf("errors = %s", codes(lint.Errors))
	}
	if hasCode(lint.Errors, "UNKNOWN_VARIABLE") {
		t.Fatalf("references should resolve: %s", codes(lint.Errors))
	}
}

func TestCompileWarnings(t *testing.T) {
	flow, lint := compileDef(t, `{"id":"x","name":"x","start":"a","nodes":[
		{"id":"a","runnable":"sleep","arguments":{"seconds":600},"transitions":[{"result":"@success","next":"b"}]},
		{"id":"b","runnable":"hangup"}]}`)
	if flow == nil {
		t.Fatalf("warnings-only flow must compile: %s", codes(lint.Errors))
	}
	if codes(lint.Warnings) != ":NO_FALLBACK a:SLEEP_TOO_LONG" {
		t.Fatalf("warnings = %s", codes(lint.Warnings))
	}
}

func TestNextRoutesFailuresToErrorEdge(t *testing.T) {
	def := `{"id":"x","name":"x","start":"a","nodes":[
		{"id":"a","runnable":"input","arguments":{"sound":"spec/a.wav","max":4},
		 "transitions":[{"result":"@success","next":"b"},{"result":"@error","next":"b"},{"result":"@invalid","next":"c"}]},
		{"id":"b","runnable":"transfer","arguments":{"target":"1001","transfer_mode":"device"},
		 "transitions":[{"result":"@error","next":"a"}]},
		{"id":"c","runnable":"queue","arguments":{"queue_name":"q"},
		 "transitions":[{"result":"@timeout","next":"a"},{"result":"@error","next":"b"}]}]}`
	flow, lint := compileDef(t, def)
	if flow == nil {
		t.Fatalf("errors = %s", codes(lint.Errors))
	}
	input := flow.Node("a")
	if next, ok := flow.Next(input, "4821"); !ok || next.ID != "b" {
		t.Fatalf("unclaimed input -> %+v, ok=%v, want b through @success", next, ok)
	}
	if next, ok := flow.Next(input, ResultTimeout); !ok || next.ID != "b" {
		t.Fatalf("timeout without its own edge -> %+v, ok=%v, want b through @error", next, ok)
	}
	if next, ok := flow.Next(input, ResultInvalid); !ok || next.ID != "c" {
		t.Fatalf("invalid with its own edge -> %+v, ok=%v, want c", next, ok)
	}
	if _, ok := flow.Next(flow.Node("a"), ResultFalse); ok {
		t.Fatal("a result the node cannot produce must not route through @error")
	}
	if next, ok := flow.Next(flow.Node("b"), ResultBusy); !ok || next.ID != "a" {
		t.Fatalf("busy -> %+v, ok=%v, want a through @error", next, ok)
	}
	if next, ok := flow.Next(flow.Node("c"), ResultOverflow); !ok || next.ID != "b" {
		t.Fatalf("overflow -> %+v, ok=%v, want b through @error", next, ok)
	}
}

func TestValidationErrorListsEveryIssue(t *testing.T) {
	flow, lint := compileDef(t, `{"id":"x","name":"x","start":"a","nodes":[{"id":"a","runnable":"menu"}]}`)
	if flow != nil {
		t.Fatal("flow compiled")
	}
	message := (&ValidationError{Issues: lint.Errors}).Error()
	if !strings.Contains(message, "a: UNKNOWN_RUNNABLE") {
		t.Fatalf("error message %q does not carry node and code", message)
	}
	if got := (&ValidationError{}).Error(); got != "flow is invalid" {
		t.Fatalf("empty validation error = %q", got)
	}
}

func TestCompileVariables(t *testing.T) {
	cases := []struct {
		name, def, code string
	}{
		{"duplicate", `{"id":"x","name":"x","start":"a","variables":[{"name":"v"},{"name":"v"}],
			"nodes":[{"id":"a","runnable":"hangup"}]}`, "DUPLICATE_VARIABLE"},
		{"bad name", `{"id":"x","name":"x","start":"a","variables":[{"name":"a-b"}],
			"nodes":[{"id":"a","runnable":"hangup"}]}`, "INVALID_VARIABLE_NAME"},
		{"bad type", `{"id":"x","name":"x","start":"a","variables":[{"name":"v","type":"object"}],
			"nodes":[{"id":"a","runnable":"hangup"}]}`, "INVALID_VARIABLE_TYPE"},
		{"bad number default", `{"id":"x","name":"x","start":"a","variables":[{"name":"v","type":"number","default":"abc"}],
			"nodes":[{"id":"a","runnable":"hangup"}]}`, "INVALID_VARIABLE_DEFAULT"},
		{"bad bool default", `{"id":"x","name":"x","start":"a","variables":[{"name":"v","type":"bool","default":"yes"}],
			"nodes":[{"id":"a","runnable":"hangup"}]}`, "INVALID_VARIABLE_DEFAULT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow, lint := compileDef(t, tc.def)
			if flow != nil || !hasCode(lint.Errors, tc.code) {
				t.Fatalf("flow=%v errors=%s, want %s", flow, codes(lint.Errors), tc.code)
			}
		})
	}

	flow, lint := compileDef(t, `{"id":"x","name":"x","start":"a",
		"variables":[{"name":"v","type":"number","default":42}],
		"nodes":[
		 {"id":"a","runnable":"playback","arguments":{"sound":"spec/${v}.wav"},
		  "transitions":[{"result":"@success","next":"bye"},{"result":"@error","next":"bye"}]},
		 {"id":"bye","runnable":"hangup"}]}`)
	if flow == nil || len(lint.Errors) > 0 {
		t.Fatalf("flow=%v errors=%s", flow, codes(lint.Errors))
	}
	if got := flow.Defaults()["v"]; got != "42" {
		t.Fatalf("default v = %q", got)
	}
}

func TestCompileExportsRejectsTooMany(t *testing.T) {
	parts := make([]string, 0, maxFlowExports+1)
	for i := range maxFlowExports + 1 {
		parts = append(parts, `{"variable":"account","name":"cc_var_`+strconv.Itoa(i)+`"}`)
	}
	def := `{"id":"x","name":"x","start":"a","variables":[{"name":"account","default":"1"}],"exports":[` +
		strings.Join(parts, ",") + `],"nodes":[{"id":"a","runnable":"hangup"}]}`
	flow, lint := compileDef(t, def)
	if flow != nil || !hasCode(lint.Errors, "TOO_MANY_EXPORTS") {
		t.Fatalf("flow=%v errors=%s, want TOO_MANY_EXPORTS", flow, codes(lint.Errors))
	}
}

func TestCompileExports(t *testing.T) {
	base := `{"id":"x","name":"x","start":"a",
	 "variables":[{"name":"account","default":"1"},{"name":"unset"}],`
	cases := []struct {
		name, exports, code string
	}{
		{"bad name", `[{"variable":"account","name":"cc_call_id"}]`, "INVALID_EXPORT_NAME"},
		{"duplicate name", `[{"variable":"account","name":"cc_var_a"},{"variable":"account","name":"cc_var_a"}]`, "DUPLICATE_EXPORT_NAME"},
		{"empty variable", `[{"variable":"","name":"cc_var_a"}]`, "INVALID_EXPORT_VARIABLE"},
		{"unknown variable", `[{"variable":"missing","name":"cc_var_a"}]`, "UNKNOWN_VARIABLE"},
		{"declared variable never set", `[{"variable":"unset","name":"cc_var_a"}]`, "UNKNOWN_VARIABLE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := base + `"exports":` + tc.exports + `,
			 "nodes":[{"id":"a","runnable":"hangup"}]}`
			flow, lint := compileDef(t, def)
			if flow != nil || !hasCode(lint.Errors, tc.code) {
				t.Fatalf("flow=%v errors=%s, want %s", flow, codes(lint.Errors), tc.code)
			}
		})
	}
	flow, lint := compileDef(t, base+`"exports":[{"variable":"account","name":"cc_var_account"}],
	 "nodes":[{"id":"a","runnable":"hangup"}]}`)
	if flow == nil || len(lint.Errors) > 0 {
		t.Fatalf("flow=%v errors=%s", flow, codes(lint.Errors))
	}
}

func TestCompileWarnsVariablesMaybeUnset(t *testing.T) {
	// The only path to b writes account on success; timeout/invalid/error go
	// straight to bye, so b's template is always safe.
	clean := `{"id":"x","name":"x","start":"a","nodes":[
		{"id":"a","runnable":"input","arguments":{"sound":"spec/a.wav","store_variable":"account","min":1,"max":1},
		 "transitions":[{"result":"1","next":"b"},{"result":"@timeout","next":"bye"},
		  {"result":"@invalid","next":"bye"},{"result":"@error","next":"bye"}]},
		{"id":"b","runnable":"playback","arguments":{"sound":"spec/${account}.wav"},
		 "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
		{"id":"bye","runnable":"hangup"}]}`
	_, lint := compileDef(t, clean)
	if hasCode(lint.Warnings, "VARIABLE_MAY_BE_UNSET") {
		t.Fatalf("unexpected warning: %s", codes(lint.Warnings))
	}

	// When a failure path also reaches b without writing account, the
	// reference is not definitely assigned.
	risky := strings.Replace(clean, `{"result":"@timeout","next":"bye"}`, `{"result":"@timeout","next":"b"}`, 1)
	_, lint = compileDef(t, risky)
	if !hasCode(lint.Warnings, "VARIABLE_MAY_BE_UNSET") {
		t.Fatalf("warnings = %s, want VARIABLE_MAY_BE_UNSET", codes(lint.Warnings))
	}
}

func TestCompileWarnsExportMaybeUnset(t *testing.T) {
	def := `{"id":"x","name":"x","start":"a",
	 "variables":[{"name":"account"}],
	 "exports":[{"variable":"account","name":"cc_var_account"}],
	 "nodes":[
	  {"id":"a","runnable":"input","arguments":{"sound":"spec/a.wav","store_variable":"account","min":1,"max":1},
	   "transitions":[{"result":"1","next":"q"},{"result":"@timeout","next":"q"},
	    {"result":"@invalid","next":"q"},{"result":"@error","next":"q"}]},
	  {"id":"q","runnable":"queue","arguments":{"queue_name":"support"},
	   "transitions":[{"result":"@timeout","next":"bye"},{"result":"@overflow","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`
	_, lint := compileDef(t, def)
	if !hasCode(lint.Warnings, "EXPORT_MAY_BE_UNSET") {
		t.Fatalf("warnings = %s, want EXPORT_MAY_BE_UNSET", codes(lint.Warnings))
	}
}

func TestCompileWarnsHandoffIntoMediaNode(t *testing.T) {
	const template = `{"id":"x","name":"x","start":"q","nodes":[
	 {"id":"q","runnable":"queue","arguments":{"queue_name":"support"},
	  "transitions":[{"result":"@success","next":"next"},{"result":"@timeout","next":"bye"},
	   {"result":"@overflow","next":"bye"},{"result":"@error","next":"bye"}]},
	 {"id":"next","runnable":"%s"%s},
	 {"id":"bye","runnable":"hangup"}]}`
	bad := fmt.Sprintf(template, "playback", `,"arguments":{"sound":"spec/a.wav"},"transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]`)
	_, lint := compileDef(t, bad)
	if !hasCode(lint.Warnings, "HANDOFF_MEDIA_NODE") {
		t.Fatalf("warnings = %s, want HANDOFF_MEDIA_NODE", codes(lint.Warnings))
	}
	good := fmt.Sprintf(template, "wait_bridge_end", `,"transitions":[{"result":"@ended","next":"bye"},{"result":"@timeout","next":"bye"}]`)
	_, lint = compileDef(t, good)
	if hasCode(lint.Warnings, "HANDOFF_MEDIA_NODE") {
		t.Fatalf("unexpected warning: %s", codes(lint.Warnings))
	}
	speak := fmt.Sprintf(template, "speak", `,"arguments":{"text":"hello"},"transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]`)
	_, lint = compileDef(t, speak)
	if !hasCode(lint.Warnings, "HANDOFF_MEDIA_NODE") {
		t.Fatalf("speak warnings = %s, want HANDOFF_MEDIA_NODE", codes(lint.Warnings))
	}
}
