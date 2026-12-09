// Package ratelimit spaces Figma API requests across every figctl process
// that shares a profile. The budget of each rate limit tier is kept in a
// small state file in the cache directory, guarded by an OS file lock, so
// parallel processes queue for their turn instead of all receiving 429.
//
// The budget is a GCRA token bucket: one timestamp per tier records when
// the bucket is next empty. Where a file lock is not available, or the
// cache directory is not writable, the limiter steps aside and requests go
// out unthrottled, as they did before it existed.
package ratelimit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tiaanduplessis/figctl/internal/figctl"
	"github.com/tiaanduplessis/figctl/internal/figma"
)

// Rate is the budget of one tier: Burst requests at once, then one every
// Interval.
type Rate struct {
	Interval time.Duration
	Burst    int
}

// PerMinute is a budget of n requests a minute that may all be sent at once.
func PerMinute(n int) Rate {
	return Rate{Interval: time.Minute / time.Duration(n), Burst: n}
}

// DefaultRates are Figma's per-minute limits for a Dev or Full seat on the
// Starter plan, the smallest paid budget. Higher plans allow more, so these
// only queue requests a busy agent would otherwise have had rejected.
var DefaultRates = map[figma.Tier]Rate{
	figma.Tier1: PerMinute(10),
	figma.Tier2: PerMinute(25),
	figma.Tier3: PerMinute(50),
}

// DefaultMaxWait is the longest a request queues before the limiter gives up
// and reports RATE_LIMITED.
const DefaultMaxWait = 60 * time.Second

const (
	stateFile = "ratelimit.json"
	lockFile  = "ratelimit.lock"
	// lockTimeout bounds how long Wait polls for the file lock, which is only
	// ever held for a read and a write. Past it the limiter steps aside.
	lockTimeout = 2 * time.Second
	lockPoll    = 5 * time.Millisecond
)

// Options configure a Limiter.
type Options struct {
	// Dir holds the state and lock files, normally the profile's cache
	// directory.
	Dir string
	// Rates is the budget per tier. Nil means DefaultRates; a tier without
	// a rate is not throttled.
	Rates map[figma.Tier]Rate
	// MaxWait caps the queue wait. Zero means DefaultMaxWait.
	MaxWait time.Duration
	// Now and Sleep override the clock, for tests.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
	// Debugf receives a trace of waits and of the limiter stepping aside.
	Debugf func(format string, args ...any)
}

// Limiter implements figma.Limiter over a shared state file.
type Limiter struct {
	opts Options
}

var _ figma.Limiter = (*Limiter)(nil)

// New returns a limiter keeping its state in opts.Dir.
func New(opts Options) *Limiter {
	if opts.Rates == nil {
		opts.Rates = DefaultRates
	}
	if opts.MaxWait <= 0 {
		opts.MaxWait = DefaultMaxWait
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Sleep == nil {
		opts.Sleep = sleep
	}
	if opts.Debugf == nil {
		opts.Debugf = func(string, ...any) {}
	}
	return &Limiter{opts: opts}
}

// Wait reserves the next slot of the tier and sleeps until it comes. When
// the slot is further away than the limiter will wait, or past the context
// deadline, it reserves nothing and returns RATE_LIMITED at once. A 429
// another process reports while this one sleeps sends it back to the queue
// for a fresh slot after the hold, so callers stay spaced.
func (l *Limiter) Wait(ctx context.Context, tier figma.Tier) error {
	rate, ok := l.opts.Rates[tier]
	if !ok || rate.Interval <= 0 || rate.Burst <= 0 {
		return nil
	}
	giveUp := l.opts.Now().Add(l.opts.MaxWait)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(giveUp) {
		giveUp = deadline
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var wait time.Duration
		var slot time.Time
		granted := false
		err := l.update(ctx, func(st state, now time.Time) bool {
			if ctx.Err() != nil {
				return false
			}
			tat := st.get(tier)
			if tat.Before(now) {
				tat = now
			}
			next := tat.Add(rate.Interval)
			wait = max(next.Add(-time.Duration(rate.Burst)*rate.Interval).Sub(now), 0)
			slot = now.Add(wait)
			if slot.After(giveUp) {
				return false
			}
			st.set(tier, next)
			granted = true
			return true
		})
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			l.opts.Debugf("rate limiter unavailable, sending unthrottled: %v", err)
			return nil
		case !granted:
			return queueFull(tier, wait)
		case wait == 0:
			return nil
		}
		l.opts.Debugf("rate limit: queued %s for a Tier %d slot", wait.Round(time.Millisecond), tier)
		if err := l.opts.Sleep(ctx, wait); err != nil {
			return err
		}
		// A hold published while this caller slept that covers its slot voids
		// it: the caller queues again behind the hold.
		held := false
		err = l.update(ctx, func(st state, _ time.Time) bool {
			held = st.held(tier).After(slot)
			return false
		})
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil || !held:
			return nil
		}
	}
}

