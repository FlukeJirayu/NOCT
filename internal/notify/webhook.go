package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
)

// WebhookConfig is the stored config of a webhook channel.
type WebhookConfig struct {
	URL    string `json:"url"`
	Secret string `json:"secret,omitempty"`
}

// Sign is the X-Signature value for body: sha256=<hex HMAC-SHA256>.
func Sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// sendWebhook posts the event as JSON. Any URL is allowed, LAN included, so the error
// carries only the HTTP status: echoing the reply body would let the test button read
// internal pages (decided 22 Dec 2026). Redirects are not followed for the same reason.
func sendWebhook(ctx context.Context, c *http.Client, cfg WebhookConfig, e Event) error {
	if cfg.URL == "" {
		return ErrSecretMissing
	}
	body, _ := json.Marshal(e)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid URL")
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Secret != "" {
		req.Header.Set("X-Signature", Sign(cfg.Secret, body))
	}
	nc := *c
	nc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := nc.Do(req)
	if err != nil {
		return clientError(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		return nil
	}
	return errors.New(statusText(resp.StatusCode))
}
