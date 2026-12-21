package metrics

import (
	"strings"
	"testing"
)

func TestPrometheusExposition(t *testing.T) {
	reg := NewRegistry()
	reg.Inc("ios_http_requests_total", map[string]string{"method": "GET", "route": "/api/jobs", "status": "200"})
	reg.Inc("ios_http_requests_total", map[string]string{"method": "GET", "route": "/api/jobs", "status": "200"})
	reg.Inc("ios_http_requests_total", map[string]string{"method": "POST", "route": "/api/jobs", "status": "500"})
	reg.SetGauge("ios_outbox_pending", 7, nil)
	reg.Observe("ios_http_request_duration_seconds", 0.02, map[string]string{"method": "GET", "route": "/api/jobs"}, []float64{0.01, 0.05, 0.1})
	reg.Observe("ios_http_request_duration_seconds", 0.2, map[string]string{"method": "GET", "route": "/api/jobs"}, []float64{0.01, 0.05, 0.1})
	var b strings.Builder
	reg.WritePrometheus(&b)
	out := b.String()

	for _, want := range []string{
		"# TYPE ios_http_requests_total counter",
		`ios_http_requests_total{method="GET",route="/api/jobs",status="200"} 2`,
		`ios_http_requests_total{method="POST",route="/api/jobs",status="500"} 1`,
		"# TYPE ios_outbox_pending gauge",
		"ios_outbox_pending 7",
		"# TYPE ios_http_request_duration_seconds histogram",
		`ios_http_request_duration_seconds_bucket{le="0.01",method="GET",route="/api/jobs"} 0`,
		`ios_http_request_duration_seconds_bucket{le="0.05",method="GET",route="/api/jobs"} 1`,
		`ios_http_request_duration_seconds_bucket{le="+Inf",method="GET",route="/api/jobs"} 2`,
		`ios_http_request_duration_seconds_sum{method="GET",route="/api/jobs"} 0.22`,
		`ios_http_request_duration_seconds_count{method="GET",route="/api/jobs"} 2`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("exposition missing %q\n%s", want, out)
		}
	}
	// Label values with quotes/newlines are escaped.
	out2 := &strings.Builder{}
	reg2 := NewRegistry()
	reg2.SetGauge("x", 1, map[string]string{"bad": "a\"b\nc"})
	reg2.WritePrometheus(out2)
	if !strings.Contains(out2.String(), `bad="a\"b\nc"`) {
		t.Errorf("label escaping missing: %s", out2.String())
	}
}

func TestDefaultBucketsSorted(t *testing.T) {
	reg := NewRegistry()
	// Unsorted buckets supplied by caller must be sorted internally.
	reg.Observe("h", 0.03, nil, []float64{0.1, 0.05, 0.01})
	var b strings.Builder
	reg.WritePrometheus(&b)
	out := b.String()
	i1 := strings.Index(out, `le="0.01"`)
	i5 := strings.Index(out, `le="0.05"`)
	i10 := strings.Index(out, `le="0.1"`)
	if !(i1 < i5 && i5 < i10) {
		t.Errorf("buckets not sorted: %s", out)
	}
	if !strings.Contains(out, `h_bucket{le="0.05"} 1`) {
		t.Errorf("cumulative bucket wrong: %s", out)
	}
}
