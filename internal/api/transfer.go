package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// GET /export and POST /import. Items are handled as JSON trees made from the API types, so a
// field added to MonitorInput or NotificationInput is in the file without a change here, and
// mask.go decides what is a secret: whatever a read-only key would not see, except that a monitor's
// URL keeps the path for everyone else.

type tree = map[string]any

const pushTokenField = "pushToken"

// urlFields are cut to scheme, host and port when they hold a secret, not left out.
var urlFields = []string{"http.url", "metric.url", "webhook.url"}

// convert turns one JSON shape into another. Fields that T does not have are dropped.
func convert[T any](v any) (T, error) {
	var out T
	b, err := json.Marshal(v)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(b, &out)
}

// isSecret compares a value with what mask.go made of it. A bare "/" at the end is no secret.
func isSecret(full, safe any) bool {
	s, _ := safe.(string)
	return !reflect.DeepEqual(full, safe) && (s == "" || full != s+"/")
}

// hideSecrets removes from full what safe, its masked copy, does not show. It returns the
// paths of the values it removed or, for a URL, cut.
func hideSecrets(full, safe tree, prefix string) []string {
	hidden := []string{}
	for _, k := range slices.Sorted(maps.Keys(full)) {
		if sub, ok := full[k].(tree); ok {
			safeSub, _ := safe[k].(tree)
			hidden = append(hidden, hideSecrets(sub, safeSub, prefix+k+".")...)
			continue
		}
		if !isSecret(full[k], safe[k]) || prefix+k == "http.body" && full[k] == "" || prefix == "http.headers." && full[k] == "" {
			continue // an empty body or header value leaves nothing to enter again
		}
		hidden = append(hidden, prefix+k)
		switch {
		case slices.Contains(urlFields, prefix+k):
			full[k] = safe[k]
		case prefix == "http.headers.":
			full[k] = "" // the name shows which header to fill in
		default:
			delete(full, k)
		}
	}
	return hidden
}

// lookup finds a dotted path. Header names can have dots too.
func lookup(t tree, path string) any {
	if v, ok := t[path]; ok {
		return v
	}
	for k, v := range t {
		rest, ok := strings.CutPrefix(path, k+".")
		if sub, isTree := v.(tree); ok && isTree {
			if v := lookup(sub, rest); v != nil {
				return v
			}
		}
	}
	return nil
}

// tokenPaths match the host and path of well-known URLs whose path is the credential: a push URL,
// and the webhook and bot addresses of chat services. The last segment is the token.
var tokenPaths = []*regexp.Regexp{
	regexp.MustCompile(`/api(/v\d+)?/push/[^/]+$`),                 // Noct
	regexp.MustCompile(`/bot\d+:[^/]+$`),                           // Telegram
	regexp.MustCompile(`/api(/v\d+)?/webhooks/\d+/[^/]+$`),         // Discord
	regexp.MustCompile(`^hooks\.slack\.com/services/(.+/)?[^/]+$`), // Slack
}

