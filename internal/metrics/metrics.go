// Package metrics provides a tiny in-process metrics registry. It deliberately
// avoids external dependencies: the service exposes Prometheus text format
// counters, gauges and histograms for local operations and load tests.
package metrics

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultDurationBuckets are sensible upper bounds (in seconds) for latency
// histograms. Callers can pass explicit buckets when a distribution needs a
// different range; nil selects these defaults.
var DefaultDurationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// Histogram collects observations into fixed buckets and tracks sum/count.
type Histogram struct {
	buckets []float64

	mutex  sync.Mutex
	counts []uint64
	sum    float64
	count  uint64
}

func newHistogram(buckets []float64) *Histogram {
	if len(buckets) == 0 {
		buckets = DefaultDurationBuckets
	}
	sorted := append([]float64(nil), buckets...)
	sort.Float64s(sorted)
	return &Histogram{
		buckets: sorted,
		counts:  make([]uint64, len(sorted)),
	}
}

// ObserveDuration records a duration in seconds on the histogram.
func (h *Histogram) ObserveDuration(d time.Duration) {
	if h == nil {
		return
	}
	h.Observe(d.Seconds())
}

// Observe records one value. NaN observations are ignored; each bucket count
// is cumulative (the number of observations <= that upper bound).
func (h *Histogram) Observe(value float64) {
	if h == nil || math.IsNaN(value) {
		return
	}
	h.mutex.Lock()
	h.count++
	h.sum += value
	for i, upper := range h.buckets {
		if value <= upper {
			h.counts[i]++
		}
	}
	h.mutex.Unlock()
}

type histogramSnapshot struct {
	buckets []float64
	counts  []uint64
	sum     float64
	count   uint64
}

func (h *Histogram) snapshot() histogramSnapshot {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return histogramSnapshot{
		buckets: append([]float64(nil), h.buckets...),
		counts:  append([]uint64(nil), h.counts...),
		sum:     h.sum,
		count:   h.count,
	}
}

// Registry owns all metrics of one process. The zero value is not usable; use
// NewRegistry or the package-level helpers.
type Registry struct {
	mutex      sync.RWMutex
	counters   map[string]*atomic.Uint64
	gauges     map[string]*atomic.Int64
	funcs      map[string]func() int64
	histograms map[string]*histEntry
}

type histEntry struct {
	name   string
	labels map[string]string
	key    string
	hist   *Histogram
}

