package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// NtfyConfig is the stored config of an ntfy channel. Topic is a secret like Token and
// Password: on a server without access control, anyone who knows it can read and publish.
type NtfyConfig struct {
	ServerURL string `json:"serverUrl"` // no trailing slash
	Topic     string `json:"topic"`
	Auth      string `json:"auth"` // none | token | basic
	Token     string `json:"token,omitempty"`
	Username  string `json:"username,omitempty"`
	Password  string `json:"password,omitempty"`
	Priority  int    `json:"priority"` // of down alerts, 1 to 5
}

const (
	ntfyDefaultPriority = 3
	ntfyMaxBytes        = 4096 // the server turns a longer message into an attachment
)

// sendNtfy publishes in the JSON format, so no monitor name or message is ever put in a header.
// As for a webhook, any host is allowed, LAN included, so redirects are not followed and the
// error carries only the HTTP status, never the reply.
func sendNtfy(ctx context.Context, c *http.Client, cfg NtfyConfig, e Event) error {
	if cfg.Topic == "" || cfg.Auth == "token" && cfg.Token == "" || cfg.Auth == "basic" && cfg.Password == "" {
		return ErrSecretMissing
	}
	priority, tag, title := ntfyDefaultPriority, "bell", e.Monitor.Name
	switch e.Event {
	case "monitor.down", "monitor.still_down", "docker.unreachable":
		priority, tag = cfg.Priority, "rotating_light"
	case "monitor.up", "docker.reachable":
		tag = "white_check_mark"
	case "cert.expiring":
		tag = "warning"
	case "domain.expiring":
		tag, title = "warning", e.Domain
	}
	text := Text(e)
	if len(text) > ntfyMaxBytes {
		// ToValidUTF8 drops the character that the cut split.
		text = strings.ToValidUTF8(text[:ntfyMaxBytes-len("…")], "") + "…"
	}
	msg := map[string]any{"topic": cfg.Topic, "title": title, "message": text, "priority": priority, "tags": []string{tag}}
	if e.URL != "" {
		msg["click"] = e.URL
	}
	// The server also limits the size of the JSON, where an escaped & takes 6 bytes.
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.ServerURL+"/", &body)
	if err != nil {
		return errors.New("invalid server URL")
	}
	req.Header.Set("Content-Type", "application/json")
	switch cfg.Auth {
	case "token":
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	case "basic":
		req.SetBasicAuth(cfg.Username, cfg.Password)
	}
	nc := *c
	nc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := nc.Do(req)
	if err != nil {
		return ClientError(err)
	}
	_ = resp.Body.Close()
	status := StatusText(resp.StatusCode)
	switch {
	case resp.StatusCode/100 == 2:
		return nil
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("authentication failed (%s)", status)
	default:
		return errors.New(status)
	}
}
