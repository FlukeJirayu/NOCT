package auth

import (
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Limiter counts failed logins per client: 5 per minute, refilling one every 12s.
// A client is an IPv4 address or an IPv6 /64, the smallest block usually given to one site.
type Limiter struct {
	mu sync.Mutex
	m  map[netip.Addr]*bucket
}

type bucket struct {
	failures *rate.Limiter
	pending  int // attempts reserved but not released yet
}

// free is how many more attempts may start, counting pending ones as failures.
func (b *bucket) free() float64 { return b.failures.Tokens() - float64(b.pending) }

const (
	failBurst = 5
	failEvery = time.Minute / failBurst
	// Above this many tracked clients, drop the ones that have fully refilled.
	sweepAt = 1024
)

func clientKey(ip netip.Addr) netip.Addr {
	ip = ip.Unmap()
	if ip.Is6() {
		p, _ := ip.Prefix(64) // cannot fail: 64 is valid for every IPv6 address
		ip = p.Addr()
	}
	return ip
}

// Reserve claims one attempt for ip before its password is checked, so parallel attempts
// cannot pass together. When ok, the caller must call Release; otherwise retryAfter is how
// long until ip may try again.
func (l *Limiter) Reserve(ip netip.Addr) (retryAfter time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[netip.Addr]*bucket{}
	}
	if len(l.m) >= sweepAt {
		for k, b := range l.m {
			if b.free() >= failBurst {
				delete(l.m, k)
			}
		}
	}
	key := clientKey(ip)
	b, found := l.m[key]
	if !found {
		b = &bucket{failures: rate.NewLimiter(rate.Every(failEvery), failBurst)}
		l.m[key] = b
	}
	if free := b.free(); free < 1 {
		return time.Duration((1 - free) * float64(failEvery)), false
	}
	b.pending++
	return 0, true
}

// Release ends an attempt from Reserve. Only a failed one counts against ip.
func (l *Limiter) Release(ip netip.Addr, failed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.m[clientKey(ip)] // never swept while an attempt is pending
	b.pending--
	if failed {
		b.failures.Allow()
	}
}
