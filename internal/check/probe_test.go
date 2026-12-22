package check

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if r := TCP(context.Background(), TCPConfig{Host: "127.0.0.1", Port: port}, time.Second); !r.OK || r.ResponseMs == nil {
		t.Errorf("open port = %+v", r)
	}
	_ = ln.Close()
	if r := TCP(context.Background(), TCPConfig{Host: "127.0.0.1", Port: port}, time.Second); r.OK || r.Message == "" {
		t.Errorf("closed port = %+v", r)
	}
}

// fakeDNS answers every A query with 10.0.0.1, every TXT with "v=spf1", and nothing else.
func fakeDNS(t *testing.T) string {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var p dnsmessage.Parser
			h, err := p.Start(buf[:n])
			if err != nil {
				continue
			}
			q, err := p.Question()
			if err != nil {
				continue
			}
			b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true})
			_ = b.StartQuestions()
			_ = b.Question(q)
			_ = b.StartAnswers()
			rh := dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60}
			switch q.Type {
			case dnsmessage.TypeA:
				_ = b.AResource(rh, dnsmessage.AResource{A: [4]byte{10, 0, 0, 1}})
			case dnsmessage.TypeTXT:
				_ = b.TXTResource(rh, dnsmessage.TXTResource{TXT: []string{"v=spf1"}})
			}
			out, _ := b.Finish()
			_, _ = pc.WriteTo(out, addr)
		}
	}()
	return pc.LocalAddr().String()
}

func TestDNS(t *testing.T) {
	srv := fakeDNS(t)
	str := func(s string) *string { return &s }
	for _, tc := range []struct {
		cfg  DNSConfig
		ok   bool
		want string
	}{
		{DNSConfig{Host: "a.test", RecordType: "A"}, true, "10.0.0.1"},
		{DNSConfig{Host: "a.test", RecordType: "A", ExpectedValue: str("10.0.0.1")}, true, "10.0.0.1"},
		{DNSConfig{Host: "a.test", RecordType: "A", ExpectedValue: str("10.0.0.2")}, false, "expected 10.0.0.2"},
		{DNSConfig{Host: "a.test", RecordType: "TXT", ExpectedValue: str("v=spf1")}, true, "v=spf1"},
		{DNSConfig{Host: "a.test", RecordType: "CNAME"}, false, ""}, // no CNAME must not pass
	} {
		tc.cfg.Resolver = &srv
		r := DNS(context.Background(), tc.cfg, 2*time.Second)
		if r.OK != tc.ok || !strings.Contains(r.Message, tc.want) {
			t.Errorf("%s %s expect %v: got %+v", tc.cfg.RecordType, tc.cfg.Host, tc.cfg.ExpectedValue, r)
		}
	}
}

func TestPingLoopback(t *testing.T) {
	r := Ping(context.Background(), PingConfig{Host: "127.0.0.1", Packets: 2}, 3*time.Second)
	if r.Message == PingHint {
		t.Skip("unprivileged ICMP not allowed here: " + PingHint)
	}
	if !r.OK || r.ResponseMs == nil {
		t.Errorf("ping loopback = %+v", r)
	}
}

func TestTarget(t *testing.T) {
	c, err := Decode("tcp", `{"host":"::1","port":5432}`)
	if err != nil || c.Target() != "[::1]:5432" {
		t.Errorf("tcp target = %q, %v", c.Target(), err)
	}
	if c, _ := Decode("push", `{}`); c.Target() != "push" {
		t.Errorf("push target = %q", c.Target())
	}
}
