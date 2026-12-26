package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// fieldError is the element type of Problem.Errors.
type fieldError = struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func validation(errs []fieldError) Problem {
	return Problem{Title: "Validation failed", Status: http.StatusUnprocessableEntity, Errors: &errs}
}

func notFound() Problem { return Problem{Title: "Monitor not found", Status: http.StatusNotFound} }

// val reads an optional field. Request validation fills spec defaults, so nil means zero.
func val[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// monitorFields is MonitorInput after validation, in storage form.
type monitorFields struct {
	name          string
	typ           MonitorType
	interval      int64
	retryInterval *int64
	timeout       int64
	retries       int64
	resendEvery   int64
	upsideDown    int64
	tags          string // JSON
	config        string // JSON with every default filled
}

// checkSettings is what PUT compares to decide on a reset. Name, tags, resendEvery and the
// linked channels are not in it; nor are the config options that checkConfig leaves out.
func (f monitorFields) checkSettings() any {
	return [6]any{f.interval, val(f.retryInterval), f.timeout, f.retries, f.upsideDown, checkConfig(f.config)}
}

// checkConfig is a stored config without the options that the check does not read: turning one
// of those on must not end an incident or repeat an alert.
func checkConfig(config string) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(config), &fields) != nil {
		return config
	}
	delete(fields, "domainExpiryAlert")
	delete(fields, "certExpiryAlert") // the runner reads it for each beat, after the check
	b, err := json.Marshal(fields)    // sorted
	if err != nil {
		return config
	}
	return string(b)
}

func rowFields(m store.Monitor) monitorFields {
	return monitorFields{interval: m.IntervalS, retryInterval: m.RetryIntervalS, timeout: m.TimeoutS,
		retries: m.Retries, upsideDown: m.UpsideDown, config: m.Config}
}

// validateMonitor applies the rules the schema cannot express.
func validateMonitor(in MonitorInput, notifs []store.ListNotificationRefsRow, dockerOn bool) (monitorFields, []fieldError) {
	var errs []fieldError
	add := func(field, msg string) { errs = append(errs, fieldError{field, msg}) }

	cfg := typeConfig(in, add)
	if in.Type == Docker && !dockerOn {
		add("docker.containers", "Docker is not configured on this server (set DOCKER_HOST)")
	}
	timeout, interval := val(in.TimeoutSeconds), val(in.IntervalSeconds)
	if in.Type != Push { // push has no probe, so no timeout
		if timeout >= interval {
			add("timeoutSeconds", "must be less than intervalSeconds")
		}
		if in.RetryIntervalSeconds != nil && timeout >= *in.RetryIntervalSeconds {
			add("timeoutSeconds", "must be less than retryIntervalSeconds")
		}
	}
	errs = append(errs, unknownNotifications(val(in.NotificationIds), notifs)...)
	if len(errs) > 0 {
		return monitorFields{}, errs
	}

	tags := val(in.Tags)
	if tags == nil {
		tags = []string{}
	}
	tagJSON, _ := json.Marshal(tags)
	f := monitorFields{
		name: in.Name, typ: in.Type, interval: int64(interval), timeout: int64(timeout),
		retries: int64(val(in.Retries)), resendEvery: int64(val(in.ResendEveryChecks)),
		tags: string(tagJSON), config: string(cfg),
	}
	if val(in.UpsideDown) {
		f.upsideDown = 1
	}
	if in.RetryIntervalSeconds != nil {
		v := int64(*in.RetryIntervalSeconds)
		f.retryInterval = &v
	}
	return f, nil
}

func unknownNotifications(ids []int64, notifs []store.ListNotificationRefsRow) (errs []fieldError) {
	for i, id := range ids {
		if !slices.ContainsFunc(notifs, func(n store.ListNotificationRefsRow) bool { return n.ID == id }) {
			errs = append(errs, fieldError{fmt.Sprintf("notificationIds.%d", i), "notification does not exist"})
		}
	}
	return errs
}

