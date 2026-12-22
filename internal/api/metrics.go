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
// shortcut: hand-written text format for a few gauges instead of prometheus/client_golang;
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
		var b strings.Builder
		gauge := func(name, help string) { fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name) }

		gauge("noct_build_info", "Build information.")
		fmt.Fprintf(&b, "noct_build_info{version=%s} 1\n", quote(s.Version))

		gauge("noct_monitor_up", "1 when the monitor's confirmed status is up, else 0.")
		for _, m := range items {
			up := 0
			if m.Status == Up {
				up = 1
			}
			fmt.Fprintf(&b, "noct_monitor_up{%s} %d\n", labels(m), up)
		}
		gauge("noct_monitor_status", "Current status of each monitor; the series with value 1 names it.")
		for _, m := range items {
			fmt.Fprintf(&b, "noct_monitor_status{%s,status=%s} 1\n", labels(m), quote(string(m.Status)))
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
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(b.String()))
	})
}

func labels(m MonitorSummary) string {
	return fmt.Sprintf("id=\"%d\",name=%s,type=%s", m.Id, quote(m.Name), quote(string(m.Type)))
}

// quote writes a Prometheus label value: backslash, double quote and newline escaped.
func quote(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v) + `"`
}
