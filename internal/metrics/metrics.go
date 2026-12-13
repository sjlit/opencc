// Package metrics provides a tiny in-process metrics registry. It deliberately
// avoids external dependencies: the service only needs counters and gauges in
// Prometheus text format for local operations and load tests.
package metrics

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Registry owns all metrics of one process. The zero value is not usable; use
// NewRegistry or the package-level helpers.
type Registry struct {
	mutex    sync.RWMutex
	counters map[string]*atomic.Uint64
	gauges   map[string]*atomic.Int64
	funcs    map[string]func() int64
}

func NewRegistry() *Registry {
	return &Registry{
		counters: make(map[string]*atomic.Uint64),
		gauges:   make(map[string]*atomic.Int64),
		funcs:    make(map[string]func() int64),
	}
}

var defaultRegistry = NewRegistry()

// Default returns the process-wide registry used by the package helpers.
func Default() *Registry { return defaultRegistry }

// Counter returns a monotonically increasing counter. The key is the metric
// name plus optional labels, for example:
//
//	Counter("cdr_dropped_total", map[string]string{"reason": "queue_full"})
func Counter(name string, labels map[string]string) *atomic.Uint64 {
	return defaultRegistry.Counter(name, labels)
}

func Gauge(name string, labels map[string]string) *atomic.Int64 {
	return defaultRegistry.Gauge(name, labels)
}

func GaugeFunc(name string, labels map[string]string, fn func() int64) {
	defaultRegistry.GaugeFunc(name, labels, fn)
}

// RemoveGauge deletes a gauge series, for objects that no longer exist
// (for example a deleted queue's acd_waiting series).
func RemoveGauge(name string, labels map[string]string) {
	defaultRegistry.RemoveGauge(name, labels)
}

func Handler() http.Handler {
	return defaultRegistry.Handler()
}

func WritePrometheus(w io.Writer) error {
	return defaultRegistry.WritePrometheus(w)
}

func (r *Registry) Counter(name string, labels map[string]string) *atomic.Uint64 {
	key := metricKey(name, labels)
	r.mutex.RLock()
	counter := r.counters[key]
	r.mutex.RUnlock()
	if counter != nil {
		return counter
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if counter = r.counters[key]; counter != nil {
		return counter
	}
	counter = &atomic.Uint64{}
	r.counters[key] = counter
	return counter
}

func (r *Registry) Gauge(name string, labels map[string]string) *atomic.Int64 {
	key := metricKey(name, labels)
	r.mutex.RLock()
	gauge := r.gauges[key]
	r.mutex.RUnlock()
	if gauge != nil {
		return gauge
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if gauge = r.gauges[key]; gauge != nil {
		return gauge
	}
	gauge = &atomic.Int64{}
	r.gauges[key] = gauge
	return gauge
}

// GaugeFunc registers a gauge evaluated at scrape time. It is used for values
// owned by a single goroutine, such as a channel length.
func (r *Registry) GaugeFunc(name string, labels map[string]string, fn func() int64) {
	if fn == nil {
		return
	}
	key := metricKey(name, labels)
	r.mutex.Lock()
	r.funcs[key] = fn
	r.mutex.Unlock()
}

// RemoveGauge deletes a gauge series by name and labels.
func (r *Registry) RemoveGauge(name string, labels map[string]string) {
	r.mutex.Lock()
	delete(r.gauges, metricKey(name, labels))
	r.mutex.Unlock()
}

func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = r.WritePrometheus(w)
	})
}

// WritePrometheus renders all metrics sorted by key so scrapes are stable.
func (r *Registry) WritePrometheus(w io.Writer) error {
	type sample struct {
		key   string
		kind  string
		value int64
	}
	type gaugeFunc struct {
		key string
		fn  func() int64
	}

	r.mutex.RLock()
	samples := make([]sample, 0, len(r.counters)+len(r.gauges)+len(r.funcs))
	funcs := make([]gaugeFunc, 0, len(r.funcs))
	for key, counter := range r.counters {
		samples = append(samples, sample{key: key, kind: "counter", value: int64(counter.Load())})
	}
	for key, gauge := range r.gauges {
		samples = append(samples, sample{key: key, kind: "gauge", value: gauge.Load()})
	}
	for key, fn := range r.funcs {
		funcs = append(funcs, gaugeFunc{key: key, fn: fn})
	}
	r.mutex.RUnlock()

	// Evaluate callbacks after releasing the registry lock: a callback may be
	// slow or may touch the registry itself. The function values are immutable
	// once registered, so retaining them outside the lock is safe.
	for _, f := range funcs {
		samples = append(samples, sample{key: f.key, kind: "gauge", value: f.fn()})
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].key < samples[j].key })

	seen := make(map[string]struct{}, len(samples))
	for _, sample := range samples {
		base := baseName(sample.key)
		if _, ok := seen[base]; !ok {
			if _, err := fmt.Fprintf(w, "# TYPE %s %s\n", base, sample.kind); err != nil {
				return err
			}
			seen[base] = struct{}{}
		}
		if _, err := fmt.Fprintf(w, "%s %d\n", sample.key, sample.value); err != nil {
			return err
		}
	}
	return nil
}

func metricKey(name string, labels map[string]string) string {
	if len(labels) == 0 {
		return name
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	builder.WriteString(name)
	builder.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString(key)
		builder.WriteString(`="`)
		builder.WriteString(escapeLabel(labels[key]))
		builder.WriteByte('"')
	}
	builder.WriteByte('}')
	return builder.String()
}

func baseName(key string) string {
	if idx := strings.IndexByte(key, '{'); idx > 0 {
		return key[:idx]
	}
	return key
}

func escapeLabel(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return replacer.Replace(value)
}