func setNotifications(ctx context.Context, q *store.Queries, monitorID int64, ids []int64) error {
	if err := q.ClearMonitorNotifications(ctx, monitorID); err != nil {
		return err
	}
	for _, n := range ids {
		if err := q.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: monitorID, NotificationID: n}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) CreateMonitor(ctx context.Context, req CreateMonitorRequestObject) (CreateMonitorResponseObject, error) {
	return s.createMonitor(ctx, req, createOptions{})
}

// createOptions is what POST /monitors has no field for.
type createOptions struct {
	auto      []string // auto_containers of the row
	paused    bool
	pushToken string // "" makes a new one
	spread    bool   // one of many: the first check is not at once
}

// createMonitor is POST /monitors.
func (s *Server) createMonitor(ctx context.Context, req CreateMonitorRequestObject, opt createOptions) (CreateMonitorResponseObject, error) {
	notifs, err := store.New(s.Store.R).ListNotificationRefs(ctx)
	if err != nil {
		return nil, err
	}
	if h := req.Body.Http; h != nil && h.DomainExpiryAlert == nil {
		h.DomainExpiryAlert = new(true)
	}
	f, errs := validateMonitor(*req.Body, notifs, s.Docker != nil)
	if errs != nil {
		return CreateMonitor422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation(errs))}, nil
	}
	ids := val(req.Body.NotificationIds)
	if req.Body.NotificationIds == nil { // omitted: attach the defaults
		for _, n := range notifs {
			if n.IsDefault != 0 {
				ids = append(ids, n.ID)
			}
		}
	}

	now := time.Now().UnixMilli()
	var pushToken *string
	if f.typ == Push {
		if opt.pushToken == "" {
			b := make([]byte, 24)
			_, _ = rand.Read(b)
			opt.pushToken = base64.RawURLEncoding.EncodeToString(b) // 32 characters
		}
		pushToken = &opt.pushToken
	}
	status := Pending
	if opt.paused {
		status = Paused
	}
	var row store.Monitor
	err = s.Store.Tx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.CreateMonitor(ctx, store.CreateMonitorParams{
			PushToken: pushToken,
			Name:      f.name, Type: string(f.typ), IntervalS: f.interval, RetryIntervalS: f.retryInterval, TimeoutS: f.timeout,
			Retries: f.retries, ResendEvery: f.resendEvery, UpsideDown: f.upsideDown, Status: string(status),
			Tags: f.tags, Config: f.config, CreatedAt: now, UpdatedAt: now, AutoContainers: autoJSON(opt.auto),
		})
		if err != nil {
			return err
		}
		return setNotifications(ctx, q, row.ID, ids)
	})
	if err != nil {
		return nil, err
	}
	s.publishMonitor(ctx, row.ID) // before the first check, so its beat cannot be published first
	var within time.Duration
	if opt.spread {
		within = min(time.Duration(row.IntervalS)*time.Second, time.Minute)
	}
	if err := s.Runner.AddedWithin(row, within); err != nil {
		return nil, err
	}
	m, err := s.toMonitor(ctx, row)
	if err != nil {
		return nil, err
	}
	loc := fmt.Sprintf("%s/monitors/%d", basePath, row.ID)
	return CreateMonitor201JSONResponse{Body: m, Headers: CreateMonitor201ResponseHeaders{Location: &loc}}, nil
}

// UpdateMonitor makes the monitor the user's own: the auto-monitor no longer deletes it or
// takes containers out of it.
func (s *Server) UpdateMonitor(ctx context.Context, req UpdateMonitorRequestObject) (UpdateMonitorResponseObject, error) {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	return s.updateMonitor(ctx, req, nil)
}

