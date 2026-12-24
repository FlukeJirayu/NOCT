package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

func notificationNotFound() Problem {
	return Problem{Title: "Notification not found", Status: http.StatusNotFound}
}

func toNotification(n store.Notification) Notification {
	out := Notification{
		Id: n.ID, Name: n.Name, Type: NotificationType(n.Type), IsDefault: n.IsDefault != 0,
		CreatedAt: time.UnixMilli(n.CreatedAt).UTC(), LastError: n.LastError,
	}
	if n.LastErrorAt != nil {
		t := time.UnixMilli(*n.LastErrorAt).UTC()
		out.LastErrorAt = &t
	}
	// Secrets (Discord webhook URL, bot token, SMTP password, webhook secret, ntfy topic, token
	// and password) never leave.
	switch NotificationType(n.Type) {
	case Discord:
		out.Discord = &map[string]any{}
	case Telegram:
		c := decode[notify.TelegramConfig](n.Config)
		out.Telegram = &struct {
			ChatId string `json:"chatId"`
		}{c.ChatID}
	case Webhook:
		c := decode[notify.WebhookConfig](n.Config)
		out.Webhook = &struct {
			Url string `json:"url"`
		}{c.URL}
	case Email:
		c := decode[notify.EmailConfig](n.Config)
		var user *string
		if c.Username != "" {
			user = &c.Username
		}
		out.Email = &struct {
			From     string                    `json:"from"`
			Security NotificationEmailSecurity `json:"security"`
			SmtpHost string                    `json:"smtpHost"`
			SmtpPort int                       `json:"smtpPort"`
			To       []string                  `json:"to"`
			Username *string                   `json:"username"`
		}{c.From, NotificationEmailSecurity(c.Security), c.SMTPHost, c.SMTPPort, c.To, user}
	case Ntfy:
		c := decode[notify.NtfyConfig](n.Config)
		var user *string
		if c.Username != "" {
			user = &c.Username
		}
		out.Ntfy = &struct {
			Auth      NtfyAuth `json:"auth"`
			Priority  int      `json:"priority"`
			ServerUrl string   `json:"serverUrl"`
			Username  *string  `json:"username"`
		}{NtfyAuth(c.Auth), c.Priority, c.ServerURL, user}
	}
	return out
}

// notificationConfig validates in and returns the config to store. stored is the current
// config on PUT ("" on POST); a secret sent as "" keeps its stored value. Fields in missing are
// not checked: an import may lack their value.
func notificationConfig(in NotificationInput, stored string, missing ...string) (string, []fieldError) {
	var errs []fieldError
	add := func(f, m string) {
		if !slices.Contains(missing, f) {
			errs = append(errs, fieldError{Field: f, Message: m})
		}
	}
	set := map[NotificationType]bool{Line: in.Line != nil, Discord: in.Discord != nil, Telegram: in.Telegram != nil, Email: in.Email != nil, Webhook: in.Webhook != nil, Ntfy: in.Ntfy != nil}
	for t, ok := range set {
		if ok && t != in.Type {
			add(string(t), "must match type")
		}
	}
	if in.Type == Line {
		add("type", "line is not supported yet") // skipped for now
		return "", errs
	}
	if !set[in.Type] {
		add(string(in.Type), "required for type "+string(in.Type))
		return "", errs
	}
	// keep fills a blank secret from the stored config of the same type.
	keep := func(cur *string, old func(string) string) {
		if *cur == "" && stored != "" {
			*cur = old(stored)
		}
	}
	var cfg any
	switch in.Type {
	case Discord:
		c := notify.DiscordConfig{WebhookURL: in.Discord.WebhookUrl}
		keep(&c.WebhookURL, func(s string) string { return decode[notify.DiscordConfig](s).WebhookURL })
		if !notify.ValidDiscordURL(c.WebhookURL) {
			add("discord.webhookUrl", "must be a Discord webhook URL (https://discord.com/api/webhooks/...)")
		}
		cfg = c
	case Telegram:
		c := notify.TelegramConfig{BotToken: strings.TrimSpace(in.Telegram.BotToken), ChatID: strings.TrimSpace(in.Telegram.ChatId)}
		keep(&c.BotToken, func(s string) string { return decode[notify.TelegramConfig](s).BotToken })
		if !telegramToken.MatchString(c.BotToken) {
			add("telegram.botToken", "must look like 123456:ABC... from @BotFather")
		}
		if !telegramChat.MatchString(c.ChatID) {
			add("telegram.chatId", "must be a numeric chat id or @channelname")
		}
		cfg = c
	case Webhook:
		c := notify.WebhookConfig{URL: strings.TrimSpace(in.Webhook.Url), Secret: val(in.Webhook.Secret)}
		keep(&c.Secret, func(s string) string { return decode[notify.WebhookConfig](s).Secret })
		// LAN targets are allowed on purpose: replies are never echoed back (sendWebhook).
		if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			add("webhook.url", "must be an http or https URL without user:password")
		}
		cfg = c
	case Email:
		e := in.Email
		c := notify.EmailConfig{SMTPHost: strings.TrimSpace(e.SmtpHost), SMTPPort: e.SmtpPort, Security: string(e.Security),
			Username: strings.TrimSpace(val(e.Username)), Password: val(e.Password), From: strings.TrimSpace(e.From)}
		if c.Password == "" && c.Username != "" && stored != "" {
			// Keeping the password while moving the server would send it to the new host.
			if old := decode[notify.EmailConfig](stored); old.SMTPHost != c.SMTPHost || old.SMTPPort != c.SMTPPort {
				add("email.password", "re-enter the password when changing the SMTP host or port")
			}
		}
		keep(&c.Password, func(s string) string { return decode[notify.EmailConfig](s).Password })
		if c.Username == "" {
			c.Password = ""
		}
		if !validHost(c.SMTPHost) {
			add("email.smtpHost", "must be a hostname or IP address")
		}
		if !validMail(c.From) {
			add("email.from", "must be an email address")
		}
		for i, a := range e.To {
			if !validMail(a) {
				add(fmt.Sprintf("email.to.%d", i), "must be an email address")
			}
			c.To = append(c.To, strings.TrimSpace(a))
		}
		cfg = c
	case Ntfy:
		c, bad := ntfyConfig(in, stored)
		for _, e := range bad {
			add(e.Field, e.Message)
		}
		cfg = c
	}
	if errs != nil {
		return "", errs
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		panic(err) // plain structs always marshal
	}
	return string(b), nil
}

