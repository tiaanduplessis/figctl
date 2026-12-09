package ratelimit_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tiaanduplessis/figctl/internal/figctl"
	"github.com/tiaanduplessis/figctl/internal/figma"
	"github.com/tiaanduplessis/figctl/internal/figma/figmatest"
	"github.com/tiaanduplessis/figctl/internal/ratelimit"
)

// fakeClock advances only when the limiter sleeps.
type fakeClock struct {
	now    time.Time
	sleeps []time.Duration
}

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

func TestWaitSpendsBurstThenSpacesRequests(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	l := ratelimit.New(ratelimit.Options{
		Dir:     t.TempDir(),
		Rates:   map[figma.Tier]ratelimit.Rate{figma.Tier1: {Interval: time.Second, Burst: 3}},
		MaxWait: 10 * time.Second,
		Now:     clock.Now,
		Sleep:   clock.Sleep,
	})
	ctx := context.Background()
	for range 5 {
		if err := l.Wait(ctx, figma.Tier1); err != nil {
			t.Fatal(err)
		}
	}
	if want := []time.Duration{time.Second, time.Second}; !slices.Equal(clock.sleeps, want) {
		t.Fatalf("sleeps = %v, want %v", clock.sleeps, want)
	}
	// An untracked tier is never held.
	if err := l.Wait(ctx, figma.Tier2); err != nil || len(clock.sleeps) != 2 {
		t.Fatalf("tier 2: %v, sleeps %v", err, clock.sleeps)
	}

	// A 429 holds the tier for its Retry-After, then requests are spaced.
	l.Backoff(figma.Tier1, 5*time.Second)
	clock.sleeps = nil
	for range 2 {
		if err := l.Wait(ctx, figma.Tier1); err != nil {
			t.Fatal(err)
		}
	}
	if want := []time.Duration{5 * time.Second, time.Second}; !slices.Equal(clock.sleeps, want) {
		t.Fatalf("after backoff sleeps = %v, want %v", clock.sleeps, want)
	}

	// A queue longer than MaxWait fails at once and reserves nothing.
	l.Backoff(figma.Tier1, time.Minute)
	clock.sleeps = nil
	err := l.Wait(ctx, figma.Tier1)
	var e *figctl.Error
	if !errors.As(err, &e) || e.Code != figctl.CodeRateLimited || e.RetryAfterSeconds != 60 || len(clock.sleeps) != 0 {
		t.Fatalf("over MaxWait: %v, sleeps %v", err, clock.sleeps)
	}
	if !strings.Contains(e.Hint, "--node a,b,c") {
		t.Fatalf("hint: %s", e.Hint)
	}
}

