// Package api implements the HTTP API described in api/openapi.yaml.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"

	"github.com/getkin/kin-openapi/routers/legacy"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/memory"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/realtime"
	"github.com/FlukeJirayu/NOCT/internal/runner"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

const basePath = "/api/v1"

// Server implements StrictServerInterface.
type Server struct {
	Version  string
	Store    *store.Store
	Sessions *auth.Sessions
	Limiter  *auth.Limiter
	// SetupToken is what Setup requires while no user exists. Empty refuses every setup.
	SetupToken string
	Runner     *runner.Runner
	Writer     *stats.Writer
	Hub        *realtime.Hub
	Notifier   *notify.Worker
	Docker     *docker.Client // nil when DOCKER_HOST is unset
	// AutoMonitorDefault is the mode of DOCKER_AUTO_MONITOR. It applies until the setting
	// is changed on the settings page; "" is off.
	AutoMonitorDefault DockerAutoMonitor
	Memory             *memory.Collector
	Log                *slog.Logger

	logStreams atomic.Int32
	lastWrite  atomic.Pointer[time.Time] // see WatchHealth; nil until it runs
	public     publicPage
	editMu     sync.Mutex // keeps a PUT and the auto-monitor from changing monitors at the same time
}

// NewHandler returns the /api/v1 handler. Middleware order, outermost first:
// request id, panic recovery, 415, CSRF, then route lookup with auth and spec validation.
var _ StrictServerInterface = (*Server)(nil)

func NewHandler(s *Server) (http.Handler, error) {
	if err := s.loadPublicPage(context.Background()); err != nil {
		return nil, err
	}
	spec, err := GetSwagger()
	if err != nil {
		return nil, err
	}
	spec.Servers = nil // matched against paths with basePath stripped
	router, err := legacy.NewRouter(spec)
	if err != nil {
		return nil, err
	}

	strict := NewStrictHandlerWithOptions(s, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			writeProblem(w, http.StatusBadRequest, "Bad request", err.Error())
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			s.Log.Error("handler", "request_id", requestIDFrom(r.Context()), "method", r.Method, "path", logPath(r.URL.Path), "err", err)
			writeProblem(w, http.StatusInternalServerError, "Internal server error", "")
		},
	})
	h := HandlerWithOptions(strict, StdHTTPServerOptions{
		BaseURL:    basePath,
		BaseRouter: http.NewServeMux(),
		// The spec check has passed, but it reads only the first value of a repeated parameter.
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			writeProblem(w, http.StatusUnprocessableEntity, "Validation failed", err.Error())
		},
	})
	// /events streams, so it bypasses the strict handler (which buffers); contract still
	// authenticates it from the spec.
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+basePath+"/events", func(w http.ResponseWriter, r *http.Request) {
		s.Hub.Serve(w, r, ownerFrom(r.Context()), readOnlyFrom(r.Context()))
	})
	mux.HandleFunc("GET "+basePath+"/containers/logs", s.serveContainerLogs)
	mux.Handle("/", h)
	return requestID(recoverer(requireJSON(csrf(s.contract(router, mux))), s.Log)), nil
}

type ctxKey int

const (
	keyRequestID ctxKey = iota
	keyClientIP
	keyUserID
	keySessionToken
	keyBaseURL
	keyCredential
	keyReadOnly
)

func requestIDFrom(ctx context.Context) string { v, _ := ctx.Value(keyRequestID).(string); return v }
func clientIPFrom(ctx context.Context) netip.Addr {
	v, _ := ctx.Value(keyClientIP).(netip.Addr)
	return v
}

// baseURLFrom is PUBLIC_URL, or else the scheme and Host of the request.
func baseURLFrom(ctx context.Context) string { v, _ := ctx.Value(keyBaseURL).(string); return v }

func baseURL(cfg auth.Config, r *http.Request) string {
	if cfg.PublicURL != nil {
		return strings.TrimSuffix(cfg.PublicURL.String(), "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// logPath keeps push tokens out of logs: anyone holding one can report for that monitor.
func logPath(p string) string {
	if strings.HasPrefix(p, basePath+"/push/") {
		return basePath + "/push/***"
	}
	return p
}

func userIDFrom(ctx context.Context) int64 { v, _ := ctx.Value(keyUserID).(int64); return v }

// ownerFrom names the credential of the request: "session:<token id>" or "key:<id>".
func ownerFrom(ctx context.Context) string { v, _ := ctx.Value(keyCredential).(string); return v }

// readOnlyFrom reports whether the credential is a read-only API key, which must not see secrets.
func readOnlyFrom(ctx context.Context) bool { v, _ := ctx.Value(keyReadOnly).(bool); return v }

func sessionOwner(token string) string { return "session:" + auth.TokenID(token) }
func apiKeyOwner(id int64) string      { return "key:" + strconv.FormatInt(id, 10) }
func sessionTokenFrom(ctx context.Context) string {
	v, _ := ctx.Value(keySessionToken).(string)
	return v
}

func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		id := hex.EncodeToString(b)
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyRequestID, id)))
	})
}

// recoverer logs a panic with the request id and answers 500 without internals.
func recoverer(next http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				log.Error("panic", "request_id", requestIDFrom(r.Context()), "method", r.Method, "path", logPath(r.URL.Path), "panic", v)
				writeProblem(w, http.StatusInternalServerError, "Internal server error", "")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func writeProblem(w http.ResponseWriter, status int, title, detail string) {
	p := Problem{Title: title, Status: status}
	if detail != "" {
		p.Detail = &detail
	}
	writeProblemValue(w, p)
}

func writeProblemValue(w http.ResponseWriter, p Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}