func NewRegistry() *Registry {
	return &Registry{
		counters:   make(map[string]*atomic.Uint64),
		gauges:     make(map[string]*atomic.Int64),
		funcs:      make(map[string]func() int64),
		histograms: make(map[string]*histEntry),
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

// HistogramSeries returns the histogram series for name+labels, creating it
// with buckets on first use. A nil slice uses DefaultDurationBuckets.
func HistogramSeries(name string, labels map[string]string, buckets []float64) *Histogram {
	return defaultRegistry.HistogramSeries(name, labels, buckets)
}

// Observe records one observation on a histogram series.
func Observe(name string, labels map[string]string, value float64) {
	defaultRegistry.HistogramSeries(name, labels, nil).Observe(value)
}

// ObserveDuration records a duration in seconds on a histogram series.
func ObserveDuration(name string, labels map[string]string, duration time.Duration) {
	defaultRegistry.HistogramSeries(name, labels, nil).Observe(duration.Seconds())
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

func (r *Registry) HistogramSeries(name string, labels map[string]string, buckets []float64) *Histogram {
	key := metricKey(name, labels)
	r.mutex.RLock()
	entry := r.histograms[key]
	r.mutex.RUnlock()
	if entry != nil {
		return entry.hist
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if entry = r.histograms[key]; entry != nil {
		return entry.hist
	}
	copied := make(map[string]string, len(labels))
	for k, v := range labels {
		copied[k] = v
	}
	entry = &histEntry{
		name:   name,
		labels: copied,
		key:    key,
		hist:   newHistogram(buckets),
	}
	r.histograms[key] = entry
	return entry.hist
}

// Observe records one observation on a histogram series.
func (r *Registry) Observe(name string, labels map[string]string, value float64) {
	r.HistogramSeries(name, labels, nil).Observe(value)
}

// ObserveDuration records a duration in seconds on a histogram series.
func (r *Registry) ObserveDuration(name string, labels map[string]string, duration time.Duration) {
	r.HistogramSeries(name, labels, nil).Observe(duration.Seconds())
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
	type seriesSnapshot struct {
		name   string
		key    string
		labels map[string]string
		snap   histogramSnapshot
	}
	type row struct {
		order string
		text  string
	}
	type family struct {
		kind string
		rows []row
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
	histograms := make([]seriesSnapshot, 0, len(r.histograms))
	for key, entry := range r.histograms {
		labels := make(map[string]string, len(entry.labels))
		for k, v := range entry.labels {
			labels[k] = v
		}
		histograms = append(histograms, seriesSnapshot{
			name:   entry.name,
			key:    key,
			labels: labels,
			snap:   entry.hist.snapshot(),
		})
	}
	r.mutex.RUnlock()

	// Evaluate callbacks after releasing the registry lock: a callback may be
	// slow or may touch the registry itself. The function values are immutable
	// once registered, so retaining them outside the lock is safe.
	for _, f := range funcs {
		samples = append(samples, sample{key: f.key, kind: "gauge", value: f.fn()})
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].key < samples[j].key })

	families := make(map[string]*family)
	addRow := func(base, kind, order, text string) {
		fam := families[base]
		if fam == nil {
			fam = &family{kind: kind}
			families[base] = fam
		}
		fam.rows = append(fam.rows, row{order: order, text: text})
	}
	for _, s := range samples {
		addRow(baseName(s.key), s.kind, s.key, fmt.Sprintf("%s %d", s.key, s.value))
	}
	for _, hs := range histograms {
		base := hs.name
		for i, upper := range hs.snap.buckets {
			le := strconv.FormatFloat(upper, 'g', -1, 64)
			labels := formatLabels(hs.labels, "le", le)
			addRow(base, "histogram", fmt.Sprintf("%s|%04d", hs.key, i),
				fmt.Sprintf("%s_bucket%s %d", base, labels, hs.snap.counts[i]))
		}
		infLabels := formatLabels(hs.labels, "le", "+Inf")
		addRow(base, "histogram", fmt.Sprintf("%s|%04d", hs.key, len(hs.snap.buckets)),
			fmt.Sprintf("%s_bucket%s %d", base, infLabels, hs.snap.count))
		labels := formatLabels(hs.labels, "", "")
		addRow(base, "histogram", fmt.Sprintf("%s|%04d", hs.key, len(hs.snap.buckets)+1),
			fmt.Sprintf("%s_sum%s %s", base, labels, strconv.FormatFloat(hs.snap.sum, 'g', -1, 64)))
		addRow(base, "histogram", fmt.Sprintf("%s|%04d", hs.key, len(hs.snap.buckets)+2),
			fmt.Sprintf("%s_count%s %d", base, labels, hs.snap.count))
	}

	names := make([]string, 0, len(families))
	for name := range families {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fam := families[name]
		sort.Slice(fam.rows, func(i, j int) bool { return fam.rows[i].order < fam.rows[j].order })
		if _, err := fmt.Fprintf(w, "# TYPE %s %s\n", name, fam.kind); err != nil {
			return err
		}
		for _, r := range fam.rows {
			if _, err := fmt.Fprintln(w, r.text); err != nil {
				return err
			}
		}
	}
	return nil
}

func metricKey(name string, labels map[string]string) string {
	if len(labels) == 0 {
		return name
	}
	return name + formatLabels(labels, "", "")
}

func formatLabels(labels map[string]string, extraKey, extraValue string) string {
	if len(labels) == 0 && extraKey == "" {
		return ""
	}
	keys := make([]string, 0, len(labels)+1)
	for key := range labels {
		keys = append(keys, key)
	}
	if extraKey != "" {
		if _, exists := labels[extraKey]; !exists {
			keys = append(keys, extraKey)
		}
	}
	sort.Strings(keys)
	var builder strings.Builder
	builder.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			builder.WriteByte(',')
		}
		value := labels[key]
		if key == extraKey {
			value = extraValue
		}
		builder.WriteString(key)
		builder.WriteString(`="`)
		builder.WriteString(escapeLabel(value))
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

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func escapeLabel(value string) string {
	if !strings.ContainsAny(value, "\\\"\n") {
		return value
	}
	return labelEscaper.Replace(value)
}
