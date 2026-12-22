package api

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

type sse struct {
	event string
	data  string
}

// stream opens /events and delivers parsed messages until the test ends.
func (c *client) stream(t *testing.T) <-chan sse {
	req, _ := http.NewRequest("GET", c.srv.URL+"/api/v1/events", nil)
	res, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" || res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("events = %d %v", res.StatusCode, res.Header)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	out := make(chan sse, 64)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(res.Body)
		var m sse
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				m.event = line[len("event: "):]
			case strings.HasPrefix(line, "data: "):
				m.data = line[len("data: "):]
			case line == "" && m.event != "":
				out <- m
				m = sse{}
			}
		}
	}()
	return out
}

// next returns the next message matching event, skipping others, within 5s.
func next(t *testing.T, ch <-chan sse, event string, into any) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-ch:
			if !ok {
				t.Fatalf("stream ended waiting for %s", event)
			}
			if m.event == event {
				if err := json.Unmarshal([]byte(m.data), into); err != nil {
					t.Fatal(err)
				}
				return
			}
		case <-timeout:
			t.Fatalf("no %s event within 5s", event)
		}
	}
}

// Events follow every change, and each arrives after the data is stored.
func TestEvents(t *testing.T) {
	c := loggedIn(t)
	tg := newTarget(t)

	anon := newClient(t, c.srv)
	if res := anon.do("GET", "/events", nil, nil); res.StatusCode != 401 {
		t.Errorf("events without session = %d, want 401", res.StatusCode)
	}

	ch := c.stream(t)
	var m Monitor
	c.do("POST", "/monitors", map[string]any{"name": "site", "type": "http", "http": map[string]any{"url": tg.URL}}, &m)

	var up MonitorUpdatedEvent
	next(t, ch, "monitor.updated", &up)
	if up.Monitor.Id != m.Id || up.Monitor.Status != Pending || up.Monitor.Target != tg.URL {
		t.Errorf("created event = %+v", up.Monitor)
	}
	var hb HeartbeatEvent
	next(t, ch, "heartbeat", &hb)
	if hb.MonitorId != m.Id || hb.Status != Up || hb.ResponseMs == nil || hb.Message != nil {
		t.Errorf("heartbeat = %+v", hb)
	}
	next(t, ch, "monitor.updated", &up)
	if up.Monitor.Status != Up || len(up.Monitor.Recent) != 1 || up.Monitor.Uptime24h == nil {
		t.Fatalf("status change event = %+v, want up with the beat already stored", up.Monitor)
	}
	if !up.Monitor.Recent[0].Time.Equal(hb.Time) {
		t.Errorf("heartbeat time %v differs from stored %v; clients dedupe on it", hb.Time, up.Monitor.Recent[0].Time)
	}

	c.do("POST", "/monitors/"+strconv.FormatInt(m.Id, 10)+"/pause", nil, nil)
	next(t, ch, "monitor.updated", &up)
	if up.Monitor.Status != Paused {
		t.Errorf("pause event status = %s", up.Monitor.Status)
	}

	c.do("DELETE", "/monitors/"+strconv.FormatInt(m.Id, 10), nil, nil)
	var del MonitorDeletedEvent
	next(t, ch, "monitor.deleted", &del)
	if del.MonitorId != m.Id {
		t.Errorf("deleted event = %+v", del)
	}
}
