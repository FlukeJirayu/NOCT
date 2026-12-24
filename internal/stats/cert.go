package stats

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// CertThresholds are the days-left marks that alert once each.
var CertThresholds = []int{21, 14, 7}

// certDue applies the smallest-threshold rule: of the marks reached (days <= mark), only
// the smallest alerts, and only if it was not sent before; every reached mark is then
// recorded so a larger one never alerts later (a new monitor at 5 days sends one message).
func certDue(days int, sent map[int]bool) (alert int, mark []int) {
	for _, t := range CertThresholds {
		if days <= t {
			mark = append(mark, t)
			if alert == 0 || t < alert {
				alert = t
			}
		}
	}
	if alert != 0 && sent[alert] {
		alert = 0
	}
	return alert, mark
}

func certBeat(ctx context.Context, q *store.Queries, b Beat) error {
	c := b.Cert
	exp := c.ExpiresAt.UnixMilli()
	issuer := c.Issuer
	if err := q.SetMonitorCert(ctx, store.SetMonitorCertParams{CertExpiresAt: &exp, CertIssuer: &issuer, ID: b.MonitorID}); err != nil {
		return err
	}
	if !b.CertAlert {
		return nil
	}
	rows, err := q.ListCertAlerts(ctx, b.MonitorID)
	if err != nil {
		return err
	}
	sent := map[int]bool{}
	for _, r := range rows {
		if r.Fingerprint != c.Fingerprint { // renewed or replaced: start over
			if err := q.ClearCertAlerts(ctx, b.MonitorID); err != nil {
				return err
			}
			sent = map[int]bool{}
			break
		}
		sent[int(r.Days)] = true
	}
	days := int(math.Floor(c.ExpiresAt.Sub(b.Time).Hours() / 24))
	alert, mark := certDue(days, sent)
	if alert == 0 {
		return markCert(ctx, q, b, mark) // larger marks reached without a new alert
	}
	host := b.Subject.Target
	if u, err := url.Parse(host); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	date := c.ExpiresAt.Local().Format(time.DateOnly)
	msg := fmt.Sprintf("cert ของ %s จะหมดอายุในอีก %d วัน (%s)", host, days, date)
	switch {
	case !c.ExpiresAt.After(b.Time):
		msg = fmt.Sprintf("cert ของ %s หมดอายุแล้ว (%s)", host, date)
	case days == 0:
		msg = fmt.Sprintf("cert ของ %s จะหมดอายุภายใน 24 ชั่วโมง (%s)", host, date)
	}
	e := notifyEvent(b, "cert.expiring", msg)
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	queued, err := q.EnqueueMonitorNotify(ctx, store.EnqueueMonitorNotifyParams{Payload: string(payload), Now: time.Now().UnixMilli(), MonitorID: b.MonitorID})
	if err != nil || len(queued) == 0 {
		return err // no channel linked: mark nothing, so linking one later still alerts
	}
	return markCert(ctx, q, b, mark)
}

func markCert(ctx context.Context, q *store.Queries, b Beat, marks []int) error {
	for _, t := range marks {
		if err := q.AddCertAlert(ctx, store.AddCertAlertParams{MonitorID: b.MonitorID, Days: int64(t), Fingerprint: b.Cert.Fingerprint}); err != nil {
			return err
		}
	}
	return nil
}
