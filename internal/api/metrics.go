package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Metrics serves Prometheus text format at /metrics (outside /api/v1). Only an API key
// is accepted, never the session cookie.
//
// shortcut: hand-written text format for a few series instead of prometheus/client_golang;
// switch when histograms or Go runtime metrics are wanted.
func (s *Server) Metrics() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeProblem(w, http.StatusMethodNotAllowed, "Method not allowed", "")
			return
		}
		token, ok := auth.BearerToken(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeProblem(w, http.StatusUnauthorized, "Unauthorized", "an API key is required")
			return
		}
		// Either scope will do: only GET and HEAD get here.
		if _, err := s.Sessions.AuthenticateKey(r.Context(), token); err != nil {
			if errors.Is(err, auth.ErrNoKey) {
				writeProblem(w, http.StatusUnauthorized, "Unauthorized", "")
				return
			}
			s.Log.Error("metrics auth", "err", err)
			writeProblem(w, http.StatusInternalServerError, "Internal server error", "")
			return
		}
		rows, err := store.New(s.Store.R).ListMonitors(r.Context())
		if err != nil {
			s.Log.Error("metrics", "err", err)
			writeProblem(w, http.StatusInternalServerError, "Internal server error", "")
			return
		}
		items, err := s.summaries(r.Context(), rows)
		if err != nil {
			s.Log.Error("metrics", "err", err)
			writeProblem(w, http.StatusInternalServerError, "Internal server error", "")
			return
		}
		queued, err := store.New(s.Store.R).CountNotifyJobs(r.Context())
		if err != nil {
			s.Log.Error("metrics", "err", err)
			writeProblem(w, http.StatusInternalServerError, "Internal server error", "")
			return
		}
		var b strings.Builder
		family := func(name, typ, help string) {
			fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
		}
		gauge := func(name, help string) { family(name, "gauge", help) }
		counter := func(name, help string) { family(name, "counter", help) }

		gauge("noct_build_info", "Build information.")
		fmt.Fprintf(&b, "noct_build_info{version=%s} 1\n", quote(s.Version))

		gauge("noct_monitor_up", "1 when the monitor's confirmed status is up, else 0. No series while the latest check got no answer from Docker.")
		for _, m := range items {
			if n := len(m.Recent); n > 0 && m.Recent[n-1].Status == Unknown && m.Status != Paused {
				continue
			}
			fmt.Fprintf(&b, "noct_monitor_up{%s} %d\n", labels(m), oneIf(m.Status == Up))
		}
		gauge("noct_monitor_status", "Current status of each monitor; the series with value 1 names it.")
		for _, m := range items {
			fmt.Fprintf(&b, "noct_monitor_status{%s,status=%s} 1\n", labels(m), quote(string(m.Status)))
		}
		gauge("noct_monitor_maintenance", "1 while a maintenance window covers the monitor, else 0.")
		for _, m := range items {
			fmt.Fprintf(&b, "noct_monitor_maintenance{%s} %d\n", labels(m), oneIf(m.Maintenance != nil && m.Maintenance.Active))
		}
		gauge("noct_monitor_response_ms", "Response time of the latest check in milliseconds.")
		for _, m := range items {
			if m.LastResponseMs != nil {
				fmt.Fprintf(&b, "noct_monitor_response_ms{%s} %d\n", labels(m), *m.LastResponseMs)
			}
		}
		gauge("noct_monitor_uptime_24h_ratio", "Share of up checks over the last 24 hours, 0 to 1.")
		for _, m := range items {
			if m.Uptime24h != nil {
				fmt.Fprintf(&b, "noct_monitor_uptime_24h_ratio{%s} %s\n", labels(m), strconv.FormatFloat(float64(*m.Uptime24h)/100, 'f', 4, 64))
			}
		}
		gauge("noct_monitor_cert_expiry_timestamp_seconds", "When the monitor's TLS certificate expires, as a Unix time.")
		for _, row := range rows {
			if row.CertExpiresAt != nil {
				fmt.Fprintf(&b, "noct_monitor_cert_expiry_timestamp_seconds{id=\"%d\",name=%s,type=%s} %d\n", row.ID, quote(row.Name), quote(row.Type), *row.CertExpiresAt/1000)
			}
		}

		gauge("noct_notifications_queued", "Notifications waiting to be sent, including those waiting for a retry.")
		fmt.Fprintf(&b, "noct_notifications_queued %d\n", queued)
		sent, failed := s.Notifier.Totals()
		counter("noct_notifications_total", "Notifications finished since Noct started, by result: sent, or failed for good after the last retry.")
		fmt.Fprintf(&b, "noct_notifications_total{result=\"sent\"} %d\nnoct_notifications_total{result=\"failed\"} %d\n", sent, failed)

		gauge("noct_database_writable", "1 while the health check can write to the database, else 0.")
		fmt.Fprintf(&b, "noct_database_writable %d\n", oneIf(s.databaseWritable()))
		counter("noct_heartbeat_write_failures_total", "Failed attempts to write check results to the database since Noct started.")
		fmt.Fprintf(&b, "noct_heartbeat_write_failures_total %d\n", s.Writer.Failures())

		gauge("noct_docker_up", "1 when the latest read of the container list worked, else 0. No series without DOCKER_HOST or before the first read.")
		if snap := s.Memory.Latest(); s.Docker != nil && !snap.Time.IsZero() {
			fmt.Fprintf(&b, "noct_docker_up %d\n", oneIf(snap.DockerErr == nil))
		}
		counter("noct_docker_request_failures_total", "Failed Docker API requests since Noct started. No series without DOCKER_HOST.")
		if s.Docker != nil {
			fmt.Fprintf(&b, "noct_docker_request_failures_total %d\n", s.Docker.Failures())
		}

		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(b.String()))
	})
}

func oneIf(b bool) int {
	if b {
		return 1
	}
	return 0
}

func labels(m MonitorSummary) string {
	return fmt.Sprintf("id=\"%d\",name=%s,type=%s", m.Id, quote(m.Name), quote(string(m.Type)))
}

// quote writes a Prometheus label value: backslash, double quote and newline escaped.
func quote(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v) + `"`
}