func queueFull(tier figma.Tier, wait time.Duration) error {
	secs := int(wait.Round(time.Second) / time.Second)
	e := figctl.Newf(figctl.CodeRateLimited, "too many figctl requests queued for Figma's Tier %d budget; the next slot is in %ds", tier, secs).
		WithHint("Other figctl processes for this profile are using the rate limit. Run renders one at a time and pass several nodes to one command (--node a,b,c) rather than starting commands in parallel; retry after %ds.", secs)
	e.RetryAfterSeconds = secs
	return e
}

// Backoff holds the tier for d after a 429, so the processes sharing the
// budget wait for it instead of each being rejected, including those already
// queued. The bucket restarts empty: requests after the hold are spaced one
// interval apart.
func (l *Limiter) Backoff(tier figma.Tier, d time.Duration) {
	rate, ok := l.opts.Rates[tier]
	if !ok || rate.Interval <= 0 || rate.Burst <= 0 || d <= 0 {
		return
	}
	err := l.update(context.Background(), func(st state, now time.Time) bool {
		until := now.Add(d)
		if until.After(st.held(tier)) {
			st.hold(tier, until)
		}
		if tat := until.Add(time.Duration(rate.Burst-1) * rate.Interval); tat.After(st.get(tier)) {
			st.set(tier, tat)
		}
		return true
	})
	if err != nil {
		l.opts.Debugf("rate limiter unavailable, not sharing the 429: %v", err)
	}
}

// state maps a tier to the time its bucket is next empty, and "<tier>h" to
// the end of a 429 hold, in Unix nanoseconds.
type state map[string]int64

func (s state) get(t figma.Tier) time.Time {
	if n, ok := s[strconv.Itoa(int(t))]; ok {
		return time.Unix(0, n)
	}
	return time.Time{}
}

func (s state) set(t figma.Tier, at time.Time) { s[strconv.Itoa(int(t))] = at.UnixNano() }

func (s state) held(t figma.Tier) time.Time {
	if n, ok := s[strconv.Itoa(int(t))+"h"]; ok {
		return time.Unix(0, n)
	}
	return time.Time{}
}

func (s state) hold(t figma.Tier, until time.Time) { s[strconv.Itoa(int(t))+"h"] = until.UnixNano() }

// update runs fn on the state under the file lock and writes the state back
// when fn reports a change.
func (l *Limiter) update(ctx context.Context, fn func(st state, now time.Time) bool) error {
	if err := os.MkdirAll(l.opts.Dir, 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(l.opts.Dir, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := acquire(ctx, f); err != nil {
		return err
	}
	defer func() { _ = unlock(f) }()

	path := filepath.Join(l.opts.Dir, stateFile)
	st := state{}
	if data, err := os.ReadFile(path); err == nil {
		// A corrupt file starts an empty bucket rather than failing.
		_ = json.Unmarshal(data, &st)
		if st == nil {
			st = state{}
		}
	}
	if !fn(st, l.opts.Now()) {
		return nil
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// acquire takes the exclusive lock, polling so a stuck holder cannot hang
// the caller.
func acquire(ctx context.Context, f *os.File) error {
	deadline := time.Now().Add(lockTimeout)
	for {
		ok, err := tryLock(f)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("lock %s held for over %s", f.Name(), lockTimeout)
		}
		if err := sleep(ctx, lockPoll); err != nil {
			return err
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
