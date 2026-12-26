package ivr

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeCalendarResolver struct {
	open  bool
	found bool
	err   error
	name  string
	at    time.Time
}

func (f *fakeCalendarResolver) CalendarOpen(_ string, name string, at time.Time) (bool, bool, error) {
	f.name = name
	f.at = at
	return f.open, f.found, f.err
}

type fakeCallerListResolver struct {
	members map[string]bool
	found   bool
	err     error
}

func (f *fakeCallerListResolver) InCallerList(_ string, _ string, number string) (bool, bool, error) {
	return f.members[number], f.found, f.err
}

func scheduleTestFlow() string {
	return `{"id":"t","name":"t","version":1,"start":"s",
	 "nodes":[
	  {"id":"s","runnable":"schedule","arguments":{"calendar":"work"},
	   "transitions":[{"result":"@open","next":"bye"},{"result":"@closed","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`
}

func TestScheduleNodeRoutesByCalendar(t *testing.T) {
	cases := []struct {
		name    string
		resolve fakeCalendarResolver
		want    string
	}{
		{"open", fakeCalendarResolver{open: true, found: true}, "s:@open bye:@hangup"},
		{"closed", fakeCalendarResolver{open: false, found: true}, "s:@closed bye:@hangup"},
		{"missing", fakeCalendarResolver{found: false}, "s:@error bye:@hangup"},
		{"error", fakeCalendarResolver{found: true, err: errors.New("boom")}, "s:@error bye:@hangup"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolver := tc.resolve
			h := newFlowHarness(t, WithCalendarResolver(&resolver))
			h.call(mustCompile(t, scheduleTestFlow()))
			assertResults(t, h, tc.want)
			if resolver.name != "work" {
				t.Fatalf("calendar name = %q, want work", resolver.name)
			}
		})
	}
}

func TestInListExpression(t *testing.T) {
	scope := NewScope(CallAttributes{Domain: testDomain, CallerNumber: "13800138000"})
	scope.SetCallerListResolver(&fakeCallerListResolver{members: map[string]bool{"13800138000": true}, found: true})
	parsed, err := ParseExpression(`in_list("vip")`)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := parsed.Eval(scope); err != nil || !ok {
		t.Fatalf("in_list member = %v, %v", ok, err)
	}
	if refs := parsed.ListRefs(); len(refs) != 1 || refs[0] != "vip" {
		t.Fatalf("list refs = %v", refs)
	}
	if refs := ExpressionListRefs(`in_list("vip") and call.caller_number != ""`); len(refs) != 1 || refs[0] != "vip" {
		t.Fatalf("ExpressionListRefs = %v", refs)
	}

	scope.SetCallerListResolver(&fakeCallerListResolver{members: map[string]bool{}, found: true})
	if ok, err := parsed.Eval(scope); err != nil || ok {
		t.Fatalf("in_list non-member = %v, %v", ok, err)
	}
	scope.SetCallerListResolver(&fakeCallerListResolver{found: false})
	if _, err := parsed.Eval(scope); err == nil {
		t.Fatal("missing caller list did not fail evaluation")
	}

	for _, text := range []string{
		`in_list()`, `in_list("a","b")`, `in_list(variable)`, `in_list("")`,
		`in_list("bad name")`, `in_list("bad/name")`,
		`in_list("` + strings.Repeat("a", 65) + `")`,
	} {
		if _, err := ParseExpression(text); err == nil {
			t.Fatalf("expression %q accepted", text)
		}
	}
}
