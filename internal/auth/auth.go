// Package auth holds sessions, password hashing, client IP and the login rate limit.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

const (
	CookieName = "session"
	SessionTTL = 30 * 24 * time.Hour
	// Sessions are extended on use, but at most once per renewEvery to keep writes rare.
	renewEvery = time.Hour
)

var ErrNoSession = errors.New("no valid session")

// Config comes from PUBLIC_URL and TRUSTED_PROXIES.
type Config struct {
	PublicURL      *url.URL // nil when unset
	TrustedProxies []netip.Prefix
}

var basePathRE = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)

func ParseConfig(publicURL, trustedProxies string) (Config, error) {
	var c Config
	if publicURL != "" {
		u, err := url.Parse(publicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return c, fmt.Errorf("PUBLIC_URL must be an http(s) URL, got %q", publicURL)
		}
		// The path ends up in the page's HTML and in the cookie, so keep it to plain segments.
		if u.RawQuery != "" || u.Fragment != "" || !basePathRE.MatchString(strings.TrimRight(u.Path, "/")) {
			return c, fmt.Errorf("PUBLIC_URL may only have a plain path such as /noct, got %q", publicURL)
		}
		c.PublicURL = u
	}
	for _, s := range strings.Split(trustedProxies, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, aerr := netip.ParseAddr(s)
			if aerr != nil {
				return c, fmt.Errorf("TRUSTED_PROXIES: %q is not a CIDR or IP", s)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 { // Peer and ClientIP compare plain IPv4 addresses
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		c.TrustedProxies = append(c.TrustedProxies, p.Masked())
	}
	return c, nil
}

// BasePath is the path of PUBLIC_URL without a trailing slash: "/noct" when Noct is served
// under a sub-path of a shared host, "" at the root.
func (c Config) BasePath() string {
	if c.PublicURL == nil {
		return ""
	}
	return strings.TrimRight(c.PublicURL.Path, "/")
}

// BaseURL is PUBLIC_URL without a trailing slash, or "" when unset. It goes into alerts, so
// credentials in PUBLIC_URL are left out.
func (c Config) BaseURL() string {
	if c.PublicURL == nil {
		return ""
	}
	return c.PublicURL.Scheme + "://" + c.PublicURL.Host + c.BasePath()
}

// Secure reports whether cookies get the Secure flag. Without an https PUBLIC_URL the
// server may be reached over plain HTTP on a LAN, where a Secure cookie would be dropped.
func (c Config) Secure() bool { return c.PublicURL != nil && c.PublicURL.Scheme == "https" }

// ClientIP trusts X-Forwarded-For only when the connection comes from a trusted proxy,
// then takes the right-most address that is not itself a trusted proxy.
func (c Config) ClientIP(r *http.Request) netip.Addr {
	ip := Peer(r)
	if !c.Trusted(ip) {
		return ip
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		if a = a.Unmap(); !c.Trusted(a) {
			return a
		}
		ip = a
	}
	return ip
}

// OverHTTPS reports whether the client's request was encrypted: it came over TLS, or a
// trusted proxy says so in X-Forwarded-Proto. Every value must be https, because a proxy that
// appends to the header would keep one that the client made up.
func (c Config) OverHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !c.Trusted(Peer(r)) {
		return false
	}
	for _, p := range strings.Split(strings.Join(r.Header.Values("X-Forwarded-Proto"), ","), ",") {
		if !strings.EqualFold(strings.TrimSpace(p), "https") {
			return false
		}
	}
	return true
}

// Peer is the address of the connection itself, which no header can change.
func Peer(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, _ := netip.ParseAddr(host)
	return ip.Unmap()
}

// Trusted reports whether ip is in TRUSTED_PROXIES.
func (c Config) Trusted(ip netip.Addr) bool {
	for _, p := range c.TrustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Sessions issues and checks session cookies. Only a SHA-256 of the token is stored.
type Sessions struct {
	Store  *store.Store
	Config Config
	Now    func() time.Time
}

func (s *Sessions) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Create stores a new session through q (so it can join a transaction) and returns its cookie.
func (s *Sessions) Create(ctx context.Context, q *store.Queries, userID int64) (*http.Cookie, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	exp := s.now().Add(SessionTTL)
	if err := q.CreateSession(ctx, store.CreateSessionParams{TokenHash: hash(token), UserID: userID, ExpiresAt: exp.UnixMilli()}); err != nil {
		return nil, err
	}
	return s.cookie(token, exp), nil
}

// Authenticate returns the session's user and token. renew is non-nil when the expiry
// was pushed forward and the caller should send the refreshed cookie.
func (s *Sessions) Authenticate(r *http.Request) (userID int64, token string, renew *http.Cookie, err error) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return 0, "", nil, ErrNoSession
	}
	now := s.now()
	h := hash(c.Value)
	sess, err := store.New(s.Store.R).GetSession(r.Context(), store.GetSessionParams{TokenHash: h, ExpiresAt: now.UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil, ErrNoSession
	}
	if err != nil {
		return 0, "", nil, err
	}
	if exp := now.Add(SessionTTL); time.UnixMilli(sess.ExpiresAt).Add(renewEvery).Before(exp) {
		if err := s.Store.ExtendSession(r.Context(), store.ExtendSessionParams{ExpiresAt: exp.UnixMilli(), TokenHash: h}); err != nil {
			return 0, "", nil, err
		}
		renew = s.cookie(c.Value, exp)
	}
	return sess.UserID, c.Value, renew, nil
}

// Delete removes the session for token and returns a cookie that clears it.
func (s *Sessions) Delete(ctx context.Context, token string) (*http.Cookie, error) {
	if err := s.Store.DeleteSession(ctx, hash(token)); err != nil {
		return nil, err
	}
	c := s.cookie("", time.Time{})
	c.MaxAge = -1
	return c, nil
}

// Cleanup deletes expired sessions every hour until ctx ends.
func (s *Sessions) Cleanup(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		_ = s.Store.DeleteExpiredSessions(ctx, s.now().UnixMilli())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Sessions) cookie(value string, exp time.Time) *http.Cookie {
	// Under a sub-path the cookie must not reach the other sites on the same host.
	c := &http.Cookie{Name: CookieName, Value: value, Path: s.Config.BasePath() + "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.Config.Secure()}
	if !exp.IsZero() {
		c.Expires = exp
		c.MaxAge = int(time.Until(exp).Seconds())
	}
	return c
}

// Hash is the stored form of a session token or API key.
func Hash(token string) []byte { return hash(token) }

func hash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(b), err
}

// dummyHash keeps a login for an unknown username as slow as one for a known username.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password"), bcrypt.DefaultCost)

// CheckPassword compares pw with hash; pass hash "" for an unknown user.
func CheckPassword(hash, pw string) bool {
	if hash == "" {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(pw))
		return false
	}
	// bcrypt ignores everything after 72 bytes, so a longer password could match a stored one.
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil && len(pw) <= 72
}
