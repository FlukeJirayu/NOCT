package auth

import (
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Limiter counts failed logins per client IP: 5 per minute, refilling one every 12s.
type Limiter struct {
	mu sync.Mutex
	m  map[netip.Addr]*rate.Limiter
}

const (
	failBurst = 5
	failEvery = time.Minute / failBurst
	// Above this many tracked IPs, drop the ones that have fully refilled.
	sweepAt = 1024
)

func (l *Limiter) get(ip netip.Addr) *rate.Limiter {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[netip.Addr]*rate.Limiter{}
	}
	if len(l.m) >= sweepAt {
		for k, v := range l.m {
			if v.Tokens() >= failBurst {
				delete(l.m, k)
			}
		}
	}
	r, ok := l.m[ip]
	if !ok {
		r = rate.NewLimiter(rate.Every(failEvery), failBurst)
		l.m[ip] = r
	}
	return r
}

// Blocked reports whether ip has used up its failures, and how long until it may try again.
func (l *Limiter) Blocked(ip netip.Addr) (retryAfter time.Duration, blocked bool) {
	r := l.get(ip)
	if r.Tokens() >= 1 {
		return 0, false
	}
	res := r.Reserve()
	d := res.Delay()
	res.Cancel()
	return d, true
}

// Fail records one failed login from ip.
func (l *Limiter) Fail(ip netip.Addr) { l.get(ip).Allow() }
