package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/auth"
)

// healthcheck implements `noct healthcheck [-addr ADDR]`: it asks the server on this machine
// for its health and fails unless the answer is 200. The image has no shell or curl for that.
func healthcheck(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	addr := fs.String("addr", envOr("ADDR", ":8080"), "listen address of the server (env ADDR)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := auth.ParseConfig(os.Getenv("PUBLIC_URL"), "")
	if err != nil {
		return err
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		// Dial the listen address itself: net.Dial takes ":8080" and "0.0.0.0:8080" as this
		// machine. A bare Transport also ignores HTTP_PROXY.
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "tcp", *addr)
		}},
	}
	res, err := client.Get("http://localhost" + cfg.BasePath() + "/api/v1/healthz")
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("server answered %s", res.Status)
	}
	return nil
}
