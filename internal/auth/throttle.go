package auth

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	throttleWindow   = 15 * time.Minute
	subjectFailLimit = 5
	ipFailLimit      = 20

	// ThrottleKeep is how long a failure can matter: it may count toward a lock
	// set one window later, and that lock lasts one more window.
	ThrottleKeep = 2 * throttleWindow
)

type failures struct {
	fails       []time.Time
	lockedUntil time.Time
	inFlight    int
}

// Throttle counts failed attempts in memory per subject (a lower-cased login
// email or a purchase ID) and per IP. An empty subject counts only against the IP.
// Reaching a limit within the window locks that key for the window, counted
// from the failure that reached it.
type Throttle struct {
	// Record, when set, is told of every new failure so it can be restored after a restart.
	Record func(subject, ip string, at time.Time)

	mu          sync.Mutex
	subject, ip map[string]*failures
}

func NewThrottle() *Throttle {
	return &Throttle{subject: map[string]*failures{}, ip: map[string]*failures{}}
}

// Attempt is one attempt admitted by Begin; exactly one of Succeed or Fail ends it.
type Attempt struct {
	t           *Throttle
	subject, ip string
}

// Begin admits an attempt unless the subject or the IP is locked, or its recent
// failures plus the attempts still in flight already reach its limit. Counting
// in-flight attempts under the same lock as the check is what keeps concurrent
// wrong passwords from all being verified before the first failure is recorded.
func (t *Throttle) Begin(subject, ip string, now time.Time) (Attempt, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	subject = strings.ToLower(subject)
	if subject != "" && full(t.subject[subject], subjectFailLimit, now) || full(t.ip[ip], ipFailLimit, now) {
		return Attempt{}, false
	}
	entry(t.subject, subject).inFlight++
	entry(t.ip, ip).inFlight++
	return Attempt{t: t, subject: subject, ip: ip}, true
}

func entry(m map[string]*failures, key string) *failures {
	f := m[key]
	if f == nil {
		f = &failures{}
		m[key] = f
	}
	return f
}

// full also drops the failures that left the window, since recent reuses the slice.
func full(f *failures, limit int, now time.Time) bool {
	if f == nil {
		return false
	}
	f.fails = recent(f.fails, now)
	return now.Before(f.lockedUntil) || len(f.fails)+f.inFlight >= limit
}

// Succeed ends the attempt without counting a failure.
func (a Attempt) Succeed() {
	a.t.mu.Lock()
	defer a.t.mu.Unlock()
	a.t.subject[a.subject].inFlight--
	a.t.ip[a.ip].inFlight--
}

// Fail ends the attempt as failed for the subject and the IP.
func (a Attempt) Fail(now time.Time) {
	now = now.Truncate(time.Millisecond) // the precision Record keeps, so a restart counts the same
	a.t.mu.Lock()
	a.t.subject[a.subject].inFlight--
	a.t.ip[a.ip].inFlight--
	a.t.count(a.subject, a.ip, now)
	a.t.mu.Unlock()
	if a.t.Record != nil {
		a.t.Record(a.subject, a.ip, now)
	}
}

// Restore counts a failure recorded before a restart. Failures must come oldest first.
func (t *Throttle) Restore(subject, ip string, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.count(subject, ip, at)
}

func (t *Throttle) count(subject, ip string, at time.Time) {
	fail(entry(t.subject, subject), subjectFailLimit, at)
	fail(entry(t.ip, ip), ipFailLimit, at)
}

func fail(f *failures, limit int, now time.Time) {
	f.fails = append(recent(f.fails, now), now)
	if len(f.fails) >= limit {
		f.lockedUntil = now.Add(throttleWindow)
	}
}

func recent(ts []time.Time, now time.Time) []time.Time {
	return slices.DeleteFunc(ts, func(at time.Time) bool { return now.Sub(at) >= throttleWindow })
}

// Sweep drops failures older than the window and the keys left with none and
// no attempt in flight. A key with no recent failure is never locked, since a
// lock ends one window after the failure that set it.
func (t *Throttle) Sweep(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range []map[string]*failures{t.subject, t.ip} {
		maps.DeleteFunc(m, func(_ string, f *failures) bool {
			f.fails = recent(f.fails, now)
			return len(f.fails) == 0 && f.inFlight == 0
		})
	}
}

// Len is the number of subjects and IPs held in memory.
func (t *Throttle) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.subject) + len(t.ip)
}