func TestQueuedCallerHonoursAHoldPublishedWhileItSleeps(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	dir := t.TempDir()
	rates := map[figma.Tier]ratelimit.Rate{figma.Tier1: {Interval: time.Second, Burst: 1}}
	other := ratelimit.New(ratelimit.Options{Dir: dir, Rates: rates, Now: clock.Now, Sleep: clock.Sleep})
	published := false
	l := ratelimit.New(ratelimit.Options{Dir: dir, Rates: rates, Now: clock.Now, Sleep: func(ctx context.Context, d time.Duration) error {
		// Another process receives a 429 with Retry-After 5s just as this
		// caller starts waiting for its reserved slot.
		if !published {
			published = true
			other.Backoff(figma.Tier1, 5*time.Second)
		}
		return clock.Sleep(ctx, d)
	}})
	ctx := context.Background()
	for range 2 {
		if err := l.Wait(ctx, figma.Tier1); err != nil {
			t.Fatal(err)
		}
	}
	// The slot at +1s fell inside the 5s hold, so the caller queues again
	// and gets the first slot after it.
	if want := []time.Duration{time.Second, 4 * time.Second}; !slices.Equal(clock.sleeps, want) {
		t.Fatalf("sleeps = %v, want %v: the queued caller must wait out the hold", clock.sleeps, want)
	}
	// The next caller is spaced one interval after it, not sent alongside.
	clock.sleeps = nil
	if err := l.Wait(ctx, figma.Tier1); err != nil {
		t.Fatal(err)
	}
	if want := []time.Duration{time.Second}; !slices.Equal(clock.sleeps, want) {
		t.Fatalf("after the hold sleeps = %v, want %v", clock.sleeps, want)
	}

	// The queue budget covers the whole call, including a requeue.
	clock.sleeps = nil
	published = false
	capped := ratelimit.New(ratelimit.Options{Dir: dir, Rates: rates, MaxWait: 3 * time.Second, Now: clock.Now, Sleep: func(ctx context.Context, d time.Duration) error {
		if !published {
			published = true
			other.Backoff(figma.Tier1, 5*time.Second)
		}
		return clock.Sleep(ctx, d)
	}})
	var e *figctl.Error
	if err := capped.Wait(ctx, figma.Tier1); !errors.As(err, &e) || e.Code != figctl.CodeRateLimited {
		t.Fatalf("a requeue past MaxWait: %v, sleeps %v", err, clock.sleeps)
	}

	// A cancelled context reserves nothing.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := l.Wait(cancelled, figma.Tier1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

// A caller that wakes after a hold has ended must still give up the slot the
// hold covered, or it sends alongside the first caller after the hold.
func TestLateWakerRequeuesBehindTheHold(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	dir := t.TempDir()
	rates := map[figma.Tier]ratelimit.Rate{figma.Tier1: {Interval: time.Second, Burst: 1}}
	other := ratelimit.New(ratelimit.Options{Dir: dir, Rates: rates, Now: clock.Now, Sleep: clock.Sleep})
	ctx := context.Background()
	published := false
	late := ratelimit.New(ratelimit.Options{Dir: dir, Rates: rates, Now: clock.Now, Sleep: func(ctx context.Context, d time.Duration) error {
		if !published {
			// While this caller sleeps toward its +1s slot, a 429 holds the
			// tier until +4s and another caller takes the +4s slot.
			published = true
			other.Backoff(figma.Tier1, 4*time.Second)
			if err := other.Wait(ctx, figma.Tier1); err != nil {
				return err
			}
		}
		return clock.Sleep(ctx, d)
	}})
	if err := late.Wait(ctx, figma.Tier1); err != nil { // takes the burst
		t.Fatal(err)
	}
	if err := late.Wait(ctx, figma.Tier1); err != nil { // slot +1s, wakes at +5s
		t.Fatal(err)
	}
	clock.sleeps = nil
	if err := other.Wait(ctx, figma.Tier1); err != nil {
		t.Fatal(err)
	}
	if want := []time.Duration{time.Second}; !slices.Equal(clock.sleeps, want) {
		t.Fatalf("next caller sleeps = %v, want %v: the late waker must have taken a fresh slot", clock.sleeps, want)
	}
}

func TestUnwritableDirStepsAside(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	l := ratelimit.New(ratelimit.Options{Dir: filepath.Join(file, "sub"), Rates: map[figma.Tier]ratelimit.Rate{figma.Tier1: {Interval: time.Hour, Burst: 1}}, Now: clock.Now, Sleep: clock.Sleep})
	for range 3 {
		if err := l.Wait(context.Background(), figma.Tier1); err != nil {
			t.Fatal(err)
		}
	}
	if len(clock.sleeps) != 0 {
		t.Fatalf("an unusable limiter must not wait: %v", clock.sleeps)
	}
}

// testInterval is the slot spacing in the wall-clock tests. The limiter spaces
// reserved slots exactly, but a caller can wake late from its sleep, so sends
// are spaced only within scheduling jitter. Every check below tolerates a
// wake-up up to one interval late: then any window of one interval holds at
// most two sends.
const testInterval = 100 * time.Millisecond

// strictServer answers renders with 429 when a third arrives within one
// testInterval of two others, a rate limit with no burst allowance and one
// interval of slack for late wake-ups.
func strictServer(t *testing.T) (*figmatest.Server, func() (ok, limited int, arrivals []time.Time)) {
	s := figmatest.NewServer(t)
	var mu sync.Mutex
	var okCount, limited int
	var arrivals []time.Time
	s.Handle(http.MethodGet, "/v1/images/"+figmatest.FileKey, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if len(arrivals) >= 2 && now.Sub(arrivals[len(arrivals)-2]) < testInterval {
			limited++
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"status":429,"err":"Rate limit exceeded"}`))
			return
		}
		okCount++
		arrivals = append(arrivals, now)
		_, _ = w.Write([]byte(`{"err":null,"images":{"2:2":"` + s.URL + `/images/2-2.png"}}`))
	})
	return s, func() (int, int, []time.Time) {
		mu.Lock()
		defer mu.Unlock()
		return okCount, limited, slices.Clone(arrivals)
	}
}

// renderInParallel runs workers clients at once, each with its own limiter
// built by newLimiter (nil for none), as separate figctl processes would.
func renderInParallel(s *figmatest.Server, workers, each int, newLimiter func() figma.Limiter) []error {
	var wg sync.WaitGroup
	errs := make([]error, workers*each)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			opts := figma.Options{BaseURL: s.URL, Token: figmatest.Token, MaxAttempts: 1}
			if newLimiter != nil {
				opts.Limiter = newLimiter()
			}
			c := figma.New(opts)
			for i := range each {
				_, errs[w*each+i] = c.GetImages(context.Background(), figmatest.FileKey, []string{"2:2"}, figma.ImageOptions{Format: "png", Scale: 1})
			}
		}()
	}
	wg.Wait()
	return errs
}

func TestSharedLimiterQueuesParallelClients(t *testing.T) {
	const workers, each = 4, 3

	// Without a limiter, parallel clients trip the rate limit.
	s, stats := strictServer(t)
	renderInParallel(s, workers, each, nil)
	if _, limited, _ := stats(); limited == 0 {
		t.Fatal("control: parallel clients without a limiter should have been rate limited")
	}

	// With limiters sharing one directory, every request is spaced and none
	// is rejected. Each client opens the lock file itself, as a separate
	// process would.
	s, stats = strictServer(t)
	dir := t.TempDir()
	errs := renderInParallel(s, workers, each, func() figma.Limiter {
		return ratelimit.New(ratelimit.Options{Dir: dir, Rates: map[figma.Tier]ratelimit.Rate{figma.Tier1: {Interval: testInterval, Burst: 1}}})
	})
	for _, err := range errs {
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
	}
	ok, limited, arrivals := stats()
	if limited != 0 || ok != workers*each {
		t.Fatalf("ok = %d, 429s = %d, want %d and 0", ok, limited, workers*each)
	}
	if total := arrivals[len(arrivals)-1].Sub(arrivals[0]); total < time.Duration(workers*each-2)*testInterval {
		t.Fatalf("%d requests took %s; the limiter did not space them", len(arrivals), total)
	}
}

const helperEnv = "FIGCTL_RATELIMIT_HELPER_DIR"

// TestHelperProcess is a figctl stand-in for TestSeparateProcessesShareTheBudget:
// it takes five Tier 1 slots and prints when it got each.
func TestHelperProcess(t *testing.T) {
	dir := os.Getenv(helperEnv)
	if dir == "" {
		t.Skip("helper for TestSeparateProcessesShareTheBudget")
	}
	l := ratelimit.New(ratelimit.Options{Dir: dir, Rates: map[figma.Tier]ratelimit.Rate{figma.Tier1: {Interval: testInterval, Burst: 1}}})
	for range 5 {
		if err := l.Wait(context.Background(), figma.Tier1); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("slot %d\n", time.Now().UnixNano())
	}
}

func TestSeparateProcessesShareTheBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("starts subprocesses")
	}
	dir := t.TempDir()
	outs := make([][]byte, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range outs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "-test.count=1") //nolint:gosec // the test binary itself
			cmd.Env = append(os.Environ(), helperEnv+"="+dir)
			outs[i], errs[i] = cmd.Output()
		}()
	}
	wg.Wait()
	var slots []int64
	for i, out := range outs {
		if errs[i] != nil {
			t.Fatalf("helper %d: %v\n%s", i, errs[i], out)
		}
		for _, line := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(line, "slot "); ok {
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				slots = append(slots, n)
			}
		}
	}
	if len(slots) != 10 {
		t.Fatalf("got %d slots, want 10: %s %s", len(slots), outs[0], outs[1])
	}
	slices.Sort(slots)
	for i := 2; i < len(slots); i++ {
		if span := time.Duration(slots[i] - slots[i-2]); span < testInterval {
			t.Fatalf("slots %d to %d from two processes came within %s, want at most two per %s", i-2, i, span, testInterval)
		}
	}
}
