package realtime

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestSlowClientDropped(t *testing.T) {
	h := NewHub()
	c := h.subscribe(client{})
	for range clientBuffer + 1 { // nobody reads c
		h.Publish("heartbeat", map[string]int{"n": 1})
	}
	n := 0
	for range c {
		n++
	}
	if n != clientBuffer {
		t.Errorf("got %d buffered messages then close, want %d", n, clientBuffer)
	}
	if len(h.clients) != 0 {
		t.Error("dropped client still registered")
	}
}

// The page reopens a stream that is silent for 60s, so a quiet one must send ping events.
func TestQuietStreamSendsPingEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		rec := httptest.NewRecorder()
		go NewHub().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "GET", "/", nil))
		time.Sleep(55 * time.Second)
		cancel()
		synctest.Wait()
		if want := ": connected\n\n" + strings.Repeat("event: ping\ndata: {}\n\n", 2); rec.Body.String() != want {
			t.Errorf("got %q, want %q", rec.Body, want)
		}
	})
}

func TestCloseEndsStreams(t *testing.T) {
	h := NewHub()
	srv := httptest.NewServer(h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	r := bufio.NewReader(res.Body)
	if line, _ := r.ReadString('\n'); !strings.HasPrefix(line, ": connected") {
		t.Fatalf("first line %q", line)
	}
	_, _ = r.ReadString('\n')

	h.Publish("monitor.deleted", map[string]int{"monitorId": 3})
	if l, _ := r.ReadString('\n'); l != "event: monitor.deleted\n" {
		t.Errorf("event line %q", l)
	}
	if l, _ := r.ReadString('\n'); l != `data: {"monitorId":3}`+"\n" {
		t.Errorf("data line %q", l)
	}
	_, _ = r.ReadString('\n')

	h.Close()
	if _, err := r.ReadString('\n'); err == nil {
		t.Error("stream still open after Close")
	}
}

func TestHoldEndsOnRevokeAndClose(t *testing.T) {
	h := NewHub()
	a, releaseA := h.Hold(context.Background(), "session:a")
	defer releaseA()
	b, releaseB := h.Hold(context.Background(), "session:b")
	defer releaseB()
	h.Revoke(func(o string) bool { return o == "session:a" })
	if a.Err() == nil {
		t.Error("revoked hold still open")
	}
	if b.Err() != nil {
		t.Error("other hold ended by Revoke")
	}
	h.Close()
	if b.Err() == nil {
		t.Error("hold open after Close")
	}
	if c, release := h.Hold(context.Background(), "x"); c.Err() == nil {
		t.Error("hold opened on a closed hub")
	} else {
		release()
	}
}
