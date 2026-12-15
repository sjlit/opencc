package ivr

import (
	"errors"
	"testing"
)

func testCall() CallAttributes {
	return CallAttributes{
		ID: testCallID, Domain: testDomain, CallerNumber: testCaller, CallerName: "OpenCC", Destination: "9999",
	}
}

func testScope() *Scope {
	scope := NewScope(testCall())
	scope.Set("account", "4821")
	return scope
}

func TestScopeExpand(t *testing.T) {
	cases := []struct{ template, want string }{
		{"spec/a.wav", "spec/a.wav"},
		{"spec/hello_${account}.wav", "spec/hello_4821.wav"},
		{"${account}${account}", "48214821"},
		{"${call.caller_number}@${call.domain}", testCaller + "@" + testDomain},
		{"${call.id} ${call.caller_name} ${call.destination}", "call-1 OpenCC 9999"},
		// Without braces it is text, as it would be for FreeSWITCH.
		{"$account", "$account"},
		{"", ""},
	}
	for _, tc := range cases {
		got, err := testScope().Expand(tc.template)
		if err != nil || got != tc.want {
			t.Errorf("Expand(%q) = %q, %v; want %q", tc.template, got, err, tc.want)
		}
	}
}

func TestScopeExpandRefusesWhatItCannotResolve(t *testing.T) {
	cases := []struct {
		name, template, problem string
	}{
		{"a variable that was never set", "${missing}", "unknown"},
		{"an attribute calls do not have", "${call.nope}", "unknown"},
		{"a template left open", "spec/${account", "malformed"},
		{"a value that holds a template", "${loaded}", "nested"},
		{"a caller name that holds a template", "${call.caller_name}", "nested"},
		{"a template that is only half written", "${", "malformed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope := testScope()
			scope.Set("loaded", "${channel}")
			scope.call.CallerName = "${sip_from_user}"
			got, err := scope.Expand(tc.template)
			if err == nil || got != "" {
				t.Fatalf("Expand(%q) = %q, %v; want an error and no value", tc.template, got, err)
			}
			var unknown *UnknownVariableError
			var nested *TemplateValueError
			switch tc.problem {
			case "unknown":
				if !errors.As(err, &unknown) {
					t.Fatalf("%T is not an unknown variable", err)
				}
			case "nested":
				if !errors.As(err, &nested) {
					t.Fatalf("%T is not a nested template", err)
				}
			case "malformed":
				if errors.As(err, &unknown) || errors.As(err, &nested) {
					t.Fatalf("a malformed template was reported as %v", err)
				}
			}
		})
	}
}

func TestScopeLookup(t *testing.T) {
	scope := testScope()
	cases := []struct {
		ref   string
		value string
		ok    bool
	}{
		{"account", "4821", true},
		// A variable that was never set reads as empty, so `empty` can ask.
		{"never_set", "", true},
		{"call.caller_number", testCaller, true},
		{"call.destination", "9999", true},
		{"call.nope", "", false},
	}
	for _, tc := range cases {
		value, ok := scope.Lookup(tc.ref)
		if value != tc.value || ok != tc.ok {
			t.Errorf("Lookup(%q) = %q, %v; want %q, %v", tc.ref, value, ok, tc.value, tc.ok)
		}
	}
}

func TestScopeFlowVarsIsACopy(t *testing.T) {
	scope := testScope()
	vars := scope.FlowVars()
	vars["account"] = "changed"
	vars["injected"] = "1"
	if vars := scope.FlowVars(); len(vars) != 1 || vars["account"] != "4821" {
		t.Fatalf("the copy changed the scope: %v", vars)
	}
	if call := scope.Call(); call != testCall() {
		t.Fatalf("call = %+v", call)
	}
}

func TestIsCallReference(t *testing.T) {
	for _, ref := range []string{"call.id", "call.domain", "call.caller_number", "call.caller_name", "call.destination"} {
		if !IsCallReference(ref) {
			t.Errorf("%q is a call reference", ref)
		}
	}
	for _, ref := range []string{"account", "call.nope", "call.", "call", "caller_number", ""} {
		if IsCallReference(ref) {
			t.Errorf("%q is not a call reference", ref)
		}
	}
}

func TestScopeTypedNumberIsStrict(t *testing.T) {
	scope := NewScope(testCall())
	scope.Declare("amount", "number")
	for _, valid := range []string{"0", "42", "-1.5", "1e3"} {
		if err := scope.SetTyped("amount", valid); err != nil {
			t.Fatalf("SetTyped(%q): %v", valid, err)
		}
	}
	for _, invalid := range []string{"NaN", "Inf", "+Inf", "0x1p2", " 42", "42 ", "01"} {
		if err := scope.SetTyped("amount", invalid); err == nil {
			t.Fatalf("SetTyped(%q) succeeded", invalid)
		}
	}
}
