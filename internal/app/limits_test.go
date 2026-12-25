package app_test

import (
	"errors"
	"testing"
	"time"

	"github.com/okamyuji/firstline/internal/domain"
)

func TestLoginLockSurvivesARestart(t *testing.T) {
	o := newOrgEnv(t)
	for range 5 {
		if _, err := o.sv.Login(t.Context(), orgEmail, "wrong-password", "10.0.0.1"); !errors.Is(err, domain.ErrBadCredentials) {
			t.Fatal(err)
		}
	}
	o.flush()
	again := o.svc()
	if err := again.RestoreLimits(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := again.Login(t.Context(), orgEmail, orgPass, "10.0.0.2"); !errors.Is(err, domain.ErrTooManyAttempts) {
		t.Errorf("Login after a restart = %v; want ErrTooManyAttempts", err)
	}
	if a, ok := again.Lookups.Begin(orgEmail, "10.0.0.1", o.clock); !ok {
		t.Error("failed logins locked a lookup")
	} else {
		a.Succeed()
	}
}

func TestLookupLockSurvivesARestart(t *testing.T) {
	o := newOrgEnv(t)
	for range 5 {
		a, ok := o.sv.Lookups.Begin("p1", "10.0.0.1", o.clock)
		if !ok {
			t.Fatal("locked before the limit")
		}
		a.Fail(o.clock)
	}
	o.flush()
	again := o.svc()
	if err := again.RestoreLimits(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := again.Lookups.Begin("p1", "10.0.0.2", o.clock); ok {
		t.Error("a restart lifted the lookup lock")
	}
}

// The lock set at 14 minutes lasts until 29, when its first failures are older than one window.
func TestRestoreLimitsReadsBackFarEnoughToRebuildALock(t *testing.T) {
	o := newOrgEnv(t)
	for _, min := range []time.Duration{0, 11, 12, 13, 14} {
		at := now.Add(min * time.Minute)
		a, _ := o.sv.Lookups.Begin("p1", "10.0.0.1", at)
		a.Fail(at)
	}
	o.flush()
	o.clock = now.Add(28 * time.Minute)
	again := o.svc()
	if err := again.RestoreLimits(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := again.Lookups.Begin("p1", "10.0.0.2", o.clock); ok {
		t.Error("a restart lifted the lookup lock")
	}
}

func TestSweepLimitsDropsOldFailuresFromMemoryAndDB(t *testing.T) {
	o := newOrgEnv(t)
	for _, at := range []time.Time{now, now.Add(time.Millisecond)} {
		a, _ := o.sv.Throttle.Begin("a@example.com", "10.0.0.1", at)
		a.Fail(at)
		b, _ := o.sv.Lookups.Begin("p1", "10.0.0.1", at)
		b.Fail(at)
	}
	o.clock = now.Add(30 * time.Minute)
	o.sv.SweepLimits(t.Context())
	o.flush()
	o.wantCount(2, "SELECT COUNT(*) FROM auth_failures WHERE failed_at = ?", now.Add(time.Millisecond).UnixMilli())
	o.wantCount(2, "SELECT COUNT(*) FROM auth_failures")
	if n, m := o.sv.Throttle.Len(), o.sv.Lookups.Len(); n != 0 || m != 0 {
		t.Errorf("kept %d login keys and %d lookup keys in memory", n, m)
	}
}

func TestRestoreLimitsReportsAReadError(t *testing.T) {
	o := newOrgEnv(t)
	o.exec("DROP TABLE auth_failures")
	if err := o.sv.RestoreLimits(t.Context()); err == nil {
		t.Error("RestoreLimits hid the missing table")
	}
}