// updateMonitor is PUT /monitors/{id}; auto is the row's new auto_containers. Call with editMu held.
func (s *Server) updateMonitor(ctx context.Context, req UpdateMonitorRequestObject, auto []string) (UpdateMonitorResponseObject, error) {
	r := store.New(s.Store.R)
	old, err := r.GetMonitor(ctx, req.MonitorId)
	if errors.Is(err, sql.ErrNoRows) {
		return UpdateMonitor404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	}
	if err != nil {
		return nil, err
	}
	notifs, err := r.ListNotificationRefs(ctx)
	if err != nil {
		return nil, err
	}
	// A script from before the option existed must not turn it on, nor off.
	if h := req.Body.Http; h != nil && h.DomainExpiryAlert == nil {
		if cfg, err := check.Decode(old.Type, old.Config); err == nil && cfg.HTTP != nil {
			h.DomainExpiryAlert = &cfg.HTTP.DomainExpiryAlert
		}
	}
	f, errs := validateMonitor(*req.Body, notifs, s.Docker != nil)
	if string(req.Body.Type) != old.Type {
		errs = append(errs, fieldError{"type", "cannot change after create"})
	}
	if errs != nil {
		return UpdateMonitor422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation(errs))}, nil
	}

	var row store.Monitor
	err = s.Store.Tx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.UpdateMonitor(ctx, store.UpdateMonitorParams{
			Name: f.name, IntervalS: f.interval, RetryIntervalS: f.retryInterval, TimeoutS: f.timeout, Retries: f.retries,
			ResendEvery: f.resendEvery, UpsideDown: f.upsideDown, Tags: f.tags, Config: f.config,
			UpdatedAt: time.Now().UnixMilli(), AutoContainers: autoJSON(auto), ID: old.ID,
		})
		if err != nil {
			return err
		}
		if checkConfig(f.config) != checkConfig(old.Config) { // new target: the stored cert belongs to the old one
			if err := q.SetMonitorCert(ctx, store.SetMonitorCertParams{ID: old.ID}); err != nil {
				return err
			}
		}
		if req.Body.NotificationIds == nil { // omitted: keep the links
			return nil
		}
		return setNotifications(ctx, q, old.ID, *req.Body.NotificationIds)
	})
	if err != nil {
		return nil, err
	}
	if err := s.Runner.Updated(ctx, row, rowFields(old).checkSettings() != f.checkSettings()); err != nil {
		return nil, err
	}
	s.publishMonitor(ctx, old.ID)
	m, err := s.reload(ctx, old.ID)
	if err != nil {
		return nil, err
	}
	return UpdateMonitor200JSONResponse(m), nil
}

func (s *Server) GetMonitor(ctx context.Context, req GetMonitorRequestObject) (GetMonitorResponseObject, error) {
	m, err := s.reload(ctx, req.MonitorId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetMonitor404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	}
	if err != nil {
		return nil, err
	}
	if readOnlyFrom(ctx) {
		maskMonitor(&m)
	}
	return GetMonitor200JSONResponse(m), nil
}

func (s *Server) DeleteMonitor(ctx context.Context, req DeleteMonitorRequestObject) (DeleteMonitorResponseObject, error) {
	if _, err := store.New(s.Store.R).GetMonitor(ctx, req.MonitorId); errors.Is(err, sql.ErrNoRows) {
		return DeleteMonitor404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	} else if err != nil {
		return nil, err
	}
	if _, err := s.removeMonitor(ctx, req.MonitorId); err != nil {
		return nil, err
	}
	return DeleteMonitor204Response{}, nil
}

// removeMonitor reports whether this call deleted the row; another request may be faster.
func (s *Server) removeMonitor(ctx context.Context, id int64) (bool, error) {
	s.Runner.Remove(id) // stop checks and commit queued beats before the row goes
	n, err := s.Store.DeleteMonitor(ctx, id)
	if err != nil || n == 0 {
		return false, err
	}
	s.Hub.Publish(eventMonitorDeleted, MonitorDeletedEvent{MonitorId: id})
	// shortcut: heartbeats, rollups and status_changes stay until the purge job.
	return true, nil
}

