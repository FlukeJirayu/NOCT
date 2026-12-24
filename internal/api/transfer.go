package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// GET /export and POST /import. Items are handled as JSON trees made from the API types, so a
// field added to MonitorInput or NotificationInput is in the file without a change here, and
// mask.go decides what is a secret: whatever a read-only key would not see.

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
		if !isSecret(full[k], safe[k]) {
			continue
		}
		hidden = append(hidden, prefix+k)
		if slices.Contains(urlFields, prefix+k) {
			full[k] = safe[k]
		} else {
			delete(full, k)
		}
	}
	return hidden
}

// keepSecrets copies the secrets of a stored item into in where the file has none. It reports
// whether it copied any. removed are the paths the file lists as removed.
func keepSecrets(in, stored, safe tree, removed []string, prefix string) (kept bool) {
	for k, v := range stored {
		path := prefix + k
		if sub, ok := v.(tree); ok {
			inSub, ok := in[k].(tree)
			if !ok {
				inSub = tree{}
			}
			safeSub, _ := safe[k].(tree)
			if keepSecrets(inSub, sub, safeSub, removed, path+".") {
				in[k], kept = inSub, true
			}
			continue
		}
		if v == nil || v == "" || !isSecret(v, safe[k]) || path == "http.body" && in["method"] != "POST" {
			continue
		}
		if in[k] == nil || in[k] == "" || slices.Contains(removed, path) && isCut(path, in[k]) {
			in[k], kept = v, true
		}
	}
	return kept
}

