package check

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Values of MetricConfig.Aggregate and MetricConfig.Op.
const (
	Max = "max"
	Min = "min"
	Sum = "sum"
	Avg = "avg"
	GT  = "gt"
	LT  = "lt"
)

// MetricConfig mirrors the MetricConfig schema in api/openapi.yaml, with every default filled.
type MetricConfig struct {
	URL       string            `json:"url"`
	Metric    string            `json:"metric"`
	Labels    map[string]string `json:"labels"`
	Aggregate string            `json:"aggregate"`
	Op        string            `json:"op"`
	Threshold float64           `json:"threshold"`
}

// maxMetrics caps the decompressed response. A larger one fails: half a page could hide a series.
const maxMetrics = 8 << 20

// target says when the monitor is up. It shows only the host: the URL may carry a password.
func (c MetricConfig) target() string {
	op, host := "<=", ""
	if c.Op == LT {
		op = ">="
	}
	if u, err := url.Parse(c.URL); err == nil {
		host = u.Host
	}
	return fmt.Sprintf("%s %s %s (%s)", c.Metric, op, formatValue(c.Threshold), host)
}

// series is the configured metric with its label filter, as written in the text format.
func (c MetricConfig) series() string {
	if len(c.Labels) == 0 {
		return c.Metric
	}
	var pairs []string
	for _, name := range slices.Sorted(maps.Keys(c.Labels)) {
		pairs = append(pairs, fmt.Sprintf("%s=%q", name, c.Labels[name]))
	}
	return c.Metric + "{" + strings.Join(pairs, ",") + "}"
}

// sumScale keeps a sum from overflowing: a page has fewer series than this. Being a power of
// two, it does not change the digits.
const sumScale = 1 << 30

// readings sums up the matching series, so a check does not hold them all.
type readings struct {
	matched       int
	values        int     // matched and not NaN; the fields below cover only these
	min, max, sum float64 // sum is divided by sumScale
}

func (r *readings) add(v float64) {
	r.matched++
	if math.IsNaN(v) {
		return
	}
	if r.values == 0 {
		r.min, r.max = v, v
	}
	r.values++
	r.min, r.max = min(r.min, v), max(r.max, v)
	r.sum += v / sumScale
}

// judge turns the readings into a result.
func (c MetricConfig) judge(r readings) (ok bool, msg string) {
	if r.matched == 0 {
		return false, clip("no series matches " + c.series())
	}
	v := math.NaN()
	if r.values > 0 {
		switch c.Aggregate {
		case Min:
			v = r.min
		case Sum:
			v = r.sum * sumScale
		case Avg:
			v = r.sum / float64(r.values) * sumScale
		default:
			v = r.max
		}
	}
	if math.IsNaN(v) { // compares false with everything, so it would look up
		return false, c.Metric + " has no value (NaN)"
	}
	sign, down := ">", v > c.Threshold
	if c.Op == LT {
		sign, down = "<", v < c.Threshold
	}
	msg = fmt.Sprintf("%s = %s (limit %s %s)", c.Metric, formatValue(v), sign, formatValue(c.Threshold))
	if r.values > 1 {
		msg += fmt.Sprintf(", %s of %d series", c.Aggregate, r.values)
	}
	return !down, msg
}

