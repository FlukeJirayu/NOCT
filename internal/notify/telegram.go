package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// TelegramConfig is the stored config of a telegram channel.
type TelegramConfig struct {
	BotToken string `json:"botToken"`
	ChatID   string `json:"chatId"`
}

// TelegramAPI is the Bot API base URL; a var so tests can point it at a local server.
var TelegramAPI = "https://api.telegram.org"

const telegramMaxText = 4096

func sendTelegram(ctx context.Context, c *http.Client, cfg TelegramConfig, text, link string) error {
	if cfg.BotToken == "" {
		return ErrSecretMissing
	}
	text = withLink(text, link, telegramMaxText)
	body, _ := json.Marshal(map[string]any{"chat_id": cfg.ChatID, "text": text, "disable_web_page_preview": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, TelegramAPI+"/bot"+cfg.BotToken+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid bot token")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return clientError(err) // the token is in the path
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 2 {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var reply struct {
		Description string `json:"description"`
	}
	if json.Unmarshal(raw, &reply) == nil && reply.Description != "" {
		return fmt.Errorf("%s: %s", statusText(resp.StatusCode), reply.Description)
	}
	return errors.New(statusText(resp.StatusCode))
}