func ntfyConfig(in NotificationInput, stored string) (notify.NtfyConfig, []fieldError) {
	var errs []fieldError
	add := func(f, m string) { errs = append(errs, fieldError{Field: "ntfy." + f, Message: m}) }
	n := in.Ntfy
	c := notify.NtfyConfig{ServerURL: strings.TrimRight(strings.TrimSpace(n.ServerUrl), "/"), Topic: strings.TrimSpace(n.Topic), Auth: string(n.Auth),
		Token: strings.TrimSpace(val(n.Token)), Username: strings.TrimSpace(val(n.Username)), Password: val(n.Password), Priority: 4}
	if n.Priority != nil {
		c.Priority = *n.Priority
	}
	// LAN targets are allowed as for a webhook. A path is refused because ntfy has none, and it
	// is most likely the topic, which must not end up in a field that is shown.
	switch u, err := url.Parse(c.ServerURL); {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https"):
		add("serverUrl", "must be an http or https URL")
	case u.Hostname() == "":
		add("serverUrl", "must have a host name or IP address")
	case u.User != nil:
		add("serverUrl", "must have no user:password; use the authentication fields")
	case strings.ContainsAny(c.ServerURL, "?#"):
		add("serverUrl", "must have no query (?) or fragment (#)")
	case u.Path != "":
		add("serverUrl", "must have no path; enter the topic in its own field")
	}
	old := decode[notify.NtfyConfig](stored) // zero on POST
	// secret fills a blank one from the stored config, but never sends it to another server.
	secret := func(field string, cur *string, kept string, ok func(string) bool, msg string) {
		if *cur == "" && kept != "" && c.ServerURL != old.ServerURL {
			add(field, "enter it again when changing the server URL")
			return
		}
		if *cur == "" {
			*cur = kept
		}
		if !ok(*cur) {
			add(field, msg)
		}
	}
	secret("topic", &c.Topic, old.Topic, ntfyTopic.MatchString, "must be 1-64 letters, digits, _ or -")
	if n.Auth == NtfyAuthToken {
		secret("token", &c.Token, old.Token, ntfyToken.MatchString, "must not be empty or contain spaces")
	} else if c.Token != "" {
		add("token", "only with auth token; use a token or a password, not both")
	}
	if n.Auth == NtfyAuthBasic {
		if c.Username == "" || strings.Contains(c.Username, ":") {
			add("username", "must not be empty or contain a colon")
		}
		secret("password", &c.Password, old.Password, func(s string) bool { return s != "" }, "must not be empty")
	} else if c.Username != "" || c.Password != "" {
		add("password", "only with auth basic; use a token or a password, not both")
	}
	return c, errs
}