func (s *Server) PauseMonitor(ctx context.Context, req PauseMonitorRequestObject) (PauseMonitorResponseObject, error) {
	m, err := s.transition(ctx, req.MonitorId, s.Runner.Pause)
	if errors.Is(err, sql.ErrNoRows) {
		return PauseMonitor404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	}
	if err != nil {
		return nil, err
	}
	return PauseMonitor200JSONResponse(m), nil
}

func (s *Server) ResumeMonitor(ctx context.Context, req ResumeMonitorRequestObject) (ResumeMonitorResponseObject, error) {
	m, err := s.transition(ctx, req.MonitorId, s.Runner.Resume)
	if errors.Is(err, sql.ErrNoRows) {
		return ResumeMonitor404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	}
	if err != nil {
		return nil, err
	}
	return ResumeMonitor200JSONResponse(m), nil
}

func (s *Server) PinMonitor(ctx context.Context, req PinMonitorRequestObject) (PinMonitorResponseObject, error) {
	err := s.setPinned(ctx, req.MonitorId, 1)
	if errors.Is(err, sql.ErrNoRows) {
		return PinMonitor404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	}
	if err != nil {
		return nil, err
	}
	s.publishMonitor(ctx, req.MonitorId)
	return PinMonitor204Response{}, nil
}

func (s *Server) UnpinMonitor(ctx context.Context, req UnpinMonitorRequestObject) (UnpinMonitorResponseObject, error) {
	err := s.setPinned(ctx, req.MonitorId, 0)
	if errors.Is(err, sql.ErrNoRows) {
		return UnpinMonitor404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	}
	if err != nil {
		return nil, err
	}
	s.publishMonitor(ctx, req.MonitorId)
	return UnpinMonitor204Response{}, nil
}

// setPinned changes only the flag, so the runner does not need to know. sql.ErrNoRows when
// there is no such monitor.
func (s *Server) setPinned(ctx context.Context, id, pinned int64) error {
	n, err := store.New(s.Store.W).SetMonitorPinned(ctx, store.SetMonitorPinnedParams{Pinned: pinned, ID: id})
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s *Server) transition(ctx context.Context, id int64, apply func(context.Context, int64) error) (Monitor, error) {
	if err := s.applyExisting(ctx, id, apply); err != nil {
		return Monitor{}, err
	}
	s.publishMonitor(ctx, id)
	return s.reload(ctx, id)
}

// applyExisting is apply, or sql.ErrNoRows when there is no such monitor.
func (s *Server) applyExisting(ctx context.Context, id int64, apply func(context.Context, int64) error) error {
	if _, err := store.New(s.Store.R).GetMonitor(ctx, id); err != nil {
		return err
	}
	return apply(ctx, id)
}

func (s *Server) reload(ctx context.Context, id int64) (Monitor, error) {
	row, err := store.New(s.Store.R).GetMonitor(ctx, id)
	if err != nil {
		return Monitor{}, err
	}
	return s.toMonitor(ctx, row)
}

