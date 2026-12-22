package check

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	probing "github.com/prometheus-community/pro-bing"
)

type PingConfig struct {
	Host    string `json:"host"`
	Packets int    `json:"packets"`
}

const pingGap = 250 * time.Millisecond

// PingHint is the fix for a host that does not allow unprivileged ICMP.
const PingHint = "ICMP not permitted: allow unprivileged ping with sysctl net.ipv4.ping_group_range=\"0 2147483647\" (Docker: --sysctl or sysctls in compose)"

// Ping sends cfg.Packets echo requests over an unprivileged ICMP socket and passes when
// at least one reply arrives. ResponseMs is the average round trip.
func Ping(ctx context.Context, cfg PingConfig, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, cfg.Host)
	if err != nil {
		return Result{Message: describe(ctx, err, timeout)}
	}
	if len(ips) == 0 {
		return Result{Message: "no address for " + cfg.Host}
	}
	p := probing.New("")
	p.SetIPAddr(&ips[0])
	p.SetPrivileged(false)
	p.Count = max(cfg.Packets, 1)
	p.Interval = pingGap
	p.Timeout = timeout
	if err := p.RunWithContext(ctx); err != nil {
		if denied(err) {
			return Result{Message: PingHint}
		}
		return Result{Message: describe(ctx, err, timeout)}
	}
	st := p.Statistics()
	if st.PacketsRecv == 0 {
		return Result{Message: fmt.Sprintf("no reply (%d packets lost)", st.PacketsSent)}
	}
	ms := int(st.AvgRtt.Milliseconds())
	return Result{OK: true, ResponseMs: &ms, Message: fmt.Sprintf("%d/%d replies", st.PacketsRecv, st.PacketsSent)}
}

func denied(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) ||
		strings.Contains(err.Error(), "operation not permitted") || strings.Contains(err.Error(), "permission denied")
}
