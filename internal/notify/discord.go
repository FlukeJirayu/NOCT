package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// DiscordConfig is the stored config of a discord channel.
type DiscordConfig struct {
	WebhookURL string `json:"webhookUrl"`
}

var discordHosts = map[string]bool{
	"discord.com": true, "discordapp.com": true, "ptb.discord.com": true, "canary.discord.com": true,
}

// ValidDiscordURL accepts only Discord webhook URLs. Anything else would let the test
// endpoint fetch arbitrary (internal) URLs and echo the reply.
func ValidDiscordURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && discordHosts[u.Host] && strings.HasPrefix(u.Path, "/api/webhooks/") && u.User == nil
}

const discordMaxContent = 2000

func sendDiscord(ctx context.Context, c *http.Client, cfg DiscordConfig, text string) error {
	if utf8.RuneCountInString(text) > discordMaxContent {
		text = string([]rune(text)[:discordMaxContent-1]) + "…"
	}
	body, _ := json.Marshal(map[string]any{
		"content": text,
		// A monitor name or message with @everyone must not ping anyone.
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid webhook URL")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return stripURL(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 2 {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var reply struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &reply) == nil && reply.Message != "" {
		return fmt.Errorf("%s: %s", resp.Status, reply.Message)
	}
	return errors.New(resp.Status)
}

// stripURL drops the request URL from client errors: the webhook token is in its path,
// and the error ends up in logs, lastError and the test endpoint's reply.
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return errors.New("timeout")
		}
		return ue.Err
	}
	return err
}
