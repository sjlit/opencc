package calendar

import (
	"testing"
	"time"
)

func TestEvaluateWeeklyAndCrossMidnight(t *testing.T) {
	rules := `{"weekly":[{"weekday":1,"start":"09:00","end":"18:00"},{"weekday":1,"start":"22:00","end":"02:00"}]}`
	loc := time.Local
	cases := []struct {
		at   time.Time
		want bool
	}{
		{time.Date(2026, 12, 21, 10, 0, 0, 0, loc), true},  // Monday inside day range
		{time.Date(2026, 12, 21, 18, 0, 0, 0, loc), false}, // end is exclusive
		{time.Date(2026, 12, 21, 23, 0, 0, 0, loc), true},  // evening part of cross-midnight
		{time.Date(2026, 12, 22, 1, 0, 0, 0, loc), true},   // Tuesday after midnight belongs to Monday's range
		{time.Date(2026, 12, 22, 2, 0, 0, 0, loc), false},  // cross-midnight end is exclusive
		{time.Date(2026, 12, 22, 10, 0, 0, 0, loc), false}, // Tuesday has no rule
	}
	for _, tc := range cases {
		got, err := Evaluate(rules, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("Evaluate(%s) = %v, want %v", tc.at, got, tc.want)
		}
	}
}

func TestEvaluateExceptions(t *testing.T) {
	rules := `{
	  "weekly":[{"weekday":1,"start":"09:00","end":"18:00"},{"weekday":6,"start":"09:00","end":"12:00"}],
	  "exceptions":[
	    {"date":"2026-12-21","closed":true},
	    {"date":"2026-12-26","closed":false,"ranges":[{"start":"10:00","end":"12:00"}]},
	    {"start_date":"2026-12-28","end_date":"2026-12-31","closed":true}
	  ]
	}`
	loc := time.Local
	cases := []struct {
		at   time.Time
		want bool
	}{
		{time.Date(2026, 12, 21, 10, 0, 0, 0, loc), false}, // closed holiday overrides weekly
		{time.Date(2026, 12, 26, 9, 30, 0, 0, loc), false}, // Saturday weekly open, but exception opens only 10-12
		{time.Date(2026, 12, 26, 10, 30, 0, 0, loc), true}, // exception range open
		{time.Date(2026, 12, 29, 10, 0, 0, 0, loc), false}, // closed date range
	}
	for _, tc := range cases {
		got, err := Evaluate(rules, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("Evaluate(%s) = %v, want %v", tc.at, got, tc.want)
		}
	}
}

func TestRulesValidation(t *testing.T) {
	invalid := []string{
		`{"weekly":[{"weekday":0,"start":"09:00","end":"18:00"}]}`,
		`{"weekly":[{"weekday":1,"start":"18:00","end":"18:00"}]}`,
		`{"weekly":[{"weekday":1,"start":"9","end":"18:00"}]}`,
		`{"exceptions":[{"date":"2026-02-30","closed":true}]}`,
		`{"exceptions":[{"start_date":"2026-12-31","end_date":"2026-12-01","closed":true}]}`,
		`{"exceptions":[{"date":"2026-12-01","start_date":"2026-12-01","closed":true}]}`,
		`{"exceptions":[{"date":"2026-12-01","closed":false,"ranges":[{"start":"18:00","end":"09:00"}]}]}`,
		`not json`,
	}
	for _, raw := range invalid {
		if err := ValidateRules(raw); err == nil {
			t.Fatalf("rules %s accepted, want validation error", raw)
		}
	}
	if err := ValidateRules(`{"weekly":[],"exceptions":[{"date":"2026-12-01","closed":true}]}`); err != nil {
		t.Fatalf("valid rules rejected: %v", err)
	}
}
