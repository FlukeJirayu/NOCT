package stats

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

func TestCertDue(t *testing.T) {
	for _, tc := range []struct {
		days  int
		sent  []int
		alert int
		mark  []int
	}{
		{30, nil, 0, nil},
		{21, nil, 21, []int{21}},
		{15, []int{21}, 0, []int{21}},
		{14, []int{21}, 14, []int{21, 14}},
		{7, []int{21, 14}, 7, []int{21, 14, 7}},
		{3, []int{21, 14, 7}, 0, []int{21, 14, 7}},
		{5, nil, 7, []int{21, 14, 7}},  // several at once: one alert, the smallest
		{10, nil, 14, []int{21, 14}},   // jumps past 21: 21 is marked, never sent later
		{-2, nil, 7, []int{21, 14, 7}}, // already expired
	} {
		sent := map[int]bool{}
		for _, s := range tc.sent {
			sent[s] = true
		}
		alert, mark := certDue(tc.days, sent)
		if alert != tc.alert || !reflect.DeepEqual(mark, tc.mark) {
			t.Errorf("days %d sent %v: alert %d mark %v, want %d %v", tc.days, tc.sent, alert, mark, tc.alert, tc.mark)
		}
	}
}

// End to end through the writer: alerts at 21, 14 and 7 days, one at a time, nothing
// repeated, and a new fingerprint starts over.
func TestCertAlerts(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "t.db"))
	defer func() { _ = st.Close() }()
	m, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "web", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.CreateNotification(ctx, store.CreateNotificationParams{Name: "d", Type: "discord", Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: n.ID}); err != nil {
		t.Fatal(err)
	}

	if err := st.SetAlertLanguage(ctx, notify.Thai); err != nil {
		t.Fatal(err)
	}

	exp := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	beat := func(daysLeft float64, fp string) {
		at := exp.Add(-time.Duration(daysLeft * 24 * float64(time.Hour)))
		run(st, Beat{MonitorID: m.ID, Time: at, Status: monitor.Up, CertAlert: true,
			Subject: notify.Monitor{ID: m.ID, Name: "web", Type: "http", Target: "https://example.com/health"},
			Cert:    &check.Cert{ExpiresAt: exp, Issuer: "R11", Fingerprint: fp}})
	}
	jobs := func() []string {
		rows, err := st.R.QueryContext(ctx, "SELECT payload FROM notify_jobs ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var p string
			_ = rows.Scan(&p)
			var e notify.Event
			_ = json.Unmarshal([]byte(p), &e)
			if e.Event != "cert.expiring" {
				t.Errorf("event %q", e.Event)
			}
			out = append(out, e.Message)
		}
		return out
	}

	for _, d := range []float64{30, 21.5, 20, 14.2, 13, 7.9, 6, 2} {
		beat(d, "aa")
	}
	got := jobs()
	if len(got) != 3 || !strings.Contains(got[0], "อีก 21 วัน") || !strings.Contains(got[1], "อีก 14 วัน") || !strings.Contains(got[2], "อีก 7 วัน") || !strings.Contains(got[0], "cert ของ example.com") || !strings.Contains(got[0], "(2027-03-01)") {
		t.Fatalf("jobs = %q, want one each at 21, 14, 7", got)
	}
	cur, _ := st.GetMonitor(ctx, m.ID)
	if cur.CertExpiresAt == nil || *cur.CertExpiresAt != exp.UnixMilli() || cur.CertIssuer == nil || *cur.CertIssuer != "R11" {
		t.Errorf("monitor cert = %v %v", cur.CertExpiresAt, cur.CertIssuer)
	}

	// Renewed cert with 5 days left (e.g. a short-lived one): history clears, one alert, in the
	// language set since the last one.
	if err := st.SetAlertLanguage(ctx, notify.English); err != nil {
		t.Fatal(err)
	}
	beat(5, "bb")
	if got := jobs(); len(got) != 4 || !strings.Contains(got[3], "expires in 5 days") {
		t.Errorf("after new fingerprint jobs = %q", got)
	}
	beat(4, "bb")
	if got := jobs(); len(got) != 4 {
		t.Errorf("repeat after new fingerprint: %d jobs", len(got))
	}

	// certExpiryAlert off: cert columns still update, no alert.
	run(st, Beat{MonitorID: m.ID, Time: exp.Add(-24 * time.Hour), Status: monitor.Up, Cert: &check.Cert{ExpiresAt: exp, Fingerprint: "cc"}})
	if got := jobs(); len(got) != 4 {
		t.Errorf("alert with certExpiryAlert off: %d jobs", len(got))
	}
}

// With no channel linked nothing is marked, so linking one later still alerts.
func TestCertAlertWaitsForChannel(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "t.db"))
	defer func() { _ = st.Close() }()
	m, _ := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "web", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: "{}"})
	exp := time.Now().Add(5 * 24 * time.Hour)
	beat := func() {
		run(st, Beat{MonitorID: m.ID, Time: time.Now(), Status: monitor.Up, CertAlert: true, Cert: &check.Cert{ExpiresAt: exp, Fingerprint: "aa"}})
	}
	count := func() (n int) {
		_ = st.R.QueryRowContext(ctx, "SELECT count(*) FROM notify_jobs").Scan(&n)
		return n
	}
	beat()
	n, _ := st.CreateNotification(ctx, store.CreateNotificationParams{Name: "d", Type: "discord", Config: "{}"})
	_ = st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: n.ID})
	beat()
	beat()
	if got := count(); got != 1 {
		t.Errorf("jobs = %d, want 1 once a channel is linked", got)
	}
}

// A maintenance window is about the checks, not about a date.
func TestCertAlertInMaintenance(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "t.db"))
	defer func() { _ = st.Close() }()
	m, _ := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "web", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: "{}"})
	n, _ := st.CreateNotification(ctx, store.CreateNotificationParams{Name: "d", Type: "discord", Config: "{}"})
	_ = st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: n.ID})
	exp := time.Now().Add(5 * 24 * time.Hour)
	run(st, Beat{MonitorID: m.ID, Time: time.Now(), Status: monitor.Up, Maintenance: true, CertAlert: true, Cert: &check.Cert{ExpiresAt: exp, Fingerprint: "aa"}})

	var event string
	if err := st.R.QueryRowContext(ctx, "SELECT json_extract(payload, '$.event') FROM notify_jobs").Scan(&event); err != nil || event != "cert.expiring" {
		t.Errorf("queued %q, err %v, want cert.expiring", event, err)
	}
	if got, err := st.GetMonitor(ctx, m.ID); err != nil || got.CertExpiresAt == nil || *got.CertExpiresAt != exp.UnixMilli() {
		t.Errorf("stored expiry = %v, err %v", got.CertExpiresAt, err)
	}
}

func TestCertText(t *testing.T) {
	e := notify.Event{Event: "cert.expiring", Monitor: notify.Monitor{Name: "เว็บหลัก"}, Message: "cert ของ example.com จะหมดอายุในอีก 14 วัน (2027-01-04)"}
	if got := notify.Text(e); got != "[⚠️ Cert] เว็บหลัก: cert ของ example.com จะหมดอายุในอีก 14 วัน (2027-01-04)" {
		t.Errorf("text = %q", got)
	}
}
