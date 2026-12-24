package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

type incidentPage struct {
	Items      []Incident `json:"items"`
	NextCursor *string    `json:"nextCursor"`
}

func (c *client) incidents(q url.Values) incidentPage {
	c.t.Helper()
	var p incidentPage
	if res := c.do("GET", "/incidents?"+q.Encode(), nil, &p); res.StatusCode != 200 {
		c.t.Fatalf("incidents?%s = %d", q.Encode(), res.StatusCode)
	}
	return p
}

// outage writes one outage through the code that the writer uses. A zero end is ongoing.
func outage(t testing.TB, q *store.Queries, monitorID int64, start, end time.Time) {
	t.Helper()
	msg := "HTTP 503"
	if err := stats.InsertChange(context.Background(), q, monitorID, start, monitor.Change{Status: monitor.Down, Previous: monitor.Up}, &msg); err != nil {
		t.Fatal(err)
	}
	if !end.IsZero() {
		if err := stats.InsertChange(context.Background(), q, monitorID, end, monitor.Change{Status: monitor.Up, Previous: monitor.Down}, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// With 2,000 incidents, paging reaches the first one without a duplicate or a gap, while others
// start in between.
func TestIncidentPaging(t *testing.T) {
	for _, limit := range []int{50, 7} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			c := loggedIn(t)
			ids := make([]int64, 10)
			for i := range ids {
				ids[i] = c.pushMonitor(fmt.Sprint("m", i))
			}
			start := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
			if err := c.store().Tx(t.Context(), func(q *store.Queries) error {
				for i := range 2000 {
					// Groups of 9 start in the same millisecond, so ties cross page edges.
					at := start.Add(time.Duration(i/9) * time.Minute)
					outage(t, q, ids[i%10], at, at.Add(time.Second))
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			// Independent of the handler's query: ids in the order of (started_at, id).
			all := func() (out []int64) {
				rows, err := c.store().R.QueryContext(t.Context(), "SELECT id FROM incidents ORDER BY started_at DESC, id DESC")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err != nil {
						t.Fatal(err)
					}
					out = append(out, id)
				}
				return out
			}
			before := all()

			var got []int64
			q := url.Values{"limit": {fmt.Sprint(limit)}}
			pages, added := 0, 0
			for {
				p := c.incidents(q)
				pages++
				for _, i := range p.Items {
					got = append(got, i.Id)
				}
				if p.NextCursor == nil {
					break
				}
				if len(p.Items) != limit {
					t.Fatalf("page %d has %d items and a next page", pages, len(p.Items))
				}
				q.Set("cursor", *p.NextCursor)
				if pages%5 == 0 { // a new incident, and one in the same millisecond as the page's last
					now := time.Now()
					outage(t, c.store().Queries, ids[pages%10], now, now)
					at := p.Items[limit-1].StartedAt
					outage(t, c.store().Queries, ids[(pages+1)%10], at, at)
					added += 2
				}
			}
			if !slices.Equal(got, before) {
				t.Errorf("paged %d incidents, want the %d that were there at the start, in order", len(got), len(before))
			}
			if len(before) != 2000 || len(all()) != 2000+added || added == 0 {
				t.Errorf("seeded %d, now %d, added %d", len(before), len(all()), added)
			}
			t.Logf("limit %d: %d pages, %d incidents, %d added meanwhile", limit, pages, len(got), added)
		})
	}
}

func TestIncidentFilters(t *testing.T) {
	c := loggedIn(t)
	a, b, gone := c.pushMonitor("a"), c.pushMonitor("b"), c.pushMonitor("gone")
	now := time.Now().Truncate(time.Second)
	ago := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	q := c.store().Queries
	outage(t, q, a, ago(100), ago(99))
	outage(t, q, a, ago(30), ago(20))
	outage(t, q, b, ago(50), time.Time{})
	outage(t, q, gone, ago(10), time.Time{})
	outage(t, q, a, ago(5), ago(4))
	c.do("DELETE", "/monitors/"+itoa(gone), nil, nil)

	rfc := func(h int) string { return ago(h).UTC().Format(time.RFC3339) }
	for _, tc := range []struct {
		q    url.Values
		want string
	}{
		{url.Values{}, "a5 a30 b50 a100 "},
		{url.Values{"monitorId": {itoa(b)}}, "b50 "},
		{url.Values{"monitorId": {"999"}}, ""},
		{url.Values{"ongoing": {"true"}}, "b50 "},
		{url.Values{"ongoing": {"false"}}, "a5 a30 a100 "},
		{url.Values{"ongoing": {"true"}, "monitorId": {itoa(a)}}, ""},
		{url.Values{"ongoing": {"true"}, "from": {rfc(24)}, "to": {rfc(1)}}, "b50 "},
		{url.Values{"ongoing": {"false"}, "from": {rfc(24)}}, "a5 a30 "},
		{url.Values{"monitorId": {itoa(a)}, "from": {rfc(15)}}, "a5 "},
		{url.Values{"from": {rfc(24)}}, "a5 a30 b50 "}, // still going on at from
		{url.Values{"from": {rfc(15)}}, "a5 b50 "},
		{url.Values{"to": {rfc(50)}}, "a100 "}, // to is exclusive
		{url.Values{"from": {rfc(24)}, "to": {rfc(10)}, "ongoing": {"false"}, "monitorId": {itoa(a)}}, "a30 "},
	} {
		got := ""
		for _, i := range c.incidents(tc.q).Items {
			got += fmt.Sprintf("%s%.0f ", i.Monitor.Name, now.Sub(i.StartedAt).Hours())
		}
		if got != tc.want {
			t.Errorf("%s = %q, want %q", tc.q.Encode(), got, tc.want)
		}
	}

	items := c.incidents(url.Values{"limit": {"3"}}).Items
	if i := items[0]; i.Ongoing || i.EndedAt == nil || i.DurationSeconds != 3600 || i.EndReason == nil || *i.EndReason != EndRecovered || i.Monitor.Id != a || *i.Cause != "HTTP 503" {
		t.Errorf("ended incident = %+v", i)
	}
	if i := items[2]; !i.Ongoing || i.EndedAt != nil || i.EndReason != nil || i.DurationSeconds < 50*3600 || i.DurationSeconds > 50*3600+60 {
		t.Errorf("ongoing incident = %+v", i)
	}

	enc := base64.RawURLEncoding.EncodeToString
	for name, q := range map[string]url.Values{
		"limit 0": {"limit": {"0"}}, "limit 201": {"limit": {"201"}},
		"not base64": {"cursor": {"%%%"}}, "empty cursor": {"cursor": {""}}, "no id": {"cursor": {enc([]byte("5"))}},
		"trailing text": {"cursor": {enc([]byte("5:6 OR 1"))}}, "not numbers": {"cursor": {enc([]byte("a:b"))}},
		"from after to": {"from": {rfc(1)}, "to": {rfc(2)}},
	} {
		if code := c.do("GET", "/incidents?"+q.Encode(), nil, nil).StatusCode; code != 422 {
			t.Errorf("%s = %d, want 422", name, code)
		}
	}
	if n := len(c.incidents(url.Values{"limit": {"200"}}).Items); n != 4 {
		t.Errorf("limit 200 = %d items", n)
	}
	key := newKey(t, c, map[string]any{"name": "k"})
	if code := bearer(t, c, "GET", "/api/v1/incidents", key.Token).StatusCode; code != 200 {
		t.Errorf("api key = %d", code)
	}
	if code := newClient(t, c.srv).do("GET", "/incidents", nil, nil).StatusCode; code != 401 {
		t.Errorf("no login = %d", code)
	}
}

// An incident lists the channels of its down alert, each with what became of it.
func TestIncidentNotified(t *testing.T) {
	c := loggedIn(t)
	receiver := func(code int) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		t.Cleanup(s.Close)
		return s.URL
	}
	channel := func(name, to string) int64 {
		var n Notification
		if res := c.do("POST", "/notifications", map[string]any{"name": name, "type": "webhook", "webhook": map[string]any{"url": to}}, &n); res.StatusCode != 201 {
			t.Fatalf("create channel = %d", res.StatusCode)
		}
		return n.Id
	}
	good, bad := channel("good", receiver(200)), channel("bad", receiver(500))
	tg := newTarget(t)
	tg.code.Store(503)
	add := func(name string, ids ...int64) int64 {
		var m Monitor
		if res := c.do("POST", "/monitors", map[string]any{"name": name, "type": "http", "retries": 0, "notificationIds": append([]int64{}, ids...), "http": map[string]any{"url": tg.URL}}, &m); res.StatusCode != 201 {
			t.Fatalf("create monitor = %d", res.StatusCode)
		}
		return m.Id
	}
	both, none := add("both", good, bad), add("none")
	notified := func(id int64) string {
		items := c.incidents(url.Values{"monitorId": {itoa(id)}}).Items
		if len(items) == 0 {
			return "no incident"
		}
		if items[0].Notified == nil {
			return "not recorded"
		}
		out := ""
		for _, n := range *items[0].Notified {
			out += fmt.Sprintf("%s/%s:%s ", n.Name, n.Type, n.Outcome)
		}
		return out
	}

	waitFor(t, "the first outcome", func() bool { return notified(both) == "good/webhook:sent bad/webhook:pending " })
	waitFor(t, "an incident without channels", func() bool { return notified(none) == "" })

	retrying := func() bool {
		var n int
		_ = c.store().R.QueryRow("SELECT count(*) FROM notify_jobs WHERE attempts = 1").Scan(&n)
		return n == 1
	}
	waitFor(t, "the first retry", retrying) // else its write would undo the UPDATE below
	// The last retry, without the minutes of backoff before it. Then the channels go away.
	if _, err := c.store().W.ExecContext(t.Context(), "UPDATE notify_jobs SET attempts = ?, next_attempt_at = 0", len(notify.Backoff)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "giving up", func() bool { return notified(both) == "good/webhook:sent bad/webhook:failed " })
	c.do("DELETE", "/notifications/"+itoa(good), nil, nil)
	if got := notified(both); got != "good/webhook:sent bad/webhook:failed " {
		t.Errorf("after deleting a channel = %q", got)
	}

	// A channel deleted before the alert went out never sends it.
	slow := channel("slow", receiver(500))
	late := add("late", slow)
	waitFor(t, "a retry", retrying)
	if got := notified(late); got != "slow/webhook:pending " {
		t.Errorf("before deleting = %q", got)
	}
	c.do("DELETE", "/notifications/"+itoa(slow), nil, nil)
	if got := notified(late); got != "slow/webhook:failed " {
		t.Errorf("deleted while waiting = %q", got)
	}

	// Nobody knows who was told about an outage from before the upgrade.
	old := c.pushMonitor("old")
	if _, err := c.store().W.ExecContext(t.Context(), "INSERT INTO incidents (monitor_id, started_at, alerts_recorded) VALUES (?, 1, 0)", old); err != nil {
		t.Fatal(err)
	}
	if got := notified(old); got != "not recorded" {
		t.Errorf("incident from before the upgrade = %q", got)
	}
}

// 20,000 status changes of 200 monitors: go test -run - -bench ListIncidents ./internal/api
func BenchmarkListIncidents(b *testing.B) {
	st, err := store.Open(b.Context(), b.TempDir()+"/t.db")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	first := time.Now().Add(-10_000 * time.Minute)
	if err := st.Tx(b.Context(), func(q *store.Queries) error {
		for i := range 200 {
			if _, err := q.CreateMonitor(b.Context(), store.CreateMonitorParams{Name: fmt.Sprint("m", i), Type: "http", IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: "{}"}); err != nil {
				return err
			}
		}
		for i := range 10_000 {
			at := first.Add(time.Duration(i) * time.Minute)
			outage(b, q, int64(i%200)+1, at, at.Add(time.Minute))
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	for ch := range 2 {
		if _, err := st.W.Exec("INSERT INTO incident_notifications SELECT id, ?, id * 2 + ?, 'team', 'webhook', 'sent' FROM incidents", ch, ch); err != nil {
			b.Fatal(err)
		}
	}
	s := &Server{Store: st}
	limit, one, yes, last := 200, int64(1), true, encodeCursor(first.Add(100*time.Minute).UnixMilli(), 101)
	recent := time.Now().Add(-time.Hour)
	for name, p := range map[string]ListIncidentsParams{
		"first page": {}, "last page": {Cursor: &last}, "one monitor": {MonitorId: &one}, "none ongoing": {Ongoing: &yes}, "last hour": {From: &recent},
	} {
		p.Limit = &limit
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if _, err := s.ListIncidents(b.Context(), ListIncidentsRequestObject{Params: p}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
