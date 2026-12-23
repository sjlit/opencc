package metrics

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRegistryWritePrometheus(t *testing.T) {
	reg := NewRegistry()
	reg.Counter("test_total", map[string]string{"node": "fs1"}).Add(3)
	reg.Counter("test_total", map[string]string{"node": "fs2"}).Add(1)
	reg.Gauge("test_gauge", nil).Store(7)
	reg.GaugeFunc("test_func", nil, func() int64 { return 9 })

	var buf bytes.Buffer
	if err := reg.WritePrometheus(&buf); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	for _, want := range []string{
		`test_total{node="fs1"} 3`,
		`test_total{node="fs2"} 1`,
		"test_gauge 7",
		"test_func 9",
		"# TYPE test_total counter",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if got := strings.Count(text, "# TYPE test_total counter"); got != 1 {
		t.Fatalf("TYPE line repeated %d times:\n%s", got, text)
	}
}

func TestRegistryConcurrentScrapeAndCreate(t *testing.T) {
	reg := NewRegistry()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			reg.Counter(fmt.Sprintf("concurrent_total_%d", i%16), map[string]string{
				"node": fmt.Sprintf("fs%d", i%4),
			}).Add(1)
			reg.Gauge("concurrent_gauge", nil).Store(int64(i))
		}
	}()
	for i := 0; i < 200; i++ {
		var buf bytes.Buffer
		if err := reg.WritePrometheus(&buf); err != nil {
			t.Fatal(err)
		}
	}
	<-done
}

func TestRegistryHistogramPrometheusFormat(t *testing.T) {
	reg := NewRegistry()
	h := reg.HistogramSeries("test_request_duration_seconds", map[string]string{"route": "GET /x"}, []float64{0.1, 0.5, 1})
	h.Observe(0.05)
	h.Observe(0.3)
	h.Observe(2.0)

	var buf bytes.Buffer
	if err := reg.WritePrometheus(&buf); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	for _, want := range []string{
		"# TYPE test_request_duration_seconds histogram",
		`test_request_duration_seconds_bucket{le="0.1",route="GET /x"} 1`,
		`test_request_duration_seconds_bucket{le="0.5",route="GET /x"} 2`,
		`test_request_duration_seconds_bucket{le="1",route="GET /x"} 2`,
		`test_request_duration_seconds_bucket{le="+Inf",route="GET /x"} 3`,
		`test_request_duration_seconds_sum{route="GET /x"} 2.35`,
		`test_request_duration_seconds_count{route="GET /x"} 3`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if got := strings.Count(text, "# TYPE test_request_duration_seconds histogram"); got != 1 {
		t.Fatalf("TYPE line repeated %d times:\n%s", got, text)
	}
}

func TestRegistryObserveHelpers(t *testing.T) {
	reg := NewRegistry()
	reg.Observe("test_observe_seconds", nil, 0.02)
	reg.ObserveDuration("test_observe_seconds", nil, 30*time.Millisecond)
	var buf bytes.Buffer
	if err := reg.WritePrometheus(&buf); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	if !strings.Contains(text, "test_observe_seconds_count 2") {
		t.Fatalf("unexpected output:\n%s", text)
	}
}

func TestRegistryHistogramConcurrentObserveAndScrape(t *testing.T) {
	reg := NewRegistry()
	h := reg.HistogramSeries("test_concurrent_seconds", nil, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			h.Observe(float64(i) / 1000)
		}
	}()
	for i := 0; i < 100; i++ {
		var buf bytes.Buffer
		if err := reg.WritePrometheus(&buf); err != nil {
			t.Fatal(err)
		}
	}
	<-done
}
