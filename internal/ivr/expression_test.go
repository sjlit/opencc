package ivr

import "testing"

func TestExpressionRegexEscapesPreserved(t *testing.T) {
	parsed, err := ParseExpression(`phone matches "^\d+$"`)
	if err != nil {
		t.Fatal(err)
	}
	scope := NewScope(CallAttributes{})
	scope.Set("phone", "12345")
	if ok, err := parsed.Eval(scope); err != nil || !ok {
		t.Fatalf("digits eval = %v, %v", ok, err)
	}
	scope.Set("phone", "abc")
	if ok, err := parsed.Eval(scope); err != nil || ok {
		t.Fatalf("letters eval = %v, %v", ok, err)
	}
}

func TestExpressionEqualityKeepsStringsExact(t *testing.T) {
	cases := []struct {
		expr  string
		value string
		want  bool
	}{
		{`account == "1"`, "001", false},
		{`account != "1"`, "001", true},
		{`account == "001"`, "001", true},
		{`account == "1"`, " 1", false},
		{`[1, 2] == [1, 2]`, "", true},
		{`[1] == [2]`, "", false},
		{`[1] in [[1], [2]]`, "", true},
	}
	for _, tc := range cases {
		parsed, err := ParseExpression(tc.expr)
		if err != nil {
			t.Fatalf("%s: %v", tc.expr, err)
		}
		scope := NewScope(CallAttributes{})
		scope.Set("account", tc.value)
		got, err := parsed.Eval(scope)
		if err != nil || got != tc.want {
			t.Fatalf("%s with %q = %v, %v; want %v", tc.expr, tc.value, got, err, tc.want)
		}
	}
}

func TestExpressionLongAccountNumbersStayExact(t *testing.T) {
	parsed, err := ParseExpression(`account == "9007199254740993"`)
	if err != nil {
		t.Fatal(err)
	}
	scope := NewScope(CallAttributes{})
	scope.Set("account", "9007199254740992")
	if ok, err := parsed.Eval(scope); err != nil || ok {
		t.Fatalf("long account eval = %v, %v", ok, err)
	}
}
