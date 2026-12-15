package ivr

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// sampleArgs has one field per argument rule, so one table covers the
// decoder every kind relies on.
type sampleArgs struct {
	ArgsBase
	Name   string   `json:"name" v:"required;enum=a,b"`
	Count  int      `json:"count" v:"min=1;max=10;default=3"`
	Wait   Seconds  `json:"wait" v:"min=0;max=60"`
	Sound  string   `json:"sound" v:"pattern=sound"`
	Ref    string   `json:"ref" v:"ref"`
	Tpl    string   `json:"tpl" v:"template"`
	Value  Scalar   `json:"value" v:"required;template"`
	Flag   *bool    `json:"flag"`
	List   []Scalar `json:"list" v:"enum=x,y"`
	Values []Scalar `json:"values"`
}

func decodeSample(t *testing.T, raw string) (*sampleArgs, []ArgError) {
	t.Helper()
	args := &sampleArgs{}
	return args, decodeArgs(json.RawMessage(raw), args)
}

// argCodes lists the codes of the errors, in order.
func argCodes(errs []ArgError) string {
	codes := make([]string, 0, len(errs))
	for _, err := range errs {
		codes = append(codes, err.Code)
	}
	return strings.Join(codes, ",")
}

func TestDecodeArgs(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		codes string
		check func(t *testing.T, args *sampleArgs)
	}{
		{
			name: "empty object reports what is required",
			raw:  "{}", codes: "MISSING_NAME,MISSING_VALUE",
			check: func(t *testing.T, args *sampleArgs) {
				if args.Count != 3 {
					t.Fatalf("default count = %d, want 3", args.Count)
				}
			},
		},
		{name: "no arguments at all", raw: ``, codes: "MISSING_NAME,MISSING_VALUE"},
		{
			name: "an unknown argument is an error", raw: `{"name":"a","value":"1","nam":"a"}`,
			codes: "UNKNOWN_ARGUMENT",
		},
		{name: "value outside the enum", raw: `{"name":"c","value":"1"}`, codes: "INVALID_NAME"},
		{name: "number below the range", raw: `{"name":"a","value":"1","count":0}`, codes: "INVALID_COUNT"},
		{name: "number above the range", raw: `{"name":"a","value":"1","count":11}`, codes: "INVALID_COUNT"},
		{name: "number written as text", raw: `{"name":"a","value":"1","count":"3"}`, codes: "INVALID_COUNT"},
		{
			name: "seconds above the range", raw: `{"name":"a","value":"1","wait":61}`, codes: "INVALID_WAIT",
		},
		{
			name: "seconds with a fraction", raw: `{"name":"a","value":"1","wait":1.5}`, codes: "INVALID_WAIT",
		},
		{
			name: "sound with whitespace", raw: `{"name":"a","value":"1","sound":"spec/a b.wav"}`,
			codes: "INVALID_SOUND",
		},
		{name: "reference with a space", raw: `{"name":"a","value":"1","ref":"a b"}`, codes: "INVALID_REF"},
		{name: "literal brace in template is data", raw: `{"name":"a","value":"{\"ok\":true}"}`, codes: ""},
		{name: "template left open", raw: `{"name":"a","value":"${name"}`, codes: "INVALID_VALUE"},
		{
			name: "malformed template in another field", raw: `{"name":"a","value":"1","tpl":"${1 name}"}`,
			codes: "INVALID_TPL",
		},
		{name: "scalar that is an object", raw: `{"name":"a","value":{"x":1}}`, codes: "INVALID_VALUE"},
		{name: "scalar that is an array", raw: `{"name":"a","value":[1]}`, codes: "INVALID_VALUE"},
		{
			name: "scalar that is null counts as missing", raw: `{"name":"a","value":null}`, codes: "MISSING_VALUE",
		},
		{name: "boolean written as text", raw: `{"name":"a","value":"1","flag":"yes"}`, codes: "INVALID_FLAG"},
		{
			name: "one bad list element", raw: `{"name":"a","value":"1","list":["x","z"]}`, codes: "INVALID_LIST",
		},
		{
			name: "valid values",
			raw: `{"name":"b","count":10,"wait":45,"sound":"spec/a.wav","ref":"call.caller_number",
			 "tpl":"spec/${ref}.wav","value":13800138000,"flag":true,"list":["x","y"],
			 "values":["y",7,false]}`,
			check: func(t *testing.T, args *sampleArgs) {
				// A number never passes through float64: a phone number
				// comes back as it was written.
				if string(args.Value) != "13800138000" {
					t.Fatalf("value = %q", args.Value)
				}
				if args.Count != 10 || args.Wait.Duration() != 45*time.Second {
					t.Fatalf("count = %d, wait = %s", args.Count, args.Wait.Duration())
				}
				if args.Flag == nil || !*args.Flag {
					t.Fatalf("flag = %v", args.Flag)
				}
				want := []Scalar{"y", "7", "false"}
				if !slices.Equal(args.Values, want) {
					t.Fatalf("values = %q, want %q", args.Values, want)
				}
				if !slices.Equal(args.List, []Scalar{"x", "y"}) {
					t.Fatalf("list = %q", args.List)
				}
				if _, err := args.Wait.MarshalJSON(); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "a scalar that is null in an optional field",
			raw:  `{"name":"a","value":"1","flag":null,"list":null,"values":[]}`,
			check: func(t *testing.T, args *sampleArgs) {
				if args.Values == nil || len(args.Values) != 0 {
					t.Fatalf("an empty array should stay an empty array: %q", args.Values)
				}
				if args.Flag != nil || args.List != nil {
					t.Fatalf("null should leave the field unset: %v %q", args.Flag, args.List)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, errs := decodeSample(t, tc.raw)
			if got := argCodes(errs); got != tc.codes {
				t.Fatalf("codes = %q, want %q: %v", got, tc.codes, errs)
			}
			if tc.check != nil {
				tc.check(t, args)
			}
		})
	}
}

func TestDecodeArgsRejectsANonObject(t *testing.T) {
	for _, raw := range []string{`[]`, `"spec/a.wav"`, `17`, `{"sound":`} {
		_, errs := decodeSample(t, raw)
		if got := argCodes(errs); got != "INVALID_ARGUMENTS" {
			t.Fatalf("%q: codes = %q, want INVALID_ARGUMENTS", raw, got)
		}
	}
}

func TestDecodeArgsReportsEveryProblemInFieldOrder(t *testing.T) {
	_, errs := decodeSample(t, `{"zzz":1,"count":0,"aaa":2}`)
	if got := argCodes(errs); got != "UNKNOWN_ARGUMENT,UNKNOWN_ARGUMENT,MISSING_NAME,INVALID_COUNT,MISSING_VALUE" {
		t.Fatalf("codes = %q", got)
	}
}

func TestSecondsMarshalAsWholeSeconds(t *testing.T) {
	encoded, err := json.Marshal(struct {
		Wait Seconds `json:"wait"`
	}{Wait: Seconds(90 * time.Second)})
	if err != nil || string(encoded) != `{"wait":90}` {
		t.Fatalf("encoded = %s, %v", encoded, err)
	}
}

func TestScalarUnmarshalRejectsWhatItCannotHold(t *testing.T) {
	for _, raw := range []string{`{"a":1}`, `[1]`, `"unterminated`} {
		var value Scalar
		if err := json.Unmarshal([]byte(raw), &value); err == nil {
			t.Fatalf("%q was accepted as %q", raw, value)
		}
	}
	var value Scalar
	if err := json.Unmarshal([]byte(` true `), &value); err != nil || value != "true" {
		t.Fatalf("boolean: %q, %v", value, err)
	}
}

func TestHangupCausesAreTheOnesFreeSWITCHDefines(t *testing.T) {
	for _, cause := range []string{"NORMAL_CLEARING", "USER_BUSY", "NO_ANSWER", "CALL_REJECTED", "USER_NOT_REGISTERED"} {
		if validateCause(cause) != nil {
			t.Fatalf("%s is a FreeSWITCH cause", cause)
		}
	}
	for _, cause := range []string{"SERVER_ERROR", "NORMAL_CLEARING ", "normal_clearing", "", "BUSY"} {
		if validateCause(cause) == nil {
			t.Fatalf("%q is not a FreeSWITCH cause", cause)
		}
	}
	if len(HangupCauses) != 82 {
		t.Fatalf("FreeSWITCH 1.10.10 defines 82 causes, listed %d", len(HangupCauses))
	}
}

func TestTemplateRefs(t *testing.T) {
	refs := TemplateRefs("spec/${account}_${call.caller_number}.wav")
	if !slices.Equal(refs, []string{"account", "call.caller_number"}) {
		t.Fatalf("refs = %q", refs)
	}
	for _, text := range []string{"spec/a.wav", "$notaref", "{braces}"} {
		if refs := TemplateRefs(text); len(refs) != 0 {
			t.Fatalf("%q has refs %q", text, refs)
		}
	}
}

func TestPatternsRejectWhatFreeSWITCHWouldMisread(t *testing.T) {
	// Each value would change the meaning of a command line argument.
	bad := map[string][]string{
		"regexp":     {`a b`, `"x"`, `[`, `a'b`},
		"variable":   {`a-b`, `a b`, ``, `a.b`},
		"device":     {`1001 1002`, `a;b`, `a|b`},
		"queue":      {`support team`, `support/x`},
		"terminator": {`A`, `12#3456789`, `+`},
		"target":     {`9999 XML`, `a"b`},
		"domain":     {`ssa dialme cn`, `a;b`},
		"context":    {`default xml`, `a/b`},
	}
	for name, values := range bad {
		for _, value := range values {
			if err := patterns[name](value); err == nil {
				t.Fatalf("pattern %s accepted %q", name, value)
			}
		}
	}
	good := map[string][]string{
		"regexp":     {`\d+`, `^1[0-9]{2}$`},
		"variable":   {`account`, `_x9`},
		"device":     {`1001`, `+8613800138000`, `1001*1`},
		"queue":      {`support`, `team.vip-1`},
		"terminator": {`#`, `1234`, `*#`},
		"target":     {`9999`, `1001*1`},
		"domain":     {`ssa.dialme.cn`, `default`},
		"context":    {`default`, `opencc`},
	}
	for name, values := range good {
		for _, value := range values {
			if err := patterns[name](value); err != nil {
				t.Fatalf("pattern %s rejected %q: %v", name, value, err)
			}
		}
	}
}

func TestNormalizeCauseFallsBackToANormalHangup(t *testing.T) {
	if got := normalizeCause("NOT_A_CAUSE"); got != endCause {
		t.Fatalf("cause = %q", got)
	}
	if got := normalizeCause("USER_BUSY"); got != "USER_BUSY" {
		t.Fatalf("cause = %q", got)
	}
}

func TestRunReportsAMissingClient(t *testing.T) {
	// A kind never checks the client itself: Run reports it.
	actor := newActor(NewManager(context.Background(), nil, nil, testManagerLogger()),
		flowLeg{call: CallAttributes{ID: "call-1"}}, nil)
	run := &Run{ctx: actor.ctx, actor: actor}
	if _, err := run.API("uuid_break"); err == nil {
		t.Fatal("API on a flow without a client did not fail")
	}
	if run.Scope() == nil {
		t.Fatal("a flow always has a scope")
	}
}
