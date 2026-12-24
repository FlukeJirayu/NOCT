package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/FlukeJirayu/NOCT/internal/notify"
)

// DefaultBootstrapURL lists the RDAP servers of each top-level domain (RFC 9224).
const DefaultBootstrapURL = "https://data.iana.org/rdap/dns.json"

// States of a lookup, as stored.
const (
	OK       = "ok"
	NoRDAP   = "no_rdap"   // the registry has no RDAP server, or does not publish the date
	NotFound = "not_found" // the registry does not know the domain
	Failed   = "error"
)

const (
	maxReply       = 2 << 20 // the IANA list is the largest reply
	maxRedirects   = 3
	bootstrapAge   = 7 * 24 * time.Hour
	bootstrapRetry = time.Hour
	maxRetryAfter  = 7 * 24 * time.Hour
	maxRegistrar   = 200 // characters
)

var errInvalidReply = errors.New("invalid reply from the server")

// Result of one lookup. Error is safe to store and show: it never has text from a reply.
type Result struct {
	State      string
	Error      string
	ExpiresAt  time.Time // set when State is OK
	Registrar  string
	RetryAfter time.Duration // what the server asked for, at most maxRetryAfter
}

// Client looks up one domain at a time; it is not safe for concurrent use.
type Client struct {
	bootstrapURL string
	loopback     bool // plain http to this machine is allowed, as the bootstrap URL uses it
	cachePath    string
	userAgent    string
	transport    http.RoundTripper
	timeout      time.Duration // of one request, body included
	now          func() time.Time

	servers  map[string]string // by top-level domain
	loadedAt time.Time         // when servers was fetched
	retryAt  time.Time         // no fetch of the list before this
	listErr  error             // of the last fetch
	held     map[string]time.Time
}

// NewClient makes a client that keeps the list of registries in dataDir. bootstrapURL must be
// https, or http to a loopback address, which tests use.
func NewClient(bootstrapURL, dataDir, version string) (*Client, error) {
	u, err := url.Parse(bootstrapURL)
	if err != nil || !allowed(u, true) {
		return nil, errors.New("RDAP_BOOTSTRAP_URL must be an https URL")
	}
	return &Client{
		bootstrapURL: bootstrapURL, loopback: u.Scheme == "http", cachePath: filepath.Join(dataDir, "rdap-dns.json"),
		userAgent: "noct/" + version, transport: http.DefaultTransport.(*http.Transport).Clone(), timeout: 10 * time.Second, now: time.Now,
		held: map[string]time.Time{},
	}, nil
}

