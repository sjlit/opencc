package metrics

import "testing"

func TestEscapeLabel(t *testing.T) {
	cases := map[string]string{
		"plain":        "plain",
		"a\"b":         `a\"b`,
		`a\b`:          `a\\b`,
		"line\nbreak":  `line\nbreak`,
		"队列-1":         "队列-1",
		"mixed \"\\\n": "mixed \\\"\\\\\\n",
	}
	for input, want := range cases {
		if got := escapeLabel(input); got != want {
			t.Fatalf("escapeLabel(%q) = %q, want %q", input, got, want)
		}
	}
}

func BenchmarkEscapeLabelPlain(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = escapeLabel("example.com")
	}
}
