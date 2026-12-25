package app

import (
	"context"
	"fmt"
	"time"

	"github.com/okamyuji/firstline/internal/auth"
	"github.com/uptrace/bun"
)

const (
	scopeLogin  = "login"
	scopeLookup = "lookup"
)

type authFailure struct {
	Subject  string `bun:"subject"`
	IP       string `bun:"ip"`
	FailedAt int64  `bun:"failed_at"`
}

// recordFailures returns the Throttle.Record that keeps the failures of scope
// for RestoreLimits, as async items.
func (s *Service) recordFailures(scope string) func(subject, ip string, at time.Time) {
	return func(subject, ip string, at time.Time) {
		s.Writer.Send(func(ctx context.Context, tx bun.Tx) error {
			_, err := s.Store.Exec(ctx, tx, "insert_auth_failure", scope, subject, ip, at.UnixMilli())
			return err
		})
	}
}

// RestoreLimits counts the recorded failures again at startup, so a restart
// does not lift a lock.
func (s *Service) RestoreLimits(ctx context.Context) error {
	cutoff := s.Clock().Add(-auth.ThrottleKeep).UnixMilli()
	for scope, t := range map[string]*auth.Throttle{scopeLogin: s.Throttle, scopeLookup: s.Lookups} {
		var rows []authFailure
		if err := s.Store.Select(ctx, s.Store.Write, &rows, "list_auth_failures", scope, cutoff); err != nil {
			return fmt.Errorf("load %s failures: %w", scope, err)
		}
		for _, r := range rows {
			t.Restore(r.Subject, r.IP, time.UnixMilli(r.FailedAt))
		}
	}
	return nil
}

// SweepLimits forgets failures that can no longer lock anyone; the loop calls it every minute.
func (s *Service) SweepLimits(_ context.Context) {
	now := s.Clock()
	s.Throttle.Sweep(now)
	s.Lookups.Sweep(now)
	s.Writer.Send(func(ctx context.Context, tx bun.Tx) error {
		_, err := s.Store.Exec(ctx, tx, "delete_old_auth_failures", now.Add(-auth.ThrottleKeep).UnixMilli())
		return err
	})
}
