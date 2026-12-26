// Package check runs one probe against a target and reports what it saw.
// Status decisions (retries, upsideDown) belong to package monitor, not here.
package check

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Result of one probe. Message says why it failed; memory, metric and disk also give the reading when OK.
type Result struct {
	OK         bool
	ResponseMs *int // nil when no response arrived
	Message    string
	Cert       *Cert
	Docker     DockerAPI
	// DockerHeard is when Docker's latest answer about a container came in this check, zero if
	// none did. That may be a timeout before the check ended: it waits for every container.
	DockerHeard time.Time
	// DockerGap is set with DockerAnswered when Docker gave no answer about one of several
	// containers. The result holds all the same: another container fails the monitor.
	DockerGap bool
}

// Cert is the leaf TLS certificate the target presented.
type Cert struct {
	ExpiresAt   time.Time
	Issuer      string
	Fingerprint string // SHA-256 of the DER bytes, hex
}

// HTTPConfig mirrors the HttpConfig schema in api/openapi.yaml (stored as JSON in
// monitors.config). Kept separate from internal/api to avoid an import cycle.
type HTTPConfig struct {
	URL                 string            `json:"url"`
	Method              string            `json:"method,omitempty"`
	Body                *string           `json:"body"`
	Headers             map[string]string `json:"headers,omitempty"`
	AcceptedStatusCodes []string          `json:"acceptedStatusCodes,omitempty"`
	MaxRedirects        *int              `json:"maxRedirects,omitempty"`
	Keyword             *string           `json:"keyword"`
	InvertKeyword       bool              `json:"invertKeyword,omitempty"`
	IgnoreTLS           bool              `json:"ignoreTls,omitempty"`
	CertExpiryAlert     bool              `json:"certExpiryAlert,omitempty"`   // read by the runner, not by the check
	DomainExpiryAlert   bool              `json:"domainExpiryAlert,omitempty"` // read by package domain, not by the check
}

// maxBody caps how much of a response is read when looking for a keyword.
// shortcut: a keyword past the first 1 MiB is reported missing; raise it if users need more.
const maxBody = 1 << 20

const userAgent = "Noct/1 (uptime check)"

// HTTP holds the shared transports; direct ignores HTTP_PROXY. Keep-alive is off so every check
// opens a fresh connection and sees the current certificate.
type HTTP struct {
	verify, insecure, direct *http.Transport
}

func NewHTTP() *HTTP {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.DisableKeepAlives = true
	insecure := base.Clone()
	insecure.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // user opted in with ignoreTls
	direct := base.Clone()
	direct.Proxy = nil
	return &HTTP{verify: base, insecure: insecure, direct: direct}
}

// Check probes cfg.URL. timeout covers connect, headers and body.
func (h *HTTP) Check(ctx context.Context, cfg HTTPConfig, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	method := cfg.Method
	if method == "" {
		method = http.MethodGet
	}
	var body io.Reader
	if method == http.MethodPost && cfg.Body != nil {
		body = strings.NewReader(*cfg.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, cfg.URL, body)
	if err != nil {
		return Result{Message: describe(ctx, err, timeout)}
	}
	req.Header.Set("User-Agent", userAgent)
	for k, v := range cfg.Headers {
		if strings.EqualFold(k, "Host") {
			req.Host = v // Go ignores a Host entry in Header
		} else {
			req.Header.Set(k, v)
		}
	}

	maxRedirects := 10
	if cfg.MaxRedirects != nil {
		maxRedirects = *cfg.MaxRedirects
	}
	tr := h.verify
	if cfg.IgnoreTLS {
		tr = h.insecure
	}
	client := &http.Client{Transport: tr, CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return http.ErrUseLastResponse // judge the last 3xx against acceptedStatusCodes
		}
		return nil
	}}

	start := time.Now()
	res, err := client.Do(req)
	if err != nil {
		return Result{Message: describe(ctx, err, timeout)}
	}
	defer func() { _ = res.Body.Close() }()

	var page []byte
	if cfg.Keyword != nil {
		if page, err = io.ReadAll(io.LimitReader(res.Body, maxBody)); err != nil {
			return Result{Message: describe(ctx, err, timeout)}
		}
	}
	ms := int(time.Since(start).Milliseconds())
	r := Result{ResponseMs: &ms, Cert: leafCert(res.TLS)}

	codes := cfg.AcceptedStatusCodes
	if len(codes) == 0 {
		codes = []string{"200-299"}
	}
	switch {
	case !statusAccepted(res.StatusCode, codes):
		r.Message = fmt.Sprintf("HTTP %d - %s", res.StatusCode, http.StatusText(res.StatusCode))
	case cfg.Keyword != nil && bytes.Contains(page, []byte(*cfg.Keyword)) == cfg.InvertKeyword:
		if cfg.InvertKeyword {
			r.Message = fmt.Sprintf("keyword %q found", *cfg.Keyword)
		} else {
			r.Message = fmt.Sprintf("keyword %q not found", *cfg.Keyword)
		}
	default:
		r.OK = true
	}
	return r
}

// describe turns an error into a short message for the history and alerts, without the URL or
// text the server sent.
func describe(ctx context.Context, err error, timeout time.Duration) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("timeout after %s", timeout)
	}
	// Drop the "Get <url>:" prefix: the URL may carry a token and this text reaches notifications.
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	// net/http has no type for these; both come from a redirect, as a monitor's URL is validated.
	if strings.HasPrefix(msg, "failed to parse Location header") || strings.HasPrefix(msg, "unsupported protocol scheme") {
		return "invalid redirect"
	}
	// Go quotes the response bytes it rejects. Certificate errors quote only a reason and a name.
	var ce *tls.CertificateVerificationError
	if !errors.As(err, &ce) {
		msg, _, _ = strings.Cut(msg, `"`)
		msg = strings.TrimRight(msg, " :=")
	}
	return clip(msg)
}

// clip shortens s to maxMessage characters and marks the cut.
func clip(s string) string {
	if r := []rune(s); len(r) > maxMessage {
		return string(r[:maxMessage]) + "…"
	}
	return s
}

// statusAccepted matches code against entries like "200-299" or "401". Entries are
// validated by the API pattern; a malformed one never matches.
func statusAccepted(code int, accepted []string) bool {
	for _, a := range accepted {
		lo, hi, isRange := strings.Cut(a, "-")
		if !isRange {
			hi = lo
		}
		l, err1 := strconv.Atoi(lo)
		h, err2 := strconv.Atoi(hi)
		if err1 == nil && err2 == nil && l <= code && code <= h {
			return true
		}
	}
	return false
}

func leafCert(st *tls.ConnectionState) *Cert {
	if st == nil || len(st.PeerCertificates) == 0 {
		return nil
	}
	c := st.PeerCertificates[0]
	sum := sha256.Sum256(c.Raw)
	issuer := c.Issuer.CommonName
	if issuer == "" && len(c.Issuer.Organization) > 0 {
		issuer = c.Issuer.Organization[0]
	}
	return &Cert{ExpiresAt: c.NotAfter, Issuer: issuer, Fingerprint: hex.EncodeToString(sum[:])}
}
