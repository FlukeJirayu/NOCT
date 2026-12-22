package check

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"
)

type DNSConfig struct {
	Host          string  `json:"host"`
	RecordType    string  `json:"recordType"` // A | AAAA | CNAME | MX | TXT | NS
	Resolver      *string `json:"resolver"`   // ip:port; nil = system resolver
	ExpectedValue *string `json:"expectedValue"`
}

const maxMessage = 200

// DNS passes when the record resolves and, if ExpectedValue is set, one answer equals it.
// Names compare without the trailing dot and ignoring case; TXT compares exactly.
func DNS(ctx context.Context, cfg DNSConfig, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r := net.DefaultResolver
	if cfg.Resolver != nil && *cfg.Resolver != "" {
		addr := *cfg.Resolver
		r = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}}
	}
	start := time.Now()
	values, err := lookup(ctx, r, cfg.RecordType, cfg.Host)
	if err != nil {
		return Result{Message: describe(ctx, err, timeout)}
	}
	ms := elapsedMs(start)
	msg := strings.Join(values, ", ")
	if len(msg) > maxMessage {
		msg = msg[:maxMessage] + "…"
	}
	res := Result{ResponseMs: ms, Message: msg, OK: cfg.ExpectedValue == nil}
	for _, v := range values {
		if cfg.ExpectedValue != nil && sameAnswer(cfg.RecordType, v, *cfg.ExpectedValue) {
			res.OK = true
		}
	}
	if !res.OK {
		res.Message = "expected " + *cfg.ExpectedValue + ", got " + msg
	}
	return res
}

func lookup(ctx context.Context, r *net.Resolver, typ, host string) ([]string, error) {
	var out []string
	switch typ {
	case "A", "AAAA":
		network := map[string]string{"A": "ip4", "AAAA": "ip6"}[typ]
		ips, err := r.LookupIP(ctx, network, host)
		for _, ip := range ips {
			out = append(out, ip.String())
		}
		return out, err
	case "CNAME":
		name, err := r.LookupCNAME(ctx, host)
		if err != nil {
			return nil, err
		}
		// Go answers with the name itself when there is no CNAME; that is not a pass.
		if trimDot(name) == trimDot(strings.ToLower(host)) {
			return nil, errors.New("no CNAME record")
		}
		return []string{trimDot(name)}, nil
	case "MX":
		mx, err := r.LookupMX(ctx, host)
		for _, m := range mx {
			out = append(out, trimDot(m.Host))
		}
		return out, err
	case "TXT":
		return r.LookupTXT(ctx, host)
	case "NS":
		ns, err := r.LookupNS(ctx, host)
		for _, n := range ns {
			out = append(out, trimDot(n.Host))
		}
		return out, err
	default:
		return nil, errors.New("unsupported record type " + typ)
	}
}

func trimDot(s string) string { return strings.ToLower(strings.TrimSuffix(s, ".")) }

func sameAnswer(typ, got, want string) bool {
	if typ == "TXT" {
		return got == want
	}
	return trimDot(got) == trimDot(want)
}
