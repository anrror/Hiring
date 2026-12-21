// Package metrics is a small, dependency-free metrics registry that renders the
// Prometheus text exposition format (0.0.4). It is intentionally minimal: the
// process exposes counters for HTTP requests, a latency histogram, and gauges
// for operational state (for example outbox queue depth). No business or
// candidate data is ever used as a label value.
package metrics

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Registry collects metric series. It is safe for concurrent use.
type Registry struct {
	mu         sync.Mutex
	counters   map[string]*series
	gauges     map[string]*series
	histograms map[string]*histogram
}

type series struct {
	labels map[string]string
	value  float64
}

type histogram struct {
	labels  map[string]string
	buckets []float64 // upper bounds, ascending
	counts  []uint64  // per bucket (non-cumulative)
	sum     float64
	count   uint64
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		counters:   map[string]*series{},
		gauges:     map[string]*series{},
		histograms: map[string]*histogram{},
	}
}

// DefaultBuckets are the HTTP latency bucket bounds in seconds.
var DefaultBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func labelKey(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	names := make([]string, 0, len(labels))
	for k := range labels {
		names = append(names, k)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, k := range names {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(labels[k])
		b.WriteByte(0)
	}
	return b.String()
}

func seriesKey(name string, labels map[string]string) string {
	return name + "\x00" + labelKey(labels)
}

// sortedFamilyKeys returns the full series keys for one metric family sorted by
// label key, so output is deterministic.
func sortedFamilyKeys[T any](m map[string]T, name string) []string {
	var keys []string
	for k := range m {
		if strings.HasPrefix(k, name+"\x00") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// Inc increments a counter series by 1.
func (r *Registry) Inc(name string, labels map[string]string) {
	r.AddCounter(name, 1, labels)
}

// AddCounter adds v to a counter series.
func (r *Registry) AddCounter(name string, v float64, labels map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := seriesKey(name, labels)
	s, ok := r.counters[k]
	if !ok {
		s = &series{labels: copyLabels(labels)}
		r.counters[k] = s
	}
	s.value += v
}

// SetGauge sets a gauge series to v.
func (r *Registry) SetGauge(name string, v float64, labels map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := seriesKey(name, labels)
	s, ok := r.gauges[k]
	if !ok {
		s = &series{labels: copyLabels(labels)}
		r.gauges[k] = s
	}
	s.value = v
}

// Observe records v in a histogram series with the given bucket bounds.
func (r *Registry) Observe(name string, v float64, labels map[string]string, buckets []float64) {
	if len(buckets) == 0 {
		buckets = DefaultBuckets
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k := seriesKey(name, labels)
	h, ok := r.histograms[k]
	if !ok {
		cp := append([]float64(nil), buckets...)
		sort.Float64s(cp)
		h = &histogram{labels: copyLabels(labels), buckets: cp, counts: make([]uint64, len(cp))}
		r.histograms[k] = h
	}
	idx := len(h.buckets)
	for i, b := range h.buckets {
		if v <= b {
			idx = i
			break
		}
	}
	if idx == len(h.buckets) {
		// Overflow bucket is rendered with le="+Inf".
	} else {
		h.counts[idx]++
	}
	h.sum += v
	h.count++
}

func copyLabels(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// WritePrometheus writes all series in the Prometheus text exposition format.
func (r *Registry) WritePrometheus(w io.Writer) {
	r.mu.Lock()
	defer r.mu.Unlock()

	writeFamily := func(name, typ, help string) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", name, escapeHelp(help), name, typ)
	}

	// Counters, grouped by metric name and sorted inside the family.
	counterNames := map[string]bool{}
	for k := range r.counters {
		counterNames[k[:strings.IndexByte(k, 0)]] = true
	}
	for _, name := range sortedKeys(counterNames) {
		writeFamily(name, "counter", labelHelp(name))
		for _, k := range sortedFamilyKeys(r.counters, name) {
			s := r.counters[k]
			fmt.Fprintf(w, "%s%s %s\n", name, renderLabels(s.labels), formatFloat(s.value))
		}
	}

	gaugeNames := map[string]bool{}
	for k := range r.gauges {
		gaugeNames[k[:strings.IndexByte(k, 0)]] = true
	}
	for _, name := range sortedKeys(gaugeNames) {
		writeFamily(name, "gauge", labelHelp(name))
		for _, k := range sortedFamilyKeys(r.gauges, name) {
			s := r.gauges[k]
			fmt.Fprintf(w, "%s%s %s\n", name, renderLabels(s.labels), formatFloat(s.value))
		}
	}

	histNames := map[string]bool{}
	for k := range r.histograms {
		histNames[k[:strings.IndexByte(k, 0)]] = true
	}
	for _, name := range sortedKeys(histNames) {
		writeFamily(name, "histogram", labelHelp(name))
		for _, k := range sortedFamilyKeys(r.histograms, name) {
			h := r.histograms[k]
			var cum uint64
			for i, b := range h.buckets {
				cum += h.counts[i]
				labels := withLabel(h.labels, "le", formatFloat(b))
				fmt.Fprintf(w, "%s_bucket%s %d\n", name, renderLabels(labels), cum)
			}
			fmt.Fprintf(w, "%s_bucket%s %d\n", name, renderLabels(withLabel(h.labels, "le", "+Inf")), h.count)
			fmt.Fprintf(w, "%s_sum%s %s\n", name, renderLabels(h.labels), formatFloat(h.sum))
			fmt.Fprintf(w, "%s_count%s %d\n", name, renderLabels(h.labels), h.count)
		}
	}
}

func labelHelp(name string) string {
	switch {
	case strings.HasSuffix(name, "_total"):
		return "Total count for " + name + "."
	case strings.HasSuffix(name, "_seconds"):
		return "Latency observations for " + name + "."
	default:
		return "Value for " + name + "."
	}
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func renderLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	names := make([]string, 0, len(labels))
	for k := range labels {
		names = append(names, k)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteString("=\"")
		b.WriteString(escapeLabelValue(labels[k]))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func withLabel(labels map[string]string, k, v string) map[string]string {
	out := copyLabels(labels)
	if out == nil {
		out = map[string]string{}
	}
	out[k] = v
	return out
}

func escapeLabelValue(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

func escapeHelp(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\\n`)
	return s
}

func formatFloat(v float64) string {
	if math.IsInf(v, 1) {
		return "+Inf"
	}
	if math.IsInf(v, -1) {
		return "-Inf"
	}
	if math.IsNaN(v) {
		return "NaN"
	}
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}
