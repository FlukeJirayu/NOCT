package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

const (
	// KeyPrefix starts every API key so it is recognisable in configs and secret scanners.
	KeyPrefix = "noct_"
	// keyShown is how much of a key the list keeps, to tell keys apart.
	keyShown = 12
	// lastUsedAt is written at most this often per key, to keep writes rare.
	touchEvery = time.Minute
	// touchTimeout keeps a database that cannot be written from stalling every request.
	touchTimeout = time.Second
)

var ErrNoKey = errors.New("no valid API key")

// BearerToken returns the token of an "Authorization: Bearer" header, and whether the
// header was a bearer one at all (an empty token still counts, so it is refused, not ignored).
func BearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return "", false
	}
	return strings.TrimSpace(h[7:]), true
}

// NewKey returns a fresh API key, the part shown in lists, and the hash to store.
func NewKey() (token, prefix string, tokenHash []byte, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", nil, err
	}
	token = KeyPrefix + base64.RawURLEncoding.EncodeToString(b)
	return token, token[:keyShown], hash(token), nil
}

// AuthenticateKey looks the key up on every call (no cache), so deleting it takes effect
// on the next request. The caller must honor the key's scope.
func (s *Sessions) AuthenticateKey(ctx context.Context, token string) (store.ApiKey, error) {
	if !strings.HasPrefix(token, KeyPrefix) {
		return store.ApiKey{}, ErrNoKey
	}
	now := s.now()
	k, err := store.New(s.Store.R).GetApiKeyByHash(ctx, store.GetApiKeyByHashParams{TokenHash: hash(token), ExpiresAt: new(now.UnixMilli())})
	if errors.Is(err, sql.ErrNoRows) {
		return store.ApiKey{}, ErrNoKey
	}
	if err != nil {
		return store.ApiKey{}, err
	}
	if k.LastUsedAt == nil || now.Sub(time.UnixMilli(*k.LastUsedAt)) >= touchEvery {
		// Best effort: a failed bookkeeping write must not fail the caller's request.
		touch, cancel := context.WithTimeout(ctx, touchTimeout)
		defer cancel()
		_ = s.Store.TouchApiKey(touch, store.TouchApiKeyParams{LastUsedAt: new(now.UnixMilli()), ID: k.ID})
	}
	return k, nil
}

// TokenID names a session token for matching open streams to it, without the token itself.
func TokenID(token string) string { return hex.EncodeToString(hash(token)[:8]) }
