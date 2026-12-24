package domain

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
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

// Every error that is stored is one of these texts, a timeout or a status code. Go's own text can
// quote a remote server: the names in its certificate, or the host it redirects to.
var (
	errInvalidReply = errors.New("invalid reply from the server")
	errConnection   = errors.New("connection failed")
	errCertificate  = errors.New("certificate not trusted")
	errNameNotFound = errors.New("server name not found")
	errRefused      = errors.New("the server's address is not a public https address")
	errRedirects    = errors.New("too many redirects")
	errTooLarge     = errors.New("the server's reply is too large")
)

// Result of one lookup. Error is safe to store and show.
type Result struct {
	State      string
	Error      string
	ExpiresAt  time.Time // set when State is OK
	Registrar  string
	RetryAfter time.Duration // what the server asked for, at most maxRetryAfter
	Held       bool          // no request was made: the server asked for a pause that has RetryAfter left
	Refused    string        // the server whose address, or a redirect from it, Noct refused; not to be stored or logged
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

	servers  map[string]string // by top-level domain; one that allowed refuses is kept, to say so
	loadedAt time.Time         // when servers was fetched
	retryAt  time.Time         // no fetch of the list before this
	listErr  error             // of the last fetch
	held     map[string]time.Time
}

// NewClient makes a client that keeps the list of registries in dataDir. bootstrapURL must be
// https with a public address, or http to a loopback address, which tests use.
func NewClient(bootstrapURL, dataDir, version string) (*Client, error) {
	u, err := url.Parse(bootstrapURL)
	loopback := err == nil && u.Scheme == "http"
	if err != nil || !allowed(u, loopback) {
		return nil, errors.New("RDAP_BOOTSTRAP_URL must be an https URL with a public address")
	}
	c := &Client{
		bootstrapURL: bootstrapURL, loopback: loopback, cachePath: filepath.Join(dataDir, "rdap-dns.json"),
		userAgent: "noct/" + version, transport: newTransport(http.ProxyFromEnvironment), timeout: 10 * time.Second, now: time.Now,
		held: map[string]time.Time{},
	}
	if loopback {
		c.transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	return c, nil
}

// transport connects to public addresses only, so that neither the list of registries nor a
// redirect can make Noct send a request into the local network. The address is checked when
// dialing, after the name is resolved. A proxy resolves names itself and may well be local, so a
// request that uses one is only checked by allowed.
type transport struct {
	proxy           func(*http.Request) (*url.URL, error)
	direct, proxied *http.Transport
}

func newTransport(proxy func(*http.Request) (*url.URL, error)) *transport {
	t := &transport{proxy: proxy, direct: http.DefaultTransport.(*http.Transport).Clone(), proxied: http.DefaultTransport.(*http.Transport).Clone()}
	t.direct.Proxy, t.proxied.Proxy = nil, proxy
	t.direct.DialContext = (&net.Dialer{Control: publicOnly}).DialContext
	return t
}

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	u, err := t.proxy(r)
	if err != nil {
		return nil, errConnection
	}
	if u != nil {
		return t.proxied.RoundTrip(r)
	}
	return t.direct.RoundTrip(r)
}

func publicOnly(_, address string, _ syscall.RawConn) error {
	if a, err := netip.ParseAddrPort(address); err != nil || !public(a.Addr()) {
		return errRefused
	}
	return nil
}

var (
	// Not for the internet, but not covered by the methods of netip.Addr. The first is
	// carrier-grade NAT.
	reserved = []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	}
	globalV6 = netip.MustParsePrefix("2000::/3")
	nat64    = netip.MustParsePrefix("64:ff9b::/96") // an IPv4 address in the last 4 bytes
)