// hasTokenPath follows the path segment by segment, as a server or proxy that tidies it up does,
// so that //, /./, /x/../ or a second percent-encoding does not hide a token.
func hasTokenPath(u *url.URL) bool {
	p := u.Path
	for range 3 {
		decoded, err := url.PathUnescape(p)
		if err != nil {
			break
		}
		p = decoded
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	var at []string
	for seg := range strings.SplitSeq(strings.ToLower(strings.ReplaceAll(p, `\`, "/")), "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			at = at[:max(0, len(at)-1)]
			continue
		}
		at = append(at, seg)
		tail := host + "/" + strings.Join(at[max(0, len(at)-5):], "/") // no pattern is longer
		if slices.ContainsFunc(tokenPaths, func(re *regexp.Regexp) bool { return re.MatchString(tail) }) {
			return true
		}
	}
	return false
}

// cutURL removes the parts of a monitor's URL that hold credentials and returns their paths. The
// rest stays, so that a monitor without such parts works right after an import.
func cutURL(path, raw string) (string, []string) {
	u, err := url.Parse(raw)
	if err != nil || hasTokenPath(u) {
		return maskURL(raw), []string{path}
	}
	var cut []string
	if u.User != nil {
		cut = append(cut, path+".userinfo")
	}
	if u.RawQuery != "" {
		cut = append(cut, path+".query")
	}
	if u.Fragment != "" {
		cut = append(cut, path+".fragment")
	}
	if cut == nil {
		return raw, nil
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return u.String(), cut
}

// hasValue reports whether a field that the file lists as removed is there after all, because
// someone wrote it back into the file.
func hasValue(in tree, path string) bool {
	for _, field := range urlFields {
		part, ok := strings.CutPrefix(path, field)
		if !ok {
			continue
		}
		raw, _ := lookup(in, field).(string)
		u, err := url.Parse(raw)
		if err != nil {
			return false
		}
		switch part {
		case "":
			return maskURL(raw) != raw
		case ".userinfo":
			return u.User != nil
		case ".query":
			return u.RawQuery != ""
		case ".fragment":
			return u.Fragment != ""
		}
	}
	v := lookup(in, path)
	return v != nil && v != ""
}

// missingSecrets are the removed fields that still have no value.
func missingSecrets(in tree, removed []string) []string {
	missing := []string{}
	for _, path := range slices.Compact(slices.Sorted(slices.Values(removed))) {
		if !hasValue(in, path) {
			missing = append(missing, path)
		}
	}
	return missing
}

// exportMonitor is a stored monitor as in the file.
func (s *Server) exportMonitor(ctx context.Context, row store.Monitor, channels map[int64]ChannelRef, secrets bool) (ConfigurationMonitor, error) {
	var none ConfigurationMonitor
	m, err := s.toMonitor(ctx, row)
	if err != nil {
		return none, err
	}
	refs := make([]ChannelRef, len(m.NotificationIds))
	for i, id := range m.NotificationIds {
		refs[i] = channels[id]
	}
	item := func() (tree, error) {
		c, err := convert[ConfigurationMonitor](m)
		if err != nil {
			return nil, err
		}
		c.NotificationIds, c.Channels, c.Paused = nil, &refs, new(row.Status == string(Paused))
		if c.Push != nil {
			c.PushToken, c.Push = c.Push.Token, &PushConfig{}
		}
		return convert[tree](c)
	}

	// A read-only key sees no more of a URL here than in GET /monitors/{id}: maskMonitor cuts it.
	var url *string
	var hidden []string
	if !secrets && !readOnlyFrom(ctx) {
		if m.Http != nil {
			url = &m.Http.Url
			*url, hidden = cutURL("http.url", *url)
		} else if m.Metric != nil {
			url = &m.Metric.Url
			*url, hidden = cutURL("metric.url", *url)
		}
	}
	keep := val(url)
	full, err := item()
	if err != nil {
		return none, err
	}
	if !secrets {
		maskMonitor(&m)
		if url != nil {
			*url = keep
		}
		safe, err := item()
		if err != nil {
			return none, err
		}
		hidden = append(hideSecrets(full, safe, ""), hidden...)
		slices.Sort(hidden)
		full["secrets"] = hidden
	}
	return convert[ConfigurationMonitor](full)
}

// notificationTrees is a stored channel as in the file, with every secret and as a read-only key
// sees it. The stored config has the field names of NotificationInput.
func notificationTrees(row store.Notification) (full, safe tree, err error) {
	n := toNotification(row)
	maskNotification(&n)
	if safe, err = convert[tree](n); err != nil {
		return nil, nil, err
	}
	full, err = convert[tree](tree{"name": row.Name, "type": row.Type, "isDefault": n.IsDefault, row.Type: json.RawMessage(row.Config)})
	return full, safe, err
}

func channelRef(n store.Notification) ChannelRef {
	return ChannelRef{Type: NotificationType(n.Type), Name: n.Name}
}

func (s *Server) ExportConfiguration(ctx context.Context, req ExportConfigurationRequestObject) (ExportConfigurationResponseObject, error) {
	secrets := val(req.Params.Secrets)
	if secrets && readOnlyFrom(ctx) {
		typ, detail := readOnlyKey, "This API key can only read, so it cannot export secrets. Leave out secrets=true, or use a key with full access (scope write)."
		return ExportConfiguration403ApplicationProblemPlusJSONResponse{Type: &typ, Title: "Read-only API key", Status: http.StatusForbidden, Detail: &detail}, nil
	}
	r := store.New(s.Store.R)
	notifs, err := r.ListNotifications(ctx)
	if err != nil {
		return nil, err
	}
	monitors, err := r.ListMonitors(ctx)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	out := Configuration{Monitors: []ConfigurationMonitor{}, Notifications: []ConfigurationNotification{}}
	out.Noct.Format, out.Noct.Version, out.Noct.ExportedAt = N1, &s.Version, new(now.UTC())
	channels := map[int64]ChannelRef{}
	for _, n := range notifs {
		channels[n.ID] = channelRef(n)
		full, safe, err := notificationTrees(n)
		if err != nil {
			return nil, fmt.Errorf("export notification %d: %w", n.ID, err)
		}
		if !secrets {
			full["secrets"] = hideSecrets(full, safe, "")
		}
		item, err := convert[ConfigurationNotification](full)
		if err != nil {
			return nil, fmt.Errorf("export notification %d: %w", n.ID, err)
		}
		out.Notifications = append(out.Notifications, item)
	}
	for _, m := range monitors {
		item, err := s.exportMonitor(ctx, m, channels, secrets)
		if err != nil {
			return nil, fmt.Errorf("export monitor %d: %w", m.ID, err)
		}
		out.Monitors = append(out.Monitors, item)
	}
	return ExportConfiguration200JSONResponse{Body: out, Headers: ExportConfiguration200ResponseHeaders{
		CacheControl:       new("no-store"),
		ContentDisposition: new(`attachment; filename="noct-export-` + now.Format(time.DateOnly) + `.json"`),
	}}, nil
}

// importRun is one POST /import. A dry run takes the same path and only leaves out the writes.
type importRun struct {
	s      *Server
	dryRun bool
	res    ImportResult
	// channels has every channel that a monitor can link to. In a dry run a new one has id 0.
	channels map[ChannelRef]int64
}

var configurationSchema = sync.OnceValues(func() (*openapi3.Schema, error) {
	spec, err := GetSwagger()
	if err != nil {
		return nil, err
	}
	return spec.Components.Schemas["Configuration"].Value, nil
})

// checkConfiguration validates the decoded file. The request was validated by its exact field
// names, but encoding/json also takes them in another case ("pushtoken", "MONITORS").
func checkConfiguration(f *Configuration) error {
	schema, err := configurationSchema()
	if err != nil {
		return err
	}
	v, err := convert[tree](f)
	if err != nil {
		return err
	}
	return schema.VisitJSON(v, openapi3.VisitAsRequest(), openapi3.MultiErrors(), openapi3.EnableJSONSchema2020(),
		openapi3.SetSchemaErrorMessageCustomizer(schemaReason))
}

func (s *Server) ImportConfiguration(ctx context.Context, req ImportConfigurationRequestObject) (ImportConfigurationResponseObject, error) {
	if err := checkConfiguration(req.Body); err != nil {
		return ImportConfiguration422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validationProblem(err))}, nil
	}
	ctx = context.WithoutCancel(ctx) // a client that hangs up must not leave the import half done
	// Also keeps two imports of the same file from creating everything twice.
	s.editMu.Lock()
	defer s.editMu.Unlock()
	run := &importRun{s: s, dryRun: val(req.Params.DryRun), channels: map[ChannelRef]int64{}}
	// Lists in the answer are never null.
	res, err := convert[ImportResult](tree{"skipped": []any{}, "failed": []any{}, "needsSecrets": []any{}, "unlinked": []any{}})
	if err != nil {
		return nil, err
	}
	run.res, run.res.DryRun = res, run.dryRun
	if err := run.notifications(ctx, req.Body.Notifications); err != nil {
		return nil, err
	}
	if err := run.monitors(ctx, req.Body.Monitors); err != nil {
		return nil, err
	}
	return ImportConfiguration200JSONResponse(run.res), nil
}

func (r *importRun) fail(kind ImportKind, name string, reason ImportFailureReason, errs ...fieldError) {
	if errs == nil {
		errs = []fieldError{}
	}
	r.res.Failed = append(r.res.Failed, ImportFailure{Kind: kind, Name: name, Reason: reason, Errors: errs})
}

func (r *importRun) failed(ctx context.Context, kind ImportKind, name string, err error) {
	r.s.Log.Error("import", "request_id", requestIDFrom(ctx), "kind", kind, "name", name, "err", err)
	r.fail(kind, name, ImportFailureReasonError)
}

func (r *importRun) skip(kind ImportKind, name string) {
	r.res.Skipped = append(r.res.Skipped, struct {
		Kind ImportKind `json:"kind"`
		Name string     `json:"name"`
	}{kind, name})
}

// isNew reports whether an item is to be created. If not, it is already dealt with: skipped, or
// failed because its name is not unique.
func isNew[K comparable](r *importRun, kind ImportKind, name string, key K, inFile, stored map[K]int) bool {
	switch {
	case inFile[key] < 0: // a later copy of a duplicate: reported once
	case inFile[key] > 1:
		inFile[key] = -1
		r.fail(kind, name, ImportFailureReasonDuplicateInFile)
	case stored[key] > 1:
		r.fail(kind, name, ImportFailureReasonDuplicateHere)
	case stored[key] == 1:
		r.skip(kind, name)
	default:
		return true
	}
	return false
}

func (r *importRun) needs(kind ImportKind, id int64, name string, fields []string) {
	if len(fields) == 0 {
		return
	}
	n := ImportNeedsSecrets{Kind: kind, Name: name, Fields: fields}
	if id != 0 {
		n.Id = &id
	}
	r.res.NeedsSecrets = append(r.res.NeedsSecrets, n)
}

// channelSecrets are the secrets without which a channel is created but cannot send, each with a
// valid example. Without its signing secret a webhook sends, so that one is not here.
var channelSecrets = map[string]string{
	"discord.webhookUrl": "https://discord.com/api/webhooks/1/x",
	"telegram.botToken":  "1:x",
	"webhook.url":        "http://example.com",
	"email.password":     "x",
	"ntfy.topic":         "x",
	"ntfy.token":         "x",
	"ntfy.password":      "x",
}

func (r *importRun) notifications(ctx context.Context, items []ConfigurationNotification) error {
	rows, err := store.New(r.s.Store.R).ListNotifications(ctx)
	if err != nil {
		return err
	}
	stored, inFile := map[ChannelRef]int{}, map[ChannelRef]int{}
	for _, row := range rows {
		ref := channelRef(row)
		stored[ref]++
		r.channels[ref] = row.ID
	}
	for ref, n := range stored {
		if n > 1 {
			delete(r.channels, ref) // which one is a guess
		}
	}
	for _, n := range items {
		inFile[ChannelRef{n.Name, n.Type}]++
	}
	for _, n := range items {
		ref := ChannelRef{n.Name, n.Type}
		if !isNew(r, ImportKindNotification, n.Name, ref, inFile, stored) {
			continue
		}
		in, err := convert[tree](n)
		if err != nil {
			return err
		}
		missing := missingSecrets(in, val(n.Secrets))
		// A missing secret is checked as if it were entered, so that every other rule still applies,
		// and then stored empty.
		cfg, _ := in[string(n.Type)].(tree)
		blank := tree{}
		for field, example := range channelSecrets {
			typ, key, _ := strings.Cut(field, ".")
			if cfg != nil && typ == string(n.Type) && slices.Contains(missing, field) {
				cfg[key], blank[key] = example, ""
			}
		}
		input, err := convert[NotificationInput](in)
		if err != nil {
			return err
		}
		config, errs := notificationConfig(input, "")
		if errs != nil {
			r.fail(ImportKindNotification, n.Name, ImportFailureReasonInvalid, errs...)
			continue
		}
		if len(blank) > 0 {
			stored := decode[tree](config)
			maps.Copy(stored, blank)
			b, err := json.Marshal(stored)
			if err != nil {
				return err
			}
			config = string(b)
		}
		var id int64
		if !r.dryRun {
			if id, err = r.createNotification(ctx, input, config, len(missing) > 0); err != nil {
				r.failed(ctx, ImportKindNotification, n.Name, err)
				continue
			}
		}
		r.channels[ref] = id
		r.res.Created.Notifications++
		r.needs(ImportKindNotification, id, n.Name, missing)
	}
	return nil
}

// createNotification creates a channel. Without its secret the channel shows an error from the
// start, so that nobody relies on it.
func (r *importRun) createNotification(ctx context.Context, in NotificationInput, config string, incomplete bool) (id int64, err error) {
	now := time.Now().UnixMilli()
	err = r.s.Store.Tx(ctx, func(q *store.Queries) error {
		row, err := q.CreateNotification(ctx, store.CreateNotificationParams{
			Name: in.Name, Type: string(in.Type), IsDefault: boolInt(val(in.IsDefault)), Config: config, CreatedAt: now,
		})
		id = row.ID
		if err != nil || !incomplete {
			return err
		}
		return q.SetNotificationError(ctx, store.SetNotificationErrorParams{ID: id, Error: new(notify.ErrSecretMissing.Error()), At: &now})
	})
	return id, err
}

func (r *importRun) monitors(ctx context.Context, items []ConfigurationMonitor) error {
	q := store.New(r.s.Store.R)
	rows, err := q.ListMonitors(ctx)
	if err != nil {
		return err
	}
	stored, inFile, tokens := map[string]int{}, map[string]int{}, map[string]bool{}
	for _, row := range rows {
		stored[row.Name]++
	}
	for _, m := range items {
		inFile[m.Name]++
	}
	for _, m := range items {
		if !isNew(r, ImportKindMonitor, m.Name, m.Name, inFile, stored) {
			continue
		}
		in, err := convert[tree](m)
		if err != nil {
			return err
		}
		missing := missingSecrets(in, val(m.Secrets))
		token, _ := in[pushTokenField].(string)
		if m.Type != Push {
			token = ""
		} else if token == "" && !slices.Contains(missing, pushTokenField) {
			missing = append(missing, pushTokenField)
		}
		input, err := convert[MonitorInput](in)
		if err != nil {
			return err
		}
		input.NotificationIds = nil // ids of the other machine
		if input.Http != nil && input.Http.DomainExpiryAlert == nil {
			input.Http.DomainExpiryAlert = new(false) // the file is from before the option existed
		}
		if _, errs := validateMonitor(input, nil, r.s.Docker != nil); errs != nil {
			r.fail(ImportKindMonitor, m.Name, ImportFailureReasonInvalid, errs...)
			continue
		}
		// Without a header, the body or a part of the URL a check would test the wrong thing and
		// could turn up. Nothing in the monitor could say so later, so it is not created. A new
		// push token is fine: the monitor waits for its first signal.
		var lost []fieldError
		for _, field := range missing {
			if field != pushTokenField {
				lost = append(lost, fieldError{Field: field, Message: "not in the file"})
			}
		}
		if lost != nil {
			r.fail(ImportKindMonitor, m.Name, ImportFailureReasonNeedsSecrets, lost...)
			continue
		}
		if token != "" {
			_, err := q.GetMonitorByPushToken(ctx, &token)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if tokens[token] || err == nil {
				r.fail(ImportKindMonitor, m.Name, ImportFailureReasonPushTokenInUse)
				continue
			}
			tokens[token] = true
		}
		ids, unlinked := r.links(val(m.Channels))
		input.NotificationIds = &ids

		var id int64
		if !r.dryRun {
			if id, err = r.createMonitor(ctx, input, token, val(m.Paused)); err != nil {
				r.failed(ctx, ImportKindMonitor, m.Name, err)
				continue
			}
		}
		r.res.Created.Monitors++
		r.needs(ImportKindMonitor, id, m.Name, missing)
		for _, ref := range unlinked {
			r.res.Unlinked = append(r.res.Unlinked, struct {
				Channel ChannelRef `json:"channel"`
				Monitor string     `json:"monitor"`
			}{ref, m.Name})
		}
	}
	return nil
}

func (r *importRun) links(refs []ChannelRef) (ids []int64, unlinked []ChannelRef) {
	ids = []int64{} // not nil, which would attach the default channels
	seen := map[ChannelRef]bool{}
	for _, ref := range refs {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if id, ok := r.channels[ref]; ok {
			ids = append(ids, id)
		} else {
			unlinked = append(unlinked, ref)
		}
	}
	return ids, unlinked
}

func (r *importRun) createMonitor(ctx context.Context, in MonitorInput, token string, paused bool) (int64, error) {
	res, err := r.s.createMonitor(ctx, CreateMonitorRequestObject{Body: &in}, createOptions{pushToken: token, paused: paused, spread: true})
	if err != nil {
		return 0, err
	}
	created, ok := res.(CreateMonitor201JSONResponse)
	if !ok {
		return 0, fmt.Errorf("not created: %+v", res)
	}
	return created.Body.Id, nil
}