// isCut reports whether v is a URL field with only a scheme, host and port.
func isCut(path string, v any) bool {
	s, _ := v.(string)
	return slices.Contains(urlFields, path) && maskURL(s) == s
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

// missingSecrets are the removed fields that still have no value.
func missingSecrets(in tree, removed []string) []string {
	missing := []string{}
	for _, path := range slices.Compact(slices.Sorted(slices.Values(removed))) {
		if v := lookup(in, path); v == nil || v == "" || isCut(path, v) {
			missing = append(missing, path)
		}
	}
	return missing
}

// address is where the secrets of an item are sent.
func address(t tree) string {
	var parts []string
	for _, path := range urlFields {
		s, _ := lookup(t, path).(string)
		parts = append(parts, maskURL(s))
	}
	return fmt.Sprint(parts, lookup(t, "email.smtpHost"), lookup(t, "email.smtpPort"))
}

// monitorTrees is a stored monitor as in the file, with every secret and without.
func (s *Server) monitorTrees(ctx context.Context, row store.Monitor, channels map[int64]ChannelRef) (full, safe tree, err error) {
	m, err := s.toMonitor(ctx, row)
	if err != nil {
		return nil, nil, err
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
	if full, err = item(); err != nil {
		return nil, nil, err
	}
	maskMonitor(&m)
	safe, err = item()
	return full, safe, err
}

// notificationTrees is monitorTrees for a channel. The stored config has the field names of
// NotificationInput.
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
		full, safe, err := s.monitorTrees(ctx, m, channels)
		if err != nil {
			return nil, fmt.Errorf("export monitor %d: %w", m.ID, err)
		}
		if !secrets {
			full["secrets"] = hideSecrets(full, safe, "")
		}
		item, err := convert[ConfigurationMonitor](full)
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
	s              *Server
	dryRun, update bool
	res            ImportResult
	// channels has every channel that a monitor can link to. In a dry run a new one has id 0.
	channels map[ChannelRef]int64
}

func (s *Server) ImportConfiguration(ctx context.Context, req ImportConfigurationRequestObject) (ImportConfigurationResponseObject, error) {
	ctx = context.WithoutCancel(ctx) // a client that hangs up must not leave the import half done
	// Also keeps two imports of the same file from creating everything twice.
	s.editMu.Lock()
	defer s.editMu.Unlock()
	run := &importRun{s: s, dryRun: val(req.Params.DryRun), update: val(req.Params.Mode) == Update, channels: map[ChannelRef]int64{}}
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

// match finds the stored row for an item. ok is false when the item is already dealt with:
// skipped, or failed because its name is not unique.
func match[K comparable, T any](r *importRun, kind ImportKind, name string, key K, inFile map[K]int, stored map[K][]T) (row *T, ok bool) {
	switch n := len(stored[key]); {
	case inFile[key] < 0: // a later copy of a duplicate: reported once
		return nil, false
	case inFile[key] > 1:
		inFile[key] = -1
		r.fail(kind, name, ImportFailureReasonDuplicateInFile)
		return nil, false
	case n > 1:
		r.fail(kind, name, ImportFailureReasonDuplicateHere)
		return nil, false
	case n == 1 && !r.update:
		r.skip(kind, name)
		return nil, false
	case n == 1:
		return &stored[key][0], true
	}
	return nil, true
}

func (r *importRun) needs(kind ImportKind, id int64, name string, fields []string, paused bool) {
	if len(fields) == 0 {
		return
	}
	n := ImportNeedsSecrets{Kind: kind, Name: name, Fields: fields, Paused: paused}
	if id != 0 {
		n.Id = &id
	}
	r.res.NeedsSecrets = append(r.res.NeedsSecrets, n)
}

func (r *importRun) notifications(ctx context.Context, items []ConfigurationNotification) error {
	rows, err := store.New(r.s.Store.R).ListNotifications(ctx)
	if err != nil {
		return err
	}
	stored, inFile := map[ChannelRef][]store.Notification{}, map[ChannelRef]int{}
	for _, row := range rows {
		stored[channelRef(row)] = append(stored[channelRef(row)], row)
	}
	for ref, rows := range stored {
		if len(rows) == 1 {
			r.channels[ref] = rows[0].ID
		}
	}
	for _, n := range items {
		inFile[ChannelRef{n.Name, n.Type}]++
	}
	for _, n := range items {
		ref := ChannelRef{n.Name, n.Type}
		row, ok := match(r, ImportKindNotification, n.Name, ref, inFile, stored)
		if !ok {
			continue
		}
		in, err := convert[tree](n)
		if err != nil {
			return err
		}
		if row != nil {
			full, safe, err := notificationTrees(*row)
			if err != nil {
				r.failed(ctx, ImportKindNotification, n.Name, err)
				continue
			}
			to := address(in) // before keepSecrets fills a cut URL
			if keepSecrets(in, full, safe, val(n.Secrets), "") && to != address(full) {
				r.fail(ImportKindNotification, n.Name, ImportFailureReasonAddressDiffers)
				continue
			}
		}
		missing := missingSecrets(in, val(n.Secrets))
		if w, ok := in["webhook"].(tree); ok && slices.Contains(missing, "webhook.url") {
			w["url"] = "" // alerts must not go to the start page of that host
		}
		input, err := convert[NotificationInput](in)
		if err != nil {
			return err
		}
		// The file chooses what is in missing, so only these fields may be empty because of it.
		empty := slices.DeleteFunc(slices.Clone(missing), func(f string) bool {
			return f != "discord.webhookUrl" && f != "telegram.botToken" && f != "webhook.url"
		})
		config, errs := notificationConfig(input, "", empty...)
		if errs != nil {
			r.fail(ImportKindNotification, n.Name, ImportFailureReasonInvalid, errs...)
			continue
		}
		var id int64
		if row != nil {
			id = row.ID
		}
		if !r.dryRun {
			if id, err = r.saveNotification(ctx, id, input, config, len(missing) > 0); err != nil {
				r.failed(ctx, ImportKindNotification, n.Name, err)
				continue
			}
		}
		r.channels[ref] = id
		if row != nil {
			r.res.Updated.Notifications++
		} else {
			r.res.Created.Notifications++
		}
		r.needs(ImportKindNotification, id, n.Name, missing, false)
	}
	return nil
}

// saveNotification updates channel id, or creates one if id is 0. Without its secret the
// channel shows an error from the start, so that nobody relies on it.
func (r *importRun) saveNotification(ctx context.Context, id int64, in NotificationInput, config string, incomplete bool) (int64, error) {
	now := time.Now().UnixMilli()
	err := r.s.Store.Tx(ctx, func(q *store.Queries) error {
		var err error
		if id == 0 {
			var row store.Notification
			row, err = q.CreateNotification(ctx, store.CreateNotificationParams{
				Name: in.Name, Type: string(in.Type), IsDefault: boolInt(val(in.IsDefault)), Config: config, CreatedAt: now,
			})
			id = row.ID
		} else {
			_, err = q.UpdateNotification(ctx, store.UpdateNotificationParams{
				Name: in.Name, IsDefault: boolInt(val(in.IsDefault)), Config: config, ID: id,
			})
		}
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
	stored, inFile, tokens := map[string][]store.Monitor{}, map[string]int{}, map[string]bool{}
	for _, row := range rows {
		stored[row.Name] = append(stored[row.Name], row)
	}
	for _, m := range items {
		inFile[m.Name]++
	}
	for _, m := range items {
		row, ok := match(r, ImportKindMonitor, m.Name, m.Name, inFile, stored)
		if !ok {
			continue
		}
		in, err := convert[tree](m)
		if err != nil {
			return err
		}
		if row != nil {
			if row.Type != string(m.Type) {
				r.fail(ImportKindMonitor, m.Name, ImportFailureReasonTypeDiffers)
				continue
			}
			full, safe, err := r.s.monitorTrees(ctx, *row, nil)
			if err != nil {
				r.failed(ctx, ImportKindMonitor, m.Name, err)
				continue
			}
			to := address(in) // before keepSecrets fills a cut URL
			if keepSecrets(in, full, safe, val(m.Secrets), "") && to != address(full) {
				r.fail(ImportKindMonitor, m.Name, ImportFailureReasonAddressDiffers)
				continue
			}
		}
		missing := missingSecrets(in, val(m.Secrets))
		token, _ := in[pushTokenField].(string)
		if m.Type != Push {
			token = ""
		} else if token == "" && !slices.Contains(missing, pushTokenField) {
			missing = append(missing, pushTokenField)
		}
		// Without a header, body or full URL the check would fail or test the wrong thing. A new
		// push token stops nothing: the monitor waits for its first signal.
		paused := val(m.Paused) || slices.ContainsFunc(missing, func(f string) bool { return f != pushTokenField })

		input, err := convert[MonitorInput](in)
		if err != nil {
			return err
		}
		input.NotificationIds = nil // ids of the other machine
		if _, errs := validateMonitor(input, nil, r.s.Docker != nil); errs != nil {
			r.fail(ImportKindMonitor, m.Name, ImportFailureReasonInvalid, errs...)
			continue
		}
		if token != "" {
			owner, err := q.GetMonitorByPushToken(ctx, &token)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if tokens[token] || err == nil && (row == nil || owner.ID != row.ID) {
				r.fail(ImportKindMonitor, m.Name, ImportFailureReasonPushTokenInUse)
				continue
			}
			tokens[token] = true
		}
		ids, unlinked := r.links(val(m.Channels))
		input.NotificationIds = &ids

		var id int64
		if row != nil {
			id = row.ID
		}
		if !r.dryRun {
			if row != nil {
				err = r.updateMonitor(ctx, *row, input, token, paused)
			} else {
				id, err = r.createMonitor(ctx, input, token, paused)
			}
			if err != nil {
				r.failed(ctx, ImportKindMonitor, m.Name, err)
				continue
			}
		}
		if row != nil {
			r.res.Updated.Monitors++
		} else {
			r.res.Created.Monitors++
		}
		r.needs(ImportKindMonitor, id, m.Name, missing, paused)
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
	res, err := r.s.createMonitor(ctx, CreateMonitorRequestObject{Body: &in}, createOptions{pushToken: token, paused: paused})
	if err != nil {
		return 0, err
	}
	created, ok := res.(CreateMonitor201JSONResponse)
	if !ok {
		return 0, fmt.Errorf("not created: %+v", res)
	}
	return created.Body.Id, nil
}

func (r *importRun) updateMonitor(ctx context.Context, row store.Monitor, in MonitorInput, token string, paused bool) error {
	s := r.s
	ids, err := store.New(s.Store.R).ListMonitorNotificationIDs(ctx, row.ID)
	if err != nil {
		return err
	}
	for _, id := range ids { // an import removes no link
		if !slices.Contains(*in.NotificationIds, id) {
			*in.NotificationIds = append(*in.NotificationIds, id)
		}
	}
	if paused { // before the update, which would check at once
		if err := s.Runner.Pause(ctx, row.ID); err != nil {
			return err
		}
	}
	var newToken *string
	if token != "" {
		newToken = &token
	}
	res, err := s.updateMonitor(ctx, UpdateMonitorRequestObject{MonitorId: row.ID, Body: &in}, nil, newToken)
	if err != nil {
		return err
	}
	if _, ok := res.(UpdateMonitor200JSONResponse); !ok {
		return fmt.Errorf("not updated: %+v", res)
	}
	if paused || row.Status != string(Paused) {
		return nil
	}
	if err := s.Runner.Resume(ctx, row.ID); err != nil {
		return err
	}
	s.publishMonitor(ctx, row.ID)
	return nil
}
