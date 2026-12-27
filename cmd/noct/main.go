package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // TZ works without system zoneinfo (distroless image)

	"github.com/FlukeJirayu/NOCT/internal/api"
	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/domain"
	"github.com/FlukeJirayu/NOCT/internal/memory"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/purge"
	"github.com/FlukeJirayu/NOCT/internal/realtime"
	"github.com/FlukeJirayu/NOCT/internal/runner"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
	"github.com/FlukeJirayu/NOCT/internal/webui"
	"github.com/FlukeJirayu/NOCT/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthcheck(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "healthcheck:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "reset-password" {
		if err := resetPassword(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "reset-password:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "backup" {
		if err := backup(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "backup:", err)
			os.Exit(1)
		}
		return
	}
	addr := flag.String("addr", envOr("ADDR", ":8080"), "listen address (env ADDR)")
	dataDir := flag.String("data", envOr("DATA_DIR", "data"), "directory for the database (env DATA_DIR)")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(log) // store.Open logs its pre-upgrade backup there
	cfg, err := auth.ParseConfig(os.Getenv("PUBLIC_URL"), os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	if cfg.Secure() && len(cfg.TrustedProxies) == 0 {
		log.Warn("PUBLIC_URL is https but TRUSTED_PROXIES is unset: every login will be refused; set it to the address of the reverse proxy")
	}
	if os.Getenv("TZ") == "" { // alert times use TZ, default Asia/Bangkok
		if loc, err := time.LoadLocation("Asia/Bangkok"); err == nil {
			time.Local = loc
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		log.Error("data dir", "err", err)
		os.Exit(1)
	}
	st, err := store.Open(ctx, filepath.Join(*dataDir, "monitor.db"))
	if err != nil {
		log.Error("open store", "err", err)
		os.Exit(1)
	}
	defer func() { _ = st.Close() }()

	dc, err := docker.New(os.Getenv("DOCKER_HOST"))
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	autoMonitor := api.DockerAutoMonitorOff
	if v := os.Getenv("DOCKER_AUTO_MONITOR"); v == "project" {
		autoMonitor = api.DockerAutoMonitorProject
	} else if v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			log.Error("config", "err", "DOCKER_AUTO_MONITOR must be true, false or project")
			os.Exit(1)
		}
		if on {
			autoMonitor = api.DockerAutoMonitorContainer
		}
	}
	if autoMonitor != api.DockerAutoMonitorOff && dc == nil {
		log.Error("config", "err", "DOCKER_AUTO_MONITOR needs DOCKER_HOST")
		os.Exit(1)
	}

	rdap, err := domain.NewClient(envOr("RDAP_BOOTSTRAP_URL", domain.DefaultBootstrapURL), *dataDir, version)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}

	sessions := &auth.Sessions{Store: st, Config: cfg}
	go sessions.Cleanup(ctx)
	go purge.New(st, log).Run(ctx)
	hub := realtime.NewHub()
	server := &api.Server{Version: version, Store: st, Sessions: sessions, Limiter: &auth.Limiter{}, Hub: hub, Docker: dc, AutoMonitorDefault: autoMonitor, Memory: memory.NewCollector(st, dc, log), Log: log}
	if dc != nil {
		// The settings page overrides DOCKER_AUTO_MONITOR, so say which value is in use.
		stored, err := store.New(st.R).AutoMonitorMode(ctx)
		if err != nil {
			log.Error("read settings", "err", err)
			os.Exit(1)
		}
		mode, source := stored, "settings page"
		if stored == "" {
			mode, source = string(autoMonitor), "DOCKER_AUTO_MONITOR"
		}
		log.Info("docker monitors enabled", "docker_host", os.Getenv("DOCKER_HOST"), "auto_monitor", mode, "auto_monitor_from", source)
	}
	if n, err := store.New(st.R).CountUsers(ctx); err != nil {
		log.Error("count users", "err", err)
		os.Exit(1)
	} else if n == 0 {
		// Whoever reaches setup first becomes the admin, so setup asks for this token:
		// only someone who can read the log has it. A restart makes a new one.
		server.SetupToken = rand.Text()
		log.Warn("no admin account yet: open the web UI and enter this setup token", "setup_token", server.SetupToken)
	}
	memoryDone := make(chan struct{})
	go func() { server.Memory.Run(ctx, time.Minute); close(memoryDone) }()

	server.Notifier = notify.New(st, &http.Client{}, log) // Send sets the 15s timeout
	server.Notifier.BaseURL = cfg.BaseURL()
	notifyDone := make(chan struct{})
	go func() { server.Notifier.Run(ctx); close(notifyDone) }()
	writer := stats.NewWriter(st, log, func(b []stats.Beat) {
		server.PublishBeats(b)
		server.Notifier.Wake()
	})
	go writer.Run()
	server.Writer = writer
	checker := check.NewChecker(dc, server.Memory.Latest)
	server.Runner = runner.New(ctx, st, writer, checker.Probe, log)
	if dc != nil {
		server.Runner.Docker = checker.Docker
	}
	server.Runner.OnMaintenance = server.PublishMonitors
	if err := server.Runner.Start(); err != nil {
		log.Error("load monitors", "err", err)
		os.Exit(1)
	}
	domainsDone := make(chan struct{})
	go func() { domain.NewJob(st, rdap, log).Run(ctx); close(domainsDone) }()
	go server.WatchHealth(ctx, 30*time.Second)
	if dc != nil {
		go server.WatchContainers(ctx, time.Minute)
	}
	apiHandler, err := api.NewHandler(server)
	if err != nil {
		log.Error("api", "err", err)
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/v1/", apiHandler)
	mux.Handle("/metrics", server.Metrics())
	base := cfg.BasePath()
	if ui := web.FS(); ui != nil {
		h, err := webui.Handler(ui, base, server.PublicPage)
		if err != nil {
			log.Error("web UI", "err", err)
			os.Exit(1)
		}
		mux.Handle("/", h)
	} else {
		log.Info("web UI not embedded (build with -tags embed); serving the API only")
	}

	// No WriteTimeout: it would cut the /events and /containers/logs streams. ReadTimeout does
	// not, because net/http clears the read deadline once the request has been read.
	srv := &http.Server{Addr: *addr, Handler: underBasePath(base, mux), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	srv.RegisterOnShutdown(hub.Close) // SSE streams would otherwise hold Shutdown open

	go func() {
		log.Info("listening", "addr", *addr, "version", version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("listen", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()

	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		log.Error("shutdown", "err", err)
	}
	// Order matters: checks stop first, then queued beats are written, then the store closes.
	server.Runner.Wait()
	writer.Close()
	<-memoryDone
	<-domainsDone
	<-notifyDone // sends in progress finish or stay queued for the next start
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// underBasePath lets next serve requests whose path still carries base, for reverse proxies
// that pass the sub-path through. Proxies that strip it reach next directly.
func underBasePath(base string, next http.Handler) http.Handler {
	if base == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == base {
			http.Redirect(w, r, base+"/", http.StatusPermanentRedirect)
			return
		}
		if strings.HasPrefix(r.URL.Path, base+"/") {
			http.StripPrefix(base, next).ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
