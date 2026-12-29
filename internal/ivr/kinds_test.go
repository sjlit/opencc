package ivr

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestKindRegistry(t *testing.T) {
	want := []string{"assignment", "condition", "expression", "hangup", "input", "playback", "queue", "return", "schedule", "sleep", "speak", "subflow", "switch", "transfer", "wait_bridge_end"}
	if got := KindNames(); !slices.Equal(got, want) {
		t.Fatalf("kinds = %q, want %q", got, want)
	}
	for _, name := range want {
		kind, ok := LookupKind(name)
		if !ok || kind.Name() != name {
			t.Fatalf("kind %q is not registered under its name", name)
		}
	}
	if kind, ok := LookupKind("menu"); ok {
		t.Fatalf("menu is no longer a kind, got %v", kind)
	}
	if kind, ok := LookupKind(""); ok {
		t.Fatalf("the empty name is a kind: %v", kind)
	}
}

// outcomePairs lists outcomes as "value" or "value!", the exclamation mark
// marking a failure.
func outcomePairs(outcomes []Outcome) string {
	parts := make([]string, 0, len(outcomes))
	for _, outcome := range outcomes {
		part := outcome.Value
		if outcome.Failure {
			part += "!"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

func TestKindOutcomes(t *testing.T) {
	cases := []struct {
		name, outcomes string
		terminal       bool
		takesInput     bool
	}{
		{"playback", "@success @timeout! @error!", false, false},
		{"speak", "@success @timeout! @error!", false, false},
		{"input", "@success @timeout! @invalid! @error!", false, true},
		{"condition", "@true @false", false, false},
		{"expression", "@true @false @error!", false, false},
		{"switch", "@success", false, true},
		{"assignment", "@success @error!", false, false},
		{"sleep", "@success", false, false},
		{"queue", "@success @digit @timeout! @overflow! @error!", true, false},
		{"transfer", "@success @no_answer! @busy! @error!", true, false},
		{"wait_bridge_end", "@ended @released @timeout!", false, false},
		{"schedule", "@open @closed @error!", false, false},
		{"return", "@success", true, false},
		{"subflow", "@success @error!", false, false},
		{"hangup", "", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, _ := LookupKind(tc.name)
			if got := outcomePairs(kind.Outcomes()); got != tc.outcomes {
				t.Fatalf("outcomes = %q, want %q", got, tc.outcomes)
			}
			if kind.EndsRun() != tc.terminal || kind.TakesInput() != tc.takesInput {
				t.Fatalf("terminal = %v, takes input = %v", kind.EndsRun(), kind.TakesInput())
			}
		})
	}
}

func decodeKind(t *testing.T, name, raw string) (Args, string) {
	t.Helper()
	kind, ok := LookupKind(name)
	if !ok {
		t.Fatalf("unknown kind %q", name)
	}
	args, errs := kind.decode(json.RawMessage(raw))
	return args, argCodes(errs)
}

func TestKindDecode(t *testing.T) {
	cases := []struct {
		name, raw, codes string
		check            func(t *testing.T, args Args)
	}{
		{"playback", `{}`, "MISSING_SOUND", nil},
		{"playback", `{"sound":"spec/a.wav","file":"spec/b.wav"}`, "UNKNOWN_ARGUMENT", nil},
		{"playback", `{"sound":"spec/a.wav","timeout_seconds":0}`, "INVALID_TIMEOUT_SECONDS", nil},
		{"playback", `{"sound":"spec/a.wav","timeout_seconds":301}`, "INVALID_TIMEOUT_SECONDS", nil},
		{"playback", `{"sound":"spec/a.wav"}`, "", func(t *testing.T, args Args) {
			if got := args.(*playbackArgs).TimeoutS.Duration(); got != 60*time.Second {
				t.Fatalf("default timeout = %s", got)
			}
		}},
		{"input", `{}`, "MISSING_SOUND", nil},
		// transfer_on_failure was removed along with the menu kind.
		{"input", `{"sound":"spec/a.wav","transfer_on_failure":"1001"}`, "UNKNOWN_ARGUMENT", nil},
		{"input", `{"sound":"spec/a.wav","min":5,"max":4}`, "INVALID_DIGIT_RANGE", nil},
		{"input", `{"sound":"spec/a.wav","regexp":"["}`, "INVALID_REGEXP", nil},
		{"input", `{"sound":"spec/a.wav","tries":0}`, "INVALID_TRIES", nil},
		{"input", `{"sound":"spec/a.wav","terminator":"A"}`, "INVALID_TERMINATOR", nil},
		{"input", `{"sound":"spec/a.wav","timeout_ms":999}`, "INVALID_TIMEOUT_MS", nil},
		{"input", `{"sound":"spec/a.wav"}`, "", func(t *testing.T, args Args) {
			a := args.(*inputArgs)
			if a.Min != 1 || a.Max != 1 || a.Tries != 1 || a.TimeoutMS != 5000 || a.DigitTimeoutMS != 5000 ||
				a.Terminator != "#" || a.InvalidSound != "silence_stream://250" || a.StoreVariable != "result" ||
				a.Regexp != `\d+` || a.TimeoutS != 0 || a.match == nil {
				t.Fatalf("defaults = %+v", a)
			}
		}},
		{"condition", `{}`, "MISSING_VARIABLE", nil},
		{"condition", `{"variable":"account"}`, "CONDITION_NO_OPERATOR", nil},
		{"condition", `{"variable":"account","empty":true,"equals":"1"}`, "CONDITION_MULTIPLE_OPERATORS", nil},
		{"condition", `{"variable":"account","matches":"("}`, "INVALID_MATCHES", nil},
		{"condition", `{"variable":"account","in":[]}`, "CONDITION_EMPTY_IN", nil},
		{"condition", `{"variable":"a b","empty":true}`, "INVALID_VARIABLE", nil},
		{"condition", `{"variable":"account","in":["1","2"]}`, "", func(t *testing.T, args Args) {
			a := args.(*conditionArgs)
			if a.In == nil || len(a.In) != 2 || string(a.In[1]) != "2" || a.Empty != nil || a.match != nil {
				t.Fatalf("in = %+v", a)
			}
		}},
		{"expression", `{}`, "MISSING_EXPRESSION", nil},
		{"expression", `{"expression":"a =="}`, "INVALID_EXPRESSION", nil},
		{"expression", `{"expression":"unknown_fn(1)"}`, "INVALID_EXPRESSION", nil},
		{"expression", `{"expression":"account != \"\" and call.caller_number matches \"^1\""}`, "", nil},
		{"switch", `{}`, "MISSING_VARIABLE", nil},
		{"switch", `{"variable":"account","cases":[]}`, "SWITCH_NO_CASES", nil},
		{"switch", `{"variable":"account","cases":["1","1"]}`, "DUPLICATE_SWITCH_CASE", nil},
		{"switch", `{"variable":"account","cases":["1","2"]}`, "", func(t *testing.T, args Args) {
			a := args.(*switchArgs)
			if !a.accepts("1") || a.accepts("3") {
				t.Fatalf("accepts = %+v", a)
			}
		}},
		{"subflow", `{}`, "MISSING_FLOW_ID", nil},
		{"subflow", `{"flow_id":"Bad ID"}`, "INVALID_FLOW_ID", nil},
		{"subflow", `{"flow_id":"child","version":1,"inputs":{"x":"${call.caller_number}"},"outputs":{"y":"name"}}`, "", nil},
		{"assignment", `{"variable":"account"}`, "MISSING_VALUE", nil},
		{"assignment", `{"value":"1"}`, "MISSING_VARIABLE", nil},
		{"assignment", `{"variable":"a-b","value":"1"}`, "INVALID_VARIABLE", nil},
		{"assignment", `{"variable":"account","value":13800138000}`, "", func(t *testing.T, args Args) {
			if got := string(args.(*assignmentArgs).Value); got != "13800138000" {
				t.Fatalf("value = %q", got)
			}
		}},
		{"sleep", `{}`, "MISSING_SECONDS", nil},
		{"sleep", `{"seconds":0}`, "INVALID_SECONDS", nil},
		{"sleep", `{"seconds":86401}`, "INVALID_SECONDS", nil},
		{"queue", `{}`, "MISSING_QUEUE_NAME", nil},
		{"queue", `{"queue_name":"support team"}`, "INVALID_QUEUE_NAME", nil},
		{"queue", `{"queue_name":"support","max_wait_seconds":120}`, "", func(t *testing.T, args Args) {
			if got := args.(*queueArgs).MaxWaitS.Duration(); got != 120*time.Second {
				t.Fatalf("max wait = %s", got)
			}
		}},
		{"queue", `{"queue_name":"support","dtmf":true}`, "", func(t *testing.T, args Args) {
			a := args.(*queueArgs)
			if !a.DTMF || a.DTMFVariable != "dtmf_digit" {
				t.Fatalf("dtmf args = %+v", a)
			}
		}},
		{"transfer", `{}`, "MISSING_TARGET,MISSING_TRANSFER_MODE", nil},
		{"transfer", `{"target":"1002","transfer_mode":"phone"}`, "INVALID_TRANSFER_MODE", nil},
		{"transfer", `{"target":"1002","transfer_mode":"dialplan","timeout_seconds":56}`, "INVALID_TIMEOUT_SECONDS", nil},
		{"transfer", `{"target":"1002 3","transfer_mode":"device"}`, "INVALID_TARGET", nil},
		// A device number is limited to 64 characters, a dialplan target to 128.
		{"transfer", `{"target":"` + strings.Repeat("1", 65) + `","transfer_mode":"device"}`, "INVALID_TARGET", nil},
		{"transfer", `{"target":"` + strings.Repeat("1", 65) + `","transfer_mode":"dialplan"}`, "", nil},
		{"transfer", `{"target":"${account}","transfer_mode":"device"}`, "", nil},
		{"transfer", `{"target":"9999","transfer_mode":"dialplan","context":"opencc xml"}`, "INVALID_CONTEXT", nil},
		{"transfer", `{"target":"9999","transfer_mode":"dialplan"}`, "", func(t *testing.T, args Args) {
			a := args.(*transferArgs)
			if a.Context != "default" || a.TimeoutS.Duration() != 30*time.Second || a.TargetDomain != "" {
				t.Fatalf("defaults = %+v", a)
			}
		}},
		{"wait_bridge_end", `{"timeout_seconds":0}`, "INVALID_TIMEOUT_SECONDS", nil},
		{"wait_bridge_end", `{}`, "", func(t *testing.T, args Args) {
			if got := args.(*waitBridgeEndArgs).TimeoutS.Duration(); got != 3600*time.Second {
				t.Fatalf("default timeout = %s", got)
			}
		}},
		{"hangup", `{}`, "", func(t *testing.T, args Args) {
			if got := args.(*hangupArgs).Cause; got != "NORMAL_CLEARING" {
				t.Fatalf("default cause = %q", got)
			}
		}},
		{"hangup", `{"cause":"SERVER_ERROR"}`, "INVALID_CAUSE", nil},
		{"hangup", `{"cause":"USER_BUSY"}`, "", func(t *testing.T, args Args) {
			if got := args.(*hangupArgs).Cause; got != "USER_BUSY" {
				t.Fatalf("cause = %q", got)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name+" "+tc.raw, func(t *testing.T) {
			args, codes := decodeKind(t, tc.name, tc.raw)
			if codes != tc.codes {
				t.Fatalf("codes = %q, want %q", codes, tc.codes)
			}
			if tc.check != nil {
				tc.check(t, args)
			}
		})
	}
}

func TestKindWarnings(t *testing.T) {
	cases := []struct {
		name, raw, codes string
	}{
		{"sleep", `{"seconds":300}`, ""},
		{"sleep", `{"seconds":301}`, "SLEEP_TOO_LONG"},
		{"playback", `{"sound":"spec/a.wav"}`, ""},
		{"queue", `{"queue_name":"support"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name+" "+tc.raw, func(t *testing.T) {
			args, codes := decodeKind(t, tc.name, tc.raw)
			if codes != "" {
				t.Fatalf("codes = %q", codes)
			}
			kind, _ := LookupKind(tc.name)
			var got []string
			for _, issue := range kind.Warnings(args) {
				got = append(got, issue.Code)
			}
			if strings.Join(got, ",") != tc.codes {
				t.Fatalf("warnings = %q, want %q", got, tc.codes)
			}
		})
	}
}

func TestInputAcceptsOnlyWhatItsEdgesMayCarry(t *testing.T) {
	args, codes := decodeKind(t, "input", `{"sound":"spec/a.wav","min":1,"max":4}`)
	if codes != "" {
		t.Fatal(codes)
	}
	kind, _ := LookupKind("input")
	for digits, want := range map[string]bool{
		"1": true, "4821": true, "48210": false, "12a": false, "": false, "#": false,
	} {
		if got := kind.Accepts(digits, args); got != want {
			t.Errorf("Accepts(%q) = %v", digits, got)
		}
	}

	strict, _ := decodeKind(t, "input", `{"sound":"spec/a.wav","min":3,"max":3,"regexp":"^1[0-9]{2}$"}`)
	for digits, want := range map[string]bool{"123": true, "234": false, "12": false, "1234": false, "12*": false} {
		if got := kind.Accepts(digits, strict); got != want {
			t.Errorf("Accepts(%q) = %v with a strict regexp", digits, got)
		}
	}
}

func TestInputRegexpMatchesTheWholeValue(t *testing.T) {
	// FreeSWITCH only searches inside the value; the engine hands it the
	// expression wrapped, so that \d+ means digits and nothing else.
	args, codes := decodeKind(t, "input", `{"sound":"spec/a.wav","regexp":"\\d{4}"}`)
	if codes != "" {
		t.Fatal(codes)
	}
	input := args.(*inputArgs)
	if got := input.anchoredRegexp(); got != `^(?:\d{4})$` {
		t.Fatalf("anchored regexp = %q", got)
	}
	// The expression the author wrote is kept as it is for editors and CDR.
	if input.Regexp != `\d{4}` {
		t.Fatalf("regexp = %q", input.Regexp)
	}
}

func TestInputWatchdogCoversEveryTry(t *testing.T) {
	cases := []struct {
		raw  string
		want time.Duration
	}{
		// Explicit: the author takes responsibility.
		{`{"sound":"spec/a.wav","timeout_seconds":1}`, time.Second},
		// Derived: one try of a 5s timeout and a 5s digit timeout, with the
		// allowance for the prompt, plus the margin.
		{`{"sound":"spec/a.wav"}`, 80 * time.Second},
		{`{"sound":"spec/a.wav","tries":2,"timeout_ms":10000,"digit_timeout_ms":1000}`, 152 * time.Second},
		// The longest collection the arguments allow: ten tries of a minute
		// each. A prompt of a minute per try still fits.
		{`{"sound":"spec/a.wav","tries":10,"timeout_ms":60000,"digit_timeout_ms":60000}`, 1810 * time.Second},
	}
	for _, tc := range cases {
		args, codes := decodeKind(t, "input", tc.raw)
		if codes != "" {
			t.Fatalf("%s: %s", tc.raw, codes)
		}
		if got := args.(*inputArgs).watchdog(); got != tc.want {
			t.Errorf("%s: watchdog = %s, want %s", tc.raw, got, tc.want)
		}
	}
}

// TestKindArgumentsWriteOnlyTheirVariables lists what a kind writes to the
// scope, which is what lets a later node refer to the variable.
func TestKindArgumentsWriteOnlyTheirVariables(t *testing.T) {
	cases := []struct {
		name, raw string
		writes    []string
	}{
		{"input", `{"sound":"spec/a.wav"}`, []string{"result"}},
		{"input", `{"sound":"spec/a.wav","store_variable":"account"}`, []string{"account"}},
		{"assignment", `{"variable":"greeting","value":"hello"}`, []string{"greeting"}},
		{"condition", `{"variable":"greeting","empty":true}`, nil},
		{"playback", `{"sound":"spec/a.wav"}`, nil},
	}
	for _, tc := range cases {
		args, codes := decodeKind(t, tc.name, tc.raw)
		if codes != "" {
			t.Fatalf("%s %s: %s", tc.name, tc.raw, codes)
		}
		writer, ok := args.(VariableWriter)
		if tc.writes == nil {
			if ok {
				t.Errorf("%s writes %q", tc.name, writer.Writes())
			}
			continue
		}
		if !ok || !slices.Equal(writer.Writes(), tc.writes) {
			t.Errorf("%s writes %v, want %q", tc.name, writer, tc.writes)
		}
	}
}

func TestExplicitRegistryIsolation(t *testing.T) {
	empty := NewRegistry()
	if names := empty.KindNames(); len(names) != 0 {
		t.Fatalf("empty registry has kinds: %v", names)
	}
	if _, ok := empty.LookupKind("hangup"); ok {
		t.Fatal("empty registry resolved a builtin kind")
	}
	def := `{"id":"t","name":"t","version":1,"start":"bye","nodes":[{"id":"bye","runnable":"hangup"}]}`
	var parsed FlowDef
	if err := json.Unmarshal([]byte(def), &parsed); err != nil {
		t.Fatal(err)
	}
	if compiled, lint := Compile(&parsed, empty); compiled != nil || lint.Valid() {
		t.Fatalf("empty registry compiled builtin flow: lint=%+v", lint)
	}

	reg := NewRegistry()
	RegisterBuiltins(reg)
	if got := reg.KindNames(); len(got) != 15 {
		t.Fatalf("builtin registry kinds=%v", got)
	}
	if compiled, lint := Compile(&parsed, reg); compiled == nil || !lint.Valid() {
		t.Fatalf("explicit registry failed to compile: lint=%+v", lint)
	}
}