func (s *Server) toMonitor(ctx context.Context, row store.Monitor) (Monitor, error) {
	ids, err := store.New(s.Store.R).ListMonitorNotificationIDs(ctx, row.ID)
	if err != nil {
		return Monitor{}, err
	}
	if ids == nil {
		ids = []int64{}
	}
	alerts, err := alertDelivery(ctx, store.New(s.Store.R))
	if err != nil {
		return Monitor{}, err
	}
	m := Monitor{
		Id: row.ID, Name: row.Name, Type: MonitorType(row.Type), Status: MonitorStatus(row.Status),
		IntervalSeconds: int(row.IntervalS), TimeoutSeconds: int(row.TimeoutS), Retries: int(row.Retries),
		ResendEveryChecks: int(row.ResendEvery), UpsideDown: row.UpsideDown != 0, NotificationIds: ids, Alerts: alerts(row.ID), Pinned: row.Pinned != 0,
		CreatedAt: time.UnixMilli(row.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC(),
	}
	if row.RetryIntervalS != nil {
		v := int(*row.RetryIntervalS)
		m.RetryIntervalSeconds = &v
	}
	if err := json.Unmarshal([]byte(row.Tags), &m.Tags); err != nil {
		return Monitor{}, err
	}
	m.Maintenance = s.maintenanceState(row, m.Tags)
	var dst any
	switch MonitorType(row.Type) {
	case Http:
		m.Http = &HttpConfig{}
		dst = m.Http
	case Tcp:
		m.Tcp = &TcpConfig{}
		dst = m.Tcp
	case Ping:
		m.Ping = &PingConfig{}
		dst = m.Ping
	case Dns:
		m.Dns = &DnsConfig{}
		dst = m.Dns
	case Docker:
		m.Docker = &DockerConfig{}
		dst = m.Docker
	case Memory:
		m.Memory = &MemoryConfig{}
		dst = m.Memory
	case Metric:
		m.Metric = &MetricConfig{}
		dst = m.Metric
	case Disk:
		m.Disk = &DiskConfig{}
		dst = m.Disk
	case Push:
		if row.PushToken != nil {
			u := baseURLFrom(ctx) + basePath + "/push/" + *row.PushToken
			m.Push = &PushConfig{Token: row.PushToken, Url: &u}
		}
	}
	if dst != nil {
		if err := json.Unmarshal([]byte(row.Config), dst); err != nil {
			return Monitor{}, err
		}
	}
	if m.Http != nil {
		if m.Http.DomainExpiryAlert == nil {
			m.Http.DomainExpiryAlert = new(false)
		}
		cfg, err := check.Decode(row.Type, row.Config)
		if err != nil {
			return Monitor{}, err
		}
		status, err := domainStatuses(ctx, store.New(s.Store.R))
		if err != nil {
			return Monitor{}, err
		}
		m.Domain = status(cfg)
	}
	return m, nil
}

// alertDelivery reads the channels of every monitor in one query and returns a lookup by
// monitor id.
func alertDelivery(ctx context.Context, q *store.Queries) (func(id int64) AlertDelivery, error) {
	rows, err := q.CountMonitorChannels(ctx)
	if err != nil {
		return nil, err
	}
	states := make(map[int64]AlertDelivery, len(rows))
	for _, r := range rows {
		states[r.MonitorID] = AlertDeliveryOk
		if r.Failing == r.Channels {
			states[r.MonitorID] = AlertDeliveryFailing
		}
	}
	return func(id int64) AlertDelivery {
		if state, ok := states[id]; ok {
			return state
		}
		return AlertDeliveryNone
	}, nil
}

const recentBeats = 90 // MonitorSummary.recent maxItems

func (s *Server) ListMonitors(ctx context.Context, _ ListMonitorsRequestObject) (ListMonitorsResponseObject, error) {
	rows, err := store.New(s.Store.R).ListMonitors(ctx)
	if err != nil {
		return nil, err
	}
	items, err := s.summaries(ctx, rows)
	if err != nil {
		return nil, err
	}
	if readOnlyFrom(ctx) {
		for i := range items {
			items[i] = maskSummary(items[i])
		}
	}
	return ListMonitors200JSONResponse{Items: items}, nil
}

// summaries builds dashboard rows.
func (s *Server) summaries(ctx context.Context, rows []store.Monitor) ([]MonitorSummary, error) {
	r := store.New(s.Store.R)
	since := time.Now().Add(-24 * time.Hour).UnixMilli()
	sums, err := r.SumRollup10mSince(ctx, since-since%(10*time.Minute).Milliseconds())
	if err != nil {
		return nil, err
	}
	uptime := map[int64]float32{}
	for _, u := range sums {
		if v := pct(u.Up, u.Down); v != nil {
			uptime[u.MonitorID] = *v
		}
	}

	alerts, err := alertDelivery(ctx, r)
	if err != nil {
		return nil, err
	}

	domains, err := domainStatuses(ctx, r)
	if err != nil {
		return nil, err
	}

	items := make([]MonitorSummary, 0, len(rows))
	for _, row := range rows {
		// shortcut: one query per monitor; fine for ~100 monitors, batch it if lists grow.
		beats, err := r.RecentHeartbeats(ctx, store.RecentHeartbeatsParams{MonitorID: row.ID, Limit: recentBeats})
		if err != nil {
			return nil, err
		}
		item := MonitorSummary{Id: row.ID, Name: row.Name, Type: MonitorType(row.Type), Status: MonitorStatus(row.Status), Alerts: alerts(row.ID), Pinned: row.Pinned != 0}
		if err := json.Unmarshal([]byte(row.Tags), &item.Tags); err != nil {
			return nil, err
		}
		item.Maintenance = s.maintenanceState(row, item.Tags)
		cfg, err := check.Decode(row.Type, row.Config)
		if err != nil {
			return nil, err
		}
		item.Target = cfg.Target()
		if row.CertExpiresAt != nil {
			t := time.UnixMilli(*row.CertExpiresAt).UTC()
			item.CertExpiresAt = &t
		}
		item.Domain = domains(cfg)
		if u, ok := uptime[row.ID]; ok {
			item.Uptime24h = &u
		}
		item.Recent = make([]struct {
			Status MonitorStatus `json:"status"`
			Time   time.Time     `json:"time"`
		}, len(beats))
		for i, b := range beats { // newest first from the query; oldest first in the response
			item.Recent[len(beats)-1-i].Status = MonitorStatus(b.Status)
			item.Recent[len(beats)-1-i].Time = time.UnixMilli(b.Time).UTC()
		}
		if len(beats) > 0 {
			t := time.UnixMilli(beats[0].Time).UTC()
			item.LastCheckedAt = &t
			if beats[0].ResponseMs != nil {
				ms := int(*beats[0].ResponseMs)
				item.LastResponseMs = &ms
			}
		}
		items = append(items, item)
	}
	return items, nil
}

// Underscores are allowed for DNS names such as _dmarc.example.com.
var hostnameRE = regexp.MustCompile(`^(?i)([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)*[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.?$`)

// validHost accepts a hostname or an IP, with no scheme, port or path.
// Private addresses are allowed: checking the LAN is the point of self-hosting.
func validHost(h string) bool {
	if _, err := netip.ParseAddr(h); err == nil {
		return true
	}
	return len(h) <= 253 && hostnameRE.MatchString(h)
}

// Stricter than for a metric name: no colon.
var labelNameRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,199}$`)

// typeConfig checks that exactly the config object for in.Type is set, validates it and
// returns it as stored: every default filled.
func typeConfig(in MonitorInput, add func(field, msg string)) string {
	set := map[MonitorType]bool{Http: in.Http != nil, Tcp: in.Tcp != nil, Ping: in.Ping != nil, Dns: in.Dns != nil, Push: in.Push != nil, Docker: in.Docker != nil, Memory: in.Memory != nil, Metric: in.Metric != nil, Disk: in.Disk != nil}
	for t, ok := range set {
		if ok && t != in.Type {
			add(string(t), "must match type")
		}
	}
	if !set[in.Type] {
		add(string(in.Type), "required for type "+string(in.Type))
		return ""
	}
	host := func(field, h string) {
		if !validHost(h) {
			add(field, "must be a hostname or IP address (no scheme, port or path)")
		}
	}
	httpURL := func(field, raw string) {
		if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
			add(field, "must be http or https URL")
		}
	}
	names := func(field string, containers []string) {
		for i, name := range containers {
			if !docker.ValidName(name) {
				add(fmt.Sprintf("%s.%d", field, i), "must be a container name")
			}
		}
	}
	var cfg any
	switch in.Type {
	case Http:
		h := in.Http
		httpURL("http.url", h.Url)
		if h.Body != nil && val(h.Method) != "POST" {
			add("http.body", "only allowed with POST")
		}
		for i, c := range val(h.AcceptedStatusCodes) {
			var lo, hi int
			if n, _ := fmt.Sscanf(c, "%d-%d", &lo, &hi); n == 1 {
				hi = lo
			}
			if lo < 100 || hi > 599 || lo > hi {
				add(fmt.Sprintf("http.acceptedStatusCodes.%d", i), "must be NNN or NNN-NNN within 100-599")
			}
		}
		if h.Headers == nil {
			h.Headers = &map[string]string{}
		}
		cfg = h
	case Tcp:
		host("tcp.host", in.Tcp.Host)
		cfg = check.TCPConfig{Host: in.Tcp.Host, Port: in.Tcp.Port}
	case Ping:
		host("ping.host", in.Ping.Host)
		packets := val(in.Ping.Packets)
		if packets == 0 {
			packets = 3 // spec default; request validation normally fills it
		}
		cfg = check.PingConfig{Host: in.Ping.Host, Packets: packets}
	case Dns:
		d := in.Dns
		host("dns.host", d.Host)
		c := check.DNSConfig{Host: d.Host, RecordType: string(d.RecordType)}
		if d.Resolver != nil && *d.Resolver != "" {
			if _, err := netip.ParseAddrPort(*d.Resolver); err != nil {
				add("dns.resolver", "must be ip:port, e.g. 1.1.1.1:53")
			}
			c.Resolver = d.Resolver
		}
		if d.ExpectedValue != nil && *d.ExpectedValue != "" {
			c.ExpectedValue = d.ExpectedValue
		}
		cfg = c
	case Docker:
		names("docker.containers", in.Docker.Containers)
		cfg = check.DockerConfig{Containers: in.Docker.Containers}
	case Memory:
		m := in.Memory
		c := check.MemoryConfig{Containers: val(m.Containers), Threshold: int64(m.Threshold), Unit: check.Percent}
		names("memory.containers", c.Containers)
		if val(m.Unit) == check.MB {
			c.Unit = check.MB
		} else if m.Threshold > 100 {
			add("memory.threshold", "must be at most 100 percent")
		}
		cfg = c
	case Metric:
		m := in.Metric
		httpURL("metric.url", m.Url)
		c := check.MetricConfig{URL: m.Url, Metric: m.Metric, Labels: val(m.Labels), Aggregate: string(val(m.Aggregate)), Op: string(m.Op), Threshold: m.Threshold}
		if c.Labels == nil {
			c.Labels = map[string]string{}
		}
		for name, value := range c.Labels { // the schema limits the length of a value
			if !labelNameRE.MatchString(name) { // not repeated in the field: it can be huge
				add("metric.labels", "label names use only letters, digits and _, do not start with a digit and have at most 200 characters")
				break
			}
			if strings.ContainsFunc(value, unicode.IsControl) {
				add("metric.labels."+name, "must not contain control characters")
			}
		}
		if c.Aggregate == "" {
			c.Aggregate = check.Max
		}
		cfg = c
	case Disk:
		c := check.DiskConfig{Path: val(in.Disk.Path), Threshold: int64(in.Disk.Threshold)}
		if c.Path == "" {
			c.Path = "/" // spec default; request validation normally fills it
		}
		if strings.ContainsFunc(c.Path, unicode.IsControl) { // the schema requires the leading slash
			add("disk.path", "must not contain control characters")
		}
		cfg = c
	case Push:
		cfg = struct{}{} // the token lives in monitors.push_token, so PUT can never change it
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		panic(err) // plain structs always marshal
	}
	return string(b)
}