func allowed(u *url.URL, loopback bool) bool {
	if u.Host == "" || u.User != nil {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return u.Scheme == "https" || loopback && u.Scheme == "http" && err == nil && ip.IsLoopback()
}

// Lookup asks the registry of name, which must come from Of.
func (c *Client) Lookup(ctx context.Context, name string) Result {
	server, retryAfter, err := c.server(ctx, name)
	if err != nil {
		return Result{State: Failed, Error: "list of registries: " + err.Error(), RetryAfter: retryAfter}
	}
	if server == "" {
		return Result{State: NoRDAP}
	}
	// A server that asked for a pause gets one for all of its domains.
	if wait := c.held[server].Sub(c.now()); wait > 0 {
		return Result{State: Failed, Error: notify.StatusText(http.StatusTooManyRequests), RetryAfter: wait}
	}
	body, status, retryAfter, err := c.get(ctx, strings.TrimSuffix(server, "/")+"/domain/"+url.PathEscape(name))
	if status == http.StatusTooManyRequests && retryAfter == 0 {
		retryAfter = backoff[0]
	}
	if retryAfter > 0 {
		c.held[server] = c.now().Add(retryAfter)
	}
	switch {
	case err != nil:
		return Result{State: Failed, Error: err.Error()}
	case status == http.StatusNotFound:
		return Result{State: NotFound}
	case status != http.StatusOK:
		return Result{State: Failed, Error: notify.StatusText(status), RetryAfter: retryAfter}
	}
	return parse(body)
}

// parse reads an RDAP domain object.
func parse(body []byte) Result {
	var d struct {
		ObjectClassName string `json:"objectClassName"`
		Events          []struct {
			Action string `json:"eventAction"`
			Date   string `json:"eventDate"`
		} `json:"events"`
		Entities json.RawMessage `json:"entities"`
	}
	if json.Unmarshal(body, &d) != nil || !strings.EqualFold(d.ObjectClassName, "domain") {
		return Result{State: Failed, Error: errInvalidReply.Error()}
	}
	r := Result{State: NoRDAP, Registrar: registrar(d.Entities)}
	for _, e := range d.Events {
		if !strings.EqualFold(e.Action, "expiration") {
			continue
		}
		at, err := time.Parse(time.RFC3339, e.Date)
		switch {
		case err != nil:
			if r.State != OK {
				r.State, r.Error = Failed, "invalid expiry date from the server"
			}
		case r.State != OK || at.Before(r.ExpiresAt): // several: the first one to come
			r.State, r.Error, r.ExpiresAt = OK, "", at
		}
	}
	return r
}

// registrar is the name in the jCard of the entity with that role, or "". It is the only text
// from a reply that is kept, so it is cleaned and cut.
func registrar(raw json.RawMessage) string {
	var entities []struct {
		Roles []string          `json:"roles"`
		VCard []json.RawMessage `json:"vcardArray"`
	}
	if json.Unmarshal(raw, &entities) != nil {
		return ""
	}
	for _, e := range entities {
		var props [][]any
		if !strings.Contains(strings.ToLower(","+strings.Join(e.Roles, ",")+","), ",registrar,") ||
			len(e.VCard) < 2 || json.Unmarshal(e.VCard[1], &props) != nil {
			continue
		}
		for _, p := range props { // [name, parameters, type, value]
			if len(p) < 4 || p[0] != "fn" {
				continue
			}
			s, _ := p[3].(string)
			s = strings.TrimSpace(strings.Map(func(r rune) rune {
				if !unicode.IsPrint(r) {
					return -1
				}
				return r
			}, s))
			if r := []rune(s); len(r) > maxRegistrar {
				s = string(r[:maxRegistrar]) + "…"
			}
			if s != "" {
				return s
			}
		}
	}
	return ""
}

// server is the RDAP server for name, or "" when its registry has none.
func (c *Client) server(ctx context.Context, name string) (string, time.Duration, error) {
	if c.servers == nil {
		c.loadCache()
	}
	now := c.now()
	if (c.servers == nil || now.Sub(c.loadedAt).Abs() > bootstrapAge) && !now.Before(c.retryAt) {
		retryAfter, err := c.fetchList(ctx)
		c.listErr = err
		c.retryAt = now.Add(max(bootstrapRetry, retryAfter))
	}
	if c.servers == nil {
		return "", c.retryAt.Sub(now), c.listErr
	}
	// The longest suffix in the list wins (RFC 9224, section 4).
	for _, suffix, more := strings.Cut(name, "."); more; _, suffix, more = strings.Cut(suffix, ".") {
		if s, ok := c.servers[suffix]; ok {
			return s, 0, nil
		}
	}
	return "", 0, nil
}

func (c *Client) loadCache() {
	fi, err := os.Stat(c.cachePath)
	if err != nil {
		return
	}
	body, err := os.ReadFile(c.cachePath)
	if err != nil {
		return
	}
	if servers := c.parseList(body); servers != nil {
		c.servers, c.loadedAt = servers, fi.ModTime()
	}
}

func (c *Client) fetchList(ctx context.Context) (time.Duration, error) {
	body, status, retryAfter, err := c.get(ctx, c.bootstrapURL)
	if err != nil {
		return 0, err
	}
	if status != http.StatusOK {
		return retryAfter, errors.New(notify.StatusText(status))
	}
	servers := c.parseList(body)
	if servers == nil {
		return 0, errInvalidReply
	}
	c.servers, c.loadedAt = servers, c.now()
	// Without the file, the list is only fetched again after a restart.
	tmp := c.cachePath + ".tmp"
	if os.WriteFile(tmp, body, 0o600) == nil {
		_ = os.Rename(tmp, c.cachePath)
	}
	return 0, nil
}

// parseList reads the bootstrap file, or returns nil if it is not one.
func (c *Client) parseList(body []byte) map[string]string {
	var list struct {
		Services [][][]string `json:"services"` // [[domains, servers], ...]
	}
	if json.Unmarshal(body, &list) != nil {
		return nil
	}
	servers := map[string]string{}
	for _, s := range list.Services {
		if len(s) < 2 {
			continue
		}
		for _, raw := range s[1] {
			u, err := url.Parse(raw)
			if err != nil || !allowed(u, c.loopback) {
				continue
			}
			for _, tld := range s[0] {
				servers[strings.ToLower(tld)] = raw
			}
			break
		}
	}
	if len(servers) == 0 {
		return nil
	}
	return servers
}

// get fetches one URL. Its error is safe to store.
func (c *Client) get(ctx context.Context, address string) (body []byte, status int, retryAfter time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, 0, 0, errors.New("invalid server address")
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/rdap+json, application/json")
	redirected := false
	client := &http.Client{Transport: c.transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		redirected = true
		if len(via) > maxRedirects || !allowed(r.URL, c.loopback) {
			return errors.New("refused")
		}
		return nil
	}}
	resp, err := client.Do(req)
	switch {
	case ctx.Err() != nil:
		return nil, 0, 0, fmt.Errorf("timeout after %s", c.timeout)
	case err != nil && redirected: // the error can name the host that the server sent us to
		return nil, 0, 0, errors.New("could not follow the server's redirect")
	case err != nil:
		return nil, 0, 0, notify.ClientError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, c.retryAfter(resp.Header.Get("Retry-After")), nil
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	switch {
	case ctx.Err() != nil:
		return nil, 0, 0, fmt.Errorf("timeout after %s", c.timeout)
	case err != nil:
		return nil, 0, 0, errInvalidReply
	case len(body) > maxReply:
		return nil, 0, 0, errors.New("the server's reply is too large")
	}
	return body, resp.StatusCode, 0, nil
}

// retryAfter reads the header: seconds or a date.
func (c *Client) retryAfter(v string) time.Duration {
	var d time.Duration
	if s, err := strconv.ParseInt(v, 10, 64); err == nil {
		d = time.Duration(min(s, int64(maxRetryAfter/time.Second))) * time.Second
	} else if at, err := http.ParseTime(v); err == nil {
		d = at.Sub(c.now())
	}
	return min(max(d, 0), maxRetryAfter)
}