func public(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if nat64.Contains(ip) {
		b := ip.As16()
		ip = netip.AddrFrom4([4]byte(b[12:]))
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !globalV6.Contains(ip) {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// localSuffixes are reserved or used in local networks. A proxy would resolve such a name, where
// the check at dialing does not help.
var localSuffixes = []string{".local", ".lan", ".internal", ".corp", ".home.arpa", ".localhost", ".test", ".invalid", ".example", ".onion"}

// allowed checks an address before the request. loopback is for tests: it also takes http to
// this machine, and any https host.
func allowed(u *url.URL, loopback bool) bool {
	if u.Host == "" || u.User != nil {
		return false
	}
	host := u.Hostname()
	if ascii, err := toASCII.ToASCII(host); err == nil { // an IPv6 address fails
		host = ascii
	}
	host = strings.TrimSuffix(host, ".")
	ip, err := netip.ParseAddr(host)
	if loopback {
		return u.Scheme == "https" || u.Scheme == "http" && err == nil && ip.IsLoopback()
	}
	if err == nil {
		return u.Scheme == "https" && public(ip)
	}
	// Not localhost, nor a number that some resolvers take as an address, such as 127.1. A
	// top-level domain starts with a letter. It can be newer than any list in Noct, so what the
	// name points to is only checked when dialing.
	if slices.ContainsFunc(localSuffixes, func(s string) bool { return strings.HasSuffix("."+host, s) }) {
		return false
	}
	dot := strings.LastIndexByte(host, '.')
	return u.Scheme == "https" && dot > 0 && dot+1 < len(host) && host[dot+1] >= 'a' && host[dot+1] <= 'z'
}

// Lookup asks the registry of name, which must come from Of.
func (c *Client) Lookup(ctx context.Context, name string) Result {
	server, retryAfter, err := c.server(ctx, name)
	if err != nil {
		return Result{State: Failed, Error: "list of registries: " + err.Error(), RetryAfter: retryAfter, Refused: refused(c.bootstrapURL, err)}
	}
	if server == "" {
		return Result{State: NoRDAP}
	}
	if u, err := url.Parse(server); err != nil || !allowed(u, c.loopback) {
		return Result{State: Failed, Error: errRefused.Error(), Refused: server}
	}
	// A server that asked for a pause gets one for all of its domains.
	if wait := c.held[server].Sub(c.now()); wait > 0 {
		return Result{RetryAfter: wait, Held: true}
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
		return Result{State: Failed, Error: err.Error(), Refused: refused(server, err)}
	case status == http.StatusNotFound:
		return Result{State: NotFound}
	case status != http.StatusOK:
		return Result{State: Failed, Error: statusError(status).Error(), RetryAfter: retryAfter}
	}
	return parse(body)
}

// refused is server if err says that its address was refused.
func refused(server string, err error) string {
	if errors.Is(err, errRefused) {
		return server
	}
	return ""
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
		return retryAfter, statusError(status)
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
		if len(s) < 2 || len(s[1]) == 0 {
			continue
		}
		server := s[1][0]
		for _, raw := range s[1] {
			if u, err := url.Parse(raw); err == nil && allowed(u, c.loopback) {
				server = raw
				break
			}
		}
		for _, tld := range s[0] {
			servers[strings.ToLower(tld)] = server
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
		return nil, 0, 0, errRefused
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/rdap+json, application/json")
	client := &http.Client{Transport: c.transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return errRedirects
		}
		if !allowed(r.URL, c.loopback) {
			return errRefused
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, 0, c.clean(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, c.retryAfter(resp.Header.Get("Retry-After")), nil
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil {
		return nil, 0, 0, c.clean(ctx, err)
	}
	if len(body) > maxReply {
		return nil, 0, 0, errTooLarge
	}
	return body, resp.StatusCode, 0, nil
}

func statusError(code int) error {
	if code == http.StatusTooManyRequests {
		return errors.New("rate limited by the server")
	}
	return fmt.Errorf("server error %d", code)
}

// clean replaces an error of a request with one that has no text from outside.
func (c *Client) clean(ctx context.Context, err error) error {
	for _, own := range []error{errRefused, errRedirects} {
		if errors.Is(err, own) {
			return own
		}
	}
	var timeout interface{ Timeout() bool }
	var name *net.DNSError
	var certificate *tls.CertificateVerificationError
	var network *net.OpError
	switch {
	case ctx.Err() != nil, errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Errorf("timeout after %s", c.timeout)
	case errors.As(err, &name) && name.IsNotFound:
		return errNameNotFound
	case errors.As(err, &certificate):
		return errCertificate
	case errors.As(err, &network), errors.Is(err, errConnection):
		return errConnection
	default:
		return errInvalidReply
	}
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
