package check

import (
	"context"
	"net"
	"strconv"
	"time"
)

type TCPConfig struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// TCP passes when a connection opens within timeout.
func TCP(ctx context.Context, cfg TCPConfig, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return Result{Message: describe(ctx, err, timeout)}
	}
	ms := elapsedMs(start)
	_ = conn.Close()
	return Result{OK: true, ResponseMs: ms, Message: "connected"}
}