var (
	ntfyTopic     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	ntfyToken     = regexp.MustCompile(`^[!-~]+$`) // goes in a header
	telegramToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	telegramChat  = regexp.MustCompile(`^(-?[0-9]+|@[A-Za-z0-9_]{5,})$`)
)

// validMail accepts one address, display name allowed, with no line breaks (they would
// reach the mail headers).
func validMail(s string) bool {
	_, err := mail.ParseAddress(s)
	return err == nil && !strings.ContainsAny(s, "\r\n")
}

// decode reads a stored config; a broken one decodes to the zero value.
func decode[T any](s string) T {
	var v T
	_ = json.Unmarshal([]byte(s), &v)
	return v
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func (s *Server) ListNotifications(ctx context.Context, _ ListNotificationsRequestObject) (ListNotificationsResponseObject, error) {
	rows, err := store.New(s.Store.R).ListNotifications(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]Notification, len(rows))
	for i, r := range rows {
		items[i] = toNotification(r)
		if readOnlyFrom(ctx) {
			maskNotification(&items[i])
		}
	}
	return ListNotifications200JSONResponse{Items: items}, nil
}

func (s *Server) CreateNotification(ctx context.Context, req CreateNotificationRequestObject) (CreateNotificationResponseObject, error) {
	in := *req.Body
	config, errs := notificationConfig(in, "")
	if errs != nil {
		return CreateNotification422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation(errs))}, nil
	}
	row, err := s.Store.CreateNotification(ctx, store.CreateNotificationParams{
		Name: in.Name, Type: string(in.Type), IsDefault: boolInt(val(in.IsDefault)), Config: config, CreatedAt: time.Now().UnixMilli(),
	})
	if err != nil {
		return nil, err
	}
	return CreateNotification201JSONResponse(toNotification(row)), nil
}

func (s *Server) UpdateNotification(ctx context.Context, req UpdateNotificationRequestObject) (UpdateNotificationResponseObject, error) {
	in := *req.Body
	var out Notification
	var errs []fieldError
	err := s.Store.Tx(ctx, func(q *store.Queries) error {
		cur, err := q.GetNotification(ctx, req.NotificationId)
		if err != nil {
			return err
		}
		if string(in.Type) != cur.Type {
			errs = []fieldError{{Field: "type", Message: "cannot change; create a new notification instead"}}
			return nil
		}
		var config string
		if config, errs = notificationConfig(in, cur.Config); errs != nil {
			return nil
		}
		row, err := q.UpdateNotification(ctx, store.UpdateNotificationParams{
			Name: in.Name, IsDefault: boolInt(val(in.IsDefault)), Config: config, ID: cur.ID,
		})
		out = toNotification(row)
		return err
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return UpdateNotification404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notificationNotFound())}, nil
	case err != nil:
		return nil, err
	case errs != nil:
		return UpdateNotification422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation(errs))}, nil
	}
	return UpdateNotification200JSONResponse(out), nil
}

// DeleteNotification also unlinks it from monitors and drops its queued jobs (FK cascade).
func (s *Server) DeleteNotification(ctx context.Context, req DeleteNotificationRequestObject) (DeleteNotificationResponseObject, error) {
	n, err := s.Store.DeleteNotification(ctx, req.NotificationId)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return DeleteNotification404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notificationNotFound())}, nil
	}
	return DeleteNotification204Response{}, nil
}

// TestNotification sends right away, outside the queue, and reports the provider's answer.
func (s *Server) TestNotification(ctx context.Context, req TestNotificationRequestObject) (TestNotificationResponseObject, error) {
	n, err := store.New(s.Store.R).GetNotification(ctx, req.NotificationId)
	if errors.Is(err, sql.ErrNoRows) {
		return TestNotification404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notificationNotFound())}, nil
	}
	if err != nil {
		return nil, err
	}
	e := notify.Event{Event: "test", Monitor: notify.Monitor{Name: n.Name}, Time: time.Now().UTC()}
	if err := s.Notifier.Send(ctx, n.Type, n.Config, e); err != nil {
		detail := err.Error()
		return TestNotification502ApplicationProblemPlusJSONResponse{Title: "Provider rejected the message", Status: http.StatusBadGateway, Detail: &detail}, nil
	}
	// Delivered: the channel works again. The message is out, so a failed write is only logged.
	db := context.WithoutCancel(ctx)
	if err := s.Store.Tx(db, func(q *store.Queries) error {
		return q.SetNotificationError(db, store.SetNotificationErrorParams{ID: n.ID})
	}); err != nil {
		s.Log.Error("clear notification error", "notification", n.ID, "err", err)
	}
	return TestNotification204Response{}, nil
}
