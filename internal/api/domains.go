package api

import (
	"context"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/domain"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// domainStatuses reads every stored domain in one query and returns a lookup by check settings.
func domainStatuses(ctx context.Context, q *store.Queries) (func(check.Config) *DomainStatus, error) {
	rows, err := q.ListDomains(ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]store.Domain, len(rows))
	for _, d := range rows {
		known[d.Name] = d
	}
	now := time.Now()
	return func(cfg check.Config) *DomainStatus {
		name := domain.Of(cfg)
		if name == "" {
			return nil
		}
		out := &DomainStatus{Name: domain.Display(name), State: DomainStatusStateUnchecked}
		d, ok := known[name]
		if !ok {
			return out
		}
		checked := time.UnixMilli(d.CheckedAt).UTC()
		out.State, out.Error, out.CheckedAt = DomainStatusState(d.State), d.Error, &checked
		// The registry no longer stands behind a date from before "not found" or "no date".
		if d.ExpiresAt != nil && (d.State == domain.OK || d.State == domain.Failed) {
			at := time.UnixMilli(*d.ExpiresAt).UTC()
			days := int(domain.DaysLeft(at, now))
			out.ExpiresAt, out.DaysLeft, out.Registrar = &at, &days, d.Registrar
		}
		return out
	}, nil
}
