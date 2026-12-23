package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

// The test binary acts as noct when NOCT_TEST_MAIN is set, to see real exit codes.
func TestMain(m *testing.M) {
	if os.Getenv("NOCT_TEST_MAIN") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestHealthcheck(t *testing.T) {
	var status atomic.Int32
	var gotPath atomic.Value
	status.Store(200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		w.WriteHeader(int(status.Load()))
	}))
	addr := srv.Listener.Addr().String()
	_, port, _ := strings.Cut(addr, ":")

	run := func(env []string, args ...string) (int, string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], append([]string{"healthcheck"}, args...)...)
		cmd.Env = append(os.Environ(), append([]string{"NOCT_TEST_MAIN=1", "PUBLIC_URL="}, env...)...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		_ = cmd.Run() // the exit code is checked below
		return cmd.ProcessState.ExitCode(), stderr.String()
	}

	if code, out := run([]string{"ADDR=:" + port}); code != 0 || out != "" || gotPath.Load() != "/api/v1/healthz" {
		t.Errorf("healthy: exit %d, path %v, stderr %q", code, gotPath.Load(), out)
	}
	if code, out := run([]string{"ADDR=:1", "PUBLIC_URL=https://status.example.com/noct/"}, "-addr", addr); code != 0 || gotPath.Load() != "/noct/api/v1/healthz" {
		t.Errorf("sub-path and -addr: exit %d, path %v, stderr %q", code, gotPath.Load(), out)
	}
	status.Store(503)
	if code, out := run([]string{"ADDR=:" + port}); code != 1 || out != "healthcheck: server answered 503 Service Unavailable\n" {
		t.Errorf("unhealthy: exit %d, stderr %q", code, out)
	}
	srv.Close()
	if code, out := run([]string{"ADDR=:" + port}); code != 1 || strings.Count(out, "\n") != 1 {
		t.Errorf("closed port: exit %d, stderr %q", code, out)
	}
}
