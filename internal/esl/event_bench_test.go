package esl

import (
	"strings"
	"testing"
)

var benchmarkEventBody = func() []byte {
	var b strings.Builder
	headers := []string{
		"Event-Name: CHANNEL_ANSWER",
		"Unique-ID: 7d1b0c4e-1d6c-4a5d-9f4a-1d6c4a5d9f4a",
		"Event-Date-Timestamp: 1700000000000000",
		"variable_cc_call_id: call-1",
		"variable_cc_domain: example.com",
		"variable_domain_name: example.com",
		"Caller-Caller-ID-Number: 1000",
		"Caller-Destination-Number: 2000",
		"Call-Direction: inbound",
	}
	for i := 0; i < 40; i++ {
		headers = append(headers, "variable_sip_h_X-Custom-Header-"+strings.Repeat("A", 4)+": value-"+strings.Repeat("x", 24))
	}
	for _, h := range headers {
		b.WriteString(h)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}()

func BenchmarkParsePlainEvent(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = parsePlainEvent(benchmarkEventBody)
	}
}

func BenchmarkEventGetMissing(b *testing.B) {
	event := parsePlainEvent(benchmarkEventBody)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if event.Get("variable_cc_device_number") != "" {
			b.Fatal("unexpected value")
		}
	}
}
