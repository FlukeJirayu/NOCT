package check

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMetric(t *testing.T) {
	page := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != userAgent || !strings.HasPrefix(r.Header.Get("Accept"), "text/plain") {
			w.WriteHeader(http.StatusBadRequest)
		}
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()
	h := NewHTTP()

	const three = "m{gpu=\"0\"} 1\nm{gpu=\"1\"} 2\nm{gpu=\"2\"} 6\n"
	const badLine1 = "not Prometheus text format (line 1)"
	huge := formatValue(1e308)
	type labels = map[string]string
	for _, tc := range []struct {
		name string
		page string
		cfg  MetricConfig // metric m, max, gt 100 when unset
		ok   bool
		msg  string
	}{
		// Values
		{"comments, blank lines and CRLF", "# HELP m x\r\n# TYPE m gauge\r\n\r\n  \t\r\n  # m 7\r\nm 5\r\n", MetricConfig{}, true, "m = 5 (limit > 100)"},
		{"no final newline", "a 1\nm 5", MetricConfig{}, true, "m = 5 (limit > 100)"},
		{"timestamp", "m 5 1700000000000\n", MetricConfig{}, true, "m = 5 (limit > 100)"},
		{"exemplar", "m{a=\"b\"} 5 # {trace=\"x\"} 9\n", MetricConfig{}, true, "m = 5 (limit > 100)"},
		{"spaces and tabs", " \tm \t { a = \"b\" , c=\"d\" }\t 5 \t 1\n", MetricConfig{Labels: labels{"a": "b", "c": "d"}}, true, "m = 5 (limit > 100)"},
		{"+Inf", "m +Inf\n", MetricConfig{}, false, "m = +Inf (limit > 100)"},
		{"-Inf", "m -Inf\n", MetricConfig{}, true, "m = -Inf (limit > 100)"},
		{"no exponent", "m 1.7179869184e+10\n", MetricConfig{Op: LT, Threshold: 1 << 30}, true, "m = 17179869184 (limit < 1073741824)"},
		// Labels
		{"escapes", `m{a="q\"b\\s\nn"} 5`, MetricConfig{Labels: labels{"a": "q\"b\\s\nn"}}, true, "m = 5 (limit > 100)"},
		{"punctuation in a value", `m{a="x,y}{=# ",b="c"} 5`, MetricConfig{Labels: labels{"a": "x,y}{=# ", "b": "c"}}, true, "m = 5 (limit > 100)"},
		{"trailing comma", `m{a="b",} 5`, MetricConfig{Labels: labels{"a": "b"}}, true, "m = 5 (limit > 100)"},
		{"empty braces", "m{} 5", MetricConfig{}, true, "m = 5 (limit > 100)"},
		{"one label", three, MetricConfig{Labels: labels{"gpu": "1"}}, true, "m = 2 (limit > 100)"},
		{"both labels must match", "m{a=\"1\",b=\"1\"} 1\nm{a=\"1\",b=\"2\"} 2\nm{a=\"2\",b=\"2\"} 3\n", MetricConfig{Labels: labels{"a": "1", "b": "2"}}, true, "m = 2 (limit > 100)"},
		{"a missing label is empty", "m{a=\"1\"} 1\nm 2\n", MetricConfig{Labels: labels{"a": ""}}, true, "m = 2 (limit > 100)"},
		// Names
		{"no prefix match", "m_total 7\nm 5\nm:x 8\n", MetricConfig{}, true, "m = 5 (limit > 100)"},
		{"histogram bucket", "x_bucket{le=\"1\"} 3\nx_bucket{le=\"+Inf\"} 9\nx_sum 4\nx_count 9\n", MetricConfig{Metric: "x_bucket", Labels: labels{"le": "+Inf"}}, true, "x_bucket = 9 (limit > 100)"},
		{"histogram count", "x_bucket{le=\"1\"} 3\nx_sum 4\nx_count 9\n", MetricConfig{Metric: "x_count"}, true, "x_count = 9 (limit > 100)"},
		{"summary quantile", "x{quantile=\"0.5\"} 1\nx{quantile=\"0.99\"} 2\n", MetricConfig{Metric: "x", Labels: labels{"quantile": "0.99"}}, true, "x = 2 (limit > 100)"},
		// Aggregates
		{"max", three, MetricConfig{Aggregate: Max}, true, "m = 6 (limit > 100), max of 3 series"},
		{"min", three, MetricConfig{Aggregate: Min}, true, "m = 1 (limit > 100), min of 3 series"},
		{"sum", three, MetricConfig{Aggregate: Sum}, true, "m = 9 (limit > 100), sum of 3 series"},
		{"avg", three, MetricConfig{Aggregate: Avg}, true, "m = 3 (limit > 100), avg of 3 series"},
		{"NaN skipped", three + "m NaN\n", MetricConfig{Aggregate: Avg}, true, "m = 3 (limit > 100), avg of 3 series"},
		{"only NaN", "m{a=\"1\"} NaN\nm NaN\n", MetricConfig{}, false, "m has no value (NaN)"},
		{"sum passes the largest number on the way", "m 1e308\nm 1e308\nm -1e308\n", MetricConfig{Aggregate: Sum, Op: LT}, true, "m = " + huge + " (limit < 100), sum of 3 series"},
		{"avg of a sum that is too large", "m 1e308\nm 1e308\n", MetricConfig{Aggregate: Avg, Op: LT}, true, "m = " + huge + " (limit < 100), avg of 2 series"},
		{"avg with an infinity", "m +Inf\nm 5\n", MetricConfig{Aggregate: Avg}, false, "m = +Inf (limit > 100), avg of 2 series"},
		{"fractions", "m 0.1\nm 0.2\n", MetricConfig{Aggregate: Sum}, true, "m = 0.30000000000000004 (limit > 100), sum of 2 series"},
		{"negative max", "m -3\nm -2\n", MetricConfig{}, true, "m = -2 (limit > 100), max of 2 series"},
		{"positive min", "m 3\nm 2\n", MetricConfig{Aggregate: Min}, true, "m = 2 (limit > 100), min of 2 series"},
		{"infinities cancel out", "m{a=\"1\"} +Inf\nm -Inf\n", MetricConfig{Aggregate: Sum}, false, "m has no value (NaN)"},
		// Threshold
		{"gt above", "m 85.6", MetricConfig{Threshold: 85.5}, false, "m = 85.6 (limit > 85.5)"},
		{"gt equal", "m 85.5", MetricConfig{Threshold: 85.5}, true, "m = 85.5 (limit > 85.5)"},
		{"gt below", "m 85.4", MetricConfig{Threshold: 85.5}, true, "m = 85.4 (limit > 85.5)"},
		{"lt above", "m 1", MetricConfig{Op: LT, Threshold: -0.5}, true, "m = 1 (limit < -0.5)"},
		{"lt equal", "m -0.5", MetricConfig{Op: LT, Threshold: -0.5}, true, "m = -0.5 (limit < -0.5)"},
		{"lt below", "m -1", MetricConfig{Op: LT, Threshold: -0.5}, false, "m = -1 (limit < -0.5)"},
		// Failures
		{"nothing matches", three, MetricConfig{Metric: "x"}, false, "no series matches x"},
		{"no label matches", three, MetricConfig{Labels: labels{"gpu": "9", "a": "b"}}, false, `no series matches m{a="b",gpu="9"}`},
		{"a long filter is cut", three, MetricConfig{Labels: labels{"a": strings.Repeat("é", 500)}}, false, `no series matches m{a="` + strings.Repeat("é", maxMessage-23) + "…"},
		{"empty page", "", MetricConfig{}, false, "no series matches m"},
		{"HTML", "<!doctype html>\nm 5", MetricConfig{}, false, badLine1},
		{"JSON", `{"m": 5}`, MetricConfig{}, false, badLine1},
		{"plain text", "secret", MetricConfig{}, false, badLine1},
		{"bad value", "a 1\nm secret\nm 5", MetricConfig{}, false, "not Prometheus text format (line 2)"},
		{"no value", `m{a="b"}`, MetricConfig{}, false, badLine1},
		{"unclosed value", `m{a="b} 5`, MetricConfig{}, false, badLine1},
		{"unclosed labels", `m{a="b" 5`, MetricConfig{}, false, badLine1},
		{"unquoted label", `m{a=b} 5`, MetricConfig{}, false, badLine1},
		{"lone comma", `m{,} 5`, MetricConfig{}, false, badLine1},
		{"64 KiB line", "m 5\na{b=\"" + strings.Repeat("x", 64<<10) + "\"} 1\n", MetricConfig{}, false, "line 2 is longer than 64 KiB"},
		{"64 KiB comment", "# HELP m " + strings.Repeat("x", 65_531) + "\nm 5\n", MetricConfig{}, false, "line 1 is longer than 64 KiB"},
		{"just under 64 KiB", "# HELP m " + strings.Repeat("x", 65_526) + "\nm 5\n", MetricConfig{}, true, "m = 5 (limit > 100)"},
	} {
		page = tc.page
		cfg := tc.cfg
		cfg.URL = srv.URL
		if cfg.Metric == "" {
			cfg.Metric = "m"
		}
		if cfg.Aggregate == "" {
			cfg.Aggregate = Max
		}
		if cfg.Op == "" {
			cfg.Op = GT
		}
		if cfg.Threshold == 0 {
			cfg.Threshold = 100
		}
		got := h.Metric(context.Background(), cfg, 5*time.Second)
		if got.OK != tc.ok || got.Message != tc.msg || got.ResponseMs == nil {
			t.Errorf("%s = %v %q (ms %v), want %v %q", tc.name, got.OK, got.Message, got.ResponseMs, tc.ok, tc.msg)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type readFunc func([]byte) (int, error)

func (f readFunc) Read(b []byte) (int, error) { return f(b) }

// The largest page has 2 million series. A check must not hold them all: many can run at once.
func TestMetricMemory(t *testing.T) {
	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	page := strings.Repeat("m 1\n", maxMetrics/4)
	var before, after uint64
	h := NewHTTP()
	h.direct.RegisterProtocol("test", roundTripFunc(func(*http.Request) (*http.Response, error) {
		before = heap()
		end := readFunc(func([]byte) (int, error) { // the check has read every series but not judged them
			after = heap()
			return 0, io.EOF
		})
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(io.MultiReader(strings.NewReader(page), end))}, nil
	}))
	got := h.Metric(context.Background(), MetricConfig{URL: "test://x", Metric: "m", Aggregate: Max, Op: GT, Threshold: 100}, time.Minute)
	if want := "m = 1 (limit > 100), max of 2097152 series"; got.Message != want {
		t.Errorf("message = %q, want %q", got.Message, want)
	}
	if grown := int64(after) - int64(before); grown > 2<<20 { //nolint:gosec // heap sizes fit
		t.Errorf("a check holds %d KiB after reading the page", grown>>10)
	}
	runtime.KeepAlive(page)
}

func TestMetricResponseFailures(t *testing.T) {
	big := "m 5\n" + strings.Repeat("filler 1\n", maxMetrics/9+1)
	mux := http.NewServeMux()
	mux.HandleFunc("/404", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte("m 5\n"))
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(big)) })
	mux.HandleFunc("/limit", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("m 5\n" + strings.Repeat("#comment line 15\n", (maxMetrics-4)/17) + strings.Repeat("\n", (maxMetrics-4)%17)))
	})
	mux.HandleFunc("/gzip", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		_, _ = z.Write([]byte(big))
		_ = z.Close()
	})
	// Both send a good value and half a line, then stop.
	mux.HandleFunc("/cut", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte("m 5\nsecret"))
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("m 5\nsecret"))
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", http.StatusFound) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := NewHTTP()
	if h.direct.Proxy != nil { // Go never proxies loopback, so a request here would prove nothing
		t.Error("metric checks go through a proxy")
	}
	for _, tc := range []struct {
		url     string
		timeout time.Duration
		msg     string // part of the message; "" = up
		ms      bool
	}{
		{srv.URL + "/limit", 10 * time.Second, "", true},
		{srv.URL + "/404", 5 * time.Second, "HTTP 404 - Not Found", true},
		{srv.URL + "/big", 10 * time.Second, "response is larger than 8 MiB", false},
		{srv.URL + "/gzip", 10 * time.Second, "response is larger than 8 MiB", false},
		{srv.URL + "/cut", 5 * time.Second, "unexpected EOF", false},
		{srv.URL + "/slow", 200 * time.Millisecond, "timeout after 200ms", false},
		{srv.URL + "/loop", 5 * time.Second, "stopped after 10 redirects", false},
		{"http://127.0.0.1:1/token", 5 * time.Second, "refused", false},
		{"http://token\x7f/", 5 * time.Second, "invalid", false},
	} {
		got := h.Metric(context.Background(), MetricConfig{URL: tc.url, Metric: "m", Aggregate: Max, Op: GT, Threshold: 100}, tc.timeout)
		if got.OK != (tc.msg == "") || !strings.Contains(got.Message, tc.msg) || (got.ResponseMs != nil) != tc.ms {
			t.Errorf("%q = %v %q (ms %v), want %q", tc.url, got.OK, got.Message, got.ResponseMs, tc.msg)
		}
		if strings.Contains(got.Message, "http://") || strings.Contains(got.Message, "token") || strings.Contains(got.Message, "secret") {
			t.Errorf("%q: message leaks the URL or the body: %q", tc.url, got.Message)
		}
	}
}

func TestMetricTarget(t *testing.T) {
	for op, want := range map[string]string{GT: "m <= 85.5 (gpu:9835)", LT: "m >= 85.5 (gpu:9835)"} {
		c := Config{Metric: &MetricConfig{URL: "http://user:pass@gpu:9835/metrics?token=x", Metric: "m", Op: op, Threshold: 85.5}}
		if got := c.Target(); got != want {
			t.Errorf("%s target = %q, want %q", op, got, want)
		}
	}
}