// Metric reads one metric from a Prometheus text-format page and fails while it is past the
// threshold, or when there is no value to compare. timeout covers connect, headers and body.
func (h *HTTP) Metric(ctx context.Context, cfg MetricConfig, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL, nil)
	if err != nil {
		return Result{Message: describe(ctx, err, timeout)}
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/plain;version=0.0.4") // not OpenMetrics or protobuf

	start := time.Now()
	res, err := (&http.Client{Transport: h.direct}).Do(req)
	if err != nil {
		return Result{Message: describe(ctx, err, timeout)}
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return Result{ResponseMs: elapsedMs(start), Message: fmt.Sprintf("HTTP %d - %s", res.StatusCode, http.StatusText(res.StatusCode))}
	}

	body := &io.LimitedReader{R: res.Body, N: maxMetrics + 1}
	lines := bufio.NewScanner(body)
	var found readings
	line, valid := 0, true
	for valid && lines.Scan() {
		line++
		var v float64
		var match bool
		if v, match, valid = cfg.parseLine(lines.Text()); match {
			found.add(v)
		}
	}
	// A cut-off body can end in half a line, so rule that out before judging what was read.
	err = lines.Err()
	switch {
	case body.N == 0:
		return Result{Message: fmt.Sprintf("response is larger than %d MiB", maxMetrics>>20)}
	case errors.Is(err, bufio.ErrTooLong):
		return Result{ResponseMs: elapsedMs(start), Message: fmt.Sprintf("line %d is longer than %d KiB", line+1, bufio.MaxScanTokenSize>>10)}
	case err != nil:
		return Result{Message: describe(ctx, err, timeout)}
	}
	r := Result{ResponseMs: elapsedMs(start)}
	if !valid {
		r.Message = fmt.Sprintf("not Prometheus text format (line %d)", line)
		return r
	}
	r.OK, r.Message = cfg.judge(found)
	return r
}

// parseLine reads one line of the text format. match reports that it is a series of the
// configured metric with the configured labels; other metrics are only checked for a name.
func (c MetricConfig) parseLine(s string) (v float64, match, valid bool) {
	s = trimBlank(s)
	if s == "" || s[0] == '#' {
		return 0, false, true
	}
	name, s := cutName(s)
	if name == "" || s == "" || strings.IndexByte(" \t{", s[0]) < 0 {
		return 0, false, false
	}
	if name != c.Metric {
		return 0, false, true
	}
	var labels map[string]string
	s = trimBlank(s)
	if s != "" && s[0] == '{' {
		if labels, s, valid = parseLabels(s[1:]); !valid {
			return 0, false, false
		}
	}
	fields := strings.Fields(s) // the value, then perhaps a timestamp or an exemplar
	if len(fields) == 0 {
		return 0, false, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, false, false
	}
	for name, want := range c.Labels {
		if labels[name] != want { // a missing label counts as empty
			return 0, false, true
		}
	}
	return v, true, true
}

// parseLabels reads `name="value",...}` and returns what follows the brace.
func parseLabels(s string) (labels map[string]string, rest string, ok bool) {
	labels = map[string]string{}
	for {
		if s = trimBlank(s); strings.HasPrefix(s, "}") {
			return labels, s[1:], true
		}
		var name string
		if name, s = cutName(s); name == "" {
			return nil, "", false
		}
		if s, ok = strings.CutPrefix(trimBlank(s), "="); !ok {
			return nil, "", false
		}
		if s, ok = strings.CutPrefix(trimBlank(s), `"`); !ok {
			return nil, "", false
		}
		if labels[name], s, ok = cutQuoted(s); !ok {
			return nil, "", false
		}
		if s, ok = strings.CutPrefix(trimBlank(s), ","); !ok && !strings.HasPrefix(s, "}") {
			return nil, "", false
		}
	}
}

// cutQuoted reads a label value up to its closing quote.
func cutQuoted(s string) (value, rest string, ok bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '"':
			return b.String(), s[i+1:], true
		case s[i] == '\\' && i+1 < len(s) && strings.IndexByte(`\"n`, s[i+1]) >= 0:
			i++
			if s[i] == 'n' {
				b.WriteByte('\n')
			} else {
				b.WriteByte(s[i])
			}
		default:
			b.WriteByte(s[i])
		}
	}
	return "", "", false
}

// cutName splits off a leading metric or label name; it is empty when there is none.
func cutName(s string) (name, rest string) {
	i := 0
	for i < len(s) && (s[i] == '_' || s[i] == ':' || 'a' <= s[i]|0x20 && s[i]|0x20 <= 'z' || i > 0 && '0' <= s[i] && s[i] <= '9') {
		i++
	}
	return s[:i], s[i:]
}

func trimBlank(s string) string { return strings.TrimLeft(s, " \t") }

// formatValue never uses an exponent: 17179869184 bytes, not 1.7179869184e+10.
func formatValue(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
