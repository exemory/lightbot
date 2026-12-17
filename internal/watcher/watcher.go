// Package watcher polls the schedule source, detects schedule changes per user and drives
// the live messages: notify on real changes, silent edits otherwise.
package watcher

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"lightbot/internal/bot"
	"lightbot/internal/dtek"
	"lightbot/internal/mirror"
	"lightbot/internal/schedule"
	"lightbot/internal/store"
)

// Source is the schedule provider (implemented by *dtek.Client and
// *mirror.Client).
type Source interface {
	Snapshot(ctx context.Context) (schedule.Snapshot, error)
}

// HouseSource is the optional per-address lookup (implemented by
// *dtek.Client). Without it users' stored groups are used as they are.
type HouseSource interface {
	Houses(ctx context.Context, city, street string) (map[string]schedule.House, error)
}

// Deliverer applies decisions to a chat's live message (implemented by *bot.Bot).
type Deliverer interface {
	Sync(ctx context.Context, chatID int64, fn bot.SyncFunc) error
}

// Tunables.
const (
	MaxBackoff    = 30 * time.Minute
	StaleAfter    = 2 // failed poll cycles after which data is flagged stale (> StaleAfter)
	DefaultPacing = time.Second
	jitterFrac    = 0.10
)

// Config holds watcher dependencies.
type Config struct {
	Source   Source      // required
	Houses   HouseSource // optional: nil disables the per-street houses refresh
	Store    *store.Store
	Interval time.Duration
	Pacing   time.Duration // pause between Houses requests (default 1s)
	Log      *slog.Logger
	Now      func() time.Time                                 // default time.Now
	Sleep    func(ctx context.Context, d time.Duration) error // default: timer sleep
}

// Watcher polls the source and fans out to users. It implements
// bot.Schedules.
type Watcher struct {
	src      Source
	houses   HouseSource
	store    *store.Store
	interval time.Duration
	pacing   time.Duration
	log      *slog.Logger
	now      func() time.Time
	sleep    func(ctx context.Context, d time.Duration) error
	deliver  Deliverer

	mu       sync.RWMutex
	cur      schedule.Snapshot
	failures int // consecutive failed poll cycles
	blocked  int // consecutive dtek.ErrBlocked / mirror.ErrUnavailable cycles (for backoff)
}

// New creates a watcher. Call SetDeliverer before Run.
func New(c Config) *Watcher {
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Sleep == nil {
		c.Sleep = sleepCtx
	}
	if c.Pacing == 0 {
		c.Pacing = DefaultPacing
	}
	if c.Interval <= 0 {
		c.Interval = 5 * time.Minute
	}
	return &Watcher{
		src: c.Source, houses: c.Houses, store: c.Store, interval: c.Interval, pacing: c.Pacing,
		log: c.Log.With("component", "watcher"), now: c.Now, sleep: c.Sleep,
	}
}

// SetDeliverer sets the live message deliverer.
func (w *Watcher) SetDeliverer(d Deliverer) { w.deliver = d }

// Current implements bot.Schedules. Data is stale after more than
// StaleAfter failed cycles, or when the source itself flags it (a lagging
// mirror).
func (w *Watcher) Current() (schedule.Snapshot, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.cur, w.failures > StaleAfter || w.cur.SourceStale
}

// LoadCache loads the persisted snapshot so a restart neither blanks
// schedules nor (since prev == persisted) produces spurious diffs.
func (w *Watcher) LoadCache() error {
	snap, ok, err := w.store.LoadSnapshot()
	if err != nil || !ok {
		return err
	}
	w.mu.Lock()
	w.cur = snap
	w.mu.Unlock()
	w.log.Info("loaded cached snapshot", "updated", snap.UpdatedAt, "fetched", snap.FetchedAt)
	return nil
}

// Run polls until ctx is done: immediately, then every interval (+0..20%
// jitter, exponential backoff up to 30m while blocked/unavailable), plus a silent
// re-render at every :00/:30 Kyiv time.
func (w *Watcher) Run(ctx context.Context) error {
	if err := w.LoadCache(); err != nil {
		w.log.Warn("load cached snapshot", "err", err)
	}
	poll := time.NewTimer(0)
	defer poll.Stop()
	tick := time.NewTimer(NextHalfHour(w.now()).Sub(w.now()))
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-poll.C:
			w.Poll(ctx)
			poll.Reset(w.NextDelay())
		case <-tick.C:
			w.Tick(ctx)
			now := w.now()
			// +1s guards against timer firing a hair early and re-hitting the same boundary.
			tick.Reset(NextHalfHour(now.Add(time.Second)).Sub(now))
		}
	}
}

// NextHalfHour returns the next :00 or :30 boundary strictly after t
// (Kyiv offsets are whole hours, so UTC truncation is exact).
func NextHalfHour(t time.Time) time.Time { return t.Truncate(30 * time.Minute).Add(30 * time.Minute) }

// NextDelay is the wait before the next poll.
func (w *Watcher) NextDelay() time.Duration {
	w.mu.RLock()
	blocked := w.blocked
	w.mu.RUnlock()
	return BackoffDelay(w.interval, blocked, rand.Float64())
}

// BackoffDelay returns interval plus 0..20% jitter (r in [0,1); never
// shorter than interval), or while blocked (n consecutive ErrBlocked /
// mirror.ErrUnavailable cycles) interval*2^n capped at MaxBackoff.
func BackoffDelay(interval time.Duration, blocked int, r float64) time.Duration {
	if blocked > 0 {
		d := interval
		for i := 0; i < blocked && d < MaxBackoff; i++ {
			d *= 2
		}
		return min(d, MaxBackoff)
	}
	return time.Duration(float64(interval) * (1 + 2*jitterFrac*r))
}

// Poll runs one poll cycle: snapshot, houses refresh, fan-out.
func (w *Watcher) Poll(ctx context.Context) {
	snap, err := w.src.Snapshot(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		w.mu.Lock()
		w.failures++
		if errors.Is(err, dtek.ErrBlocked) || errors.Is(err, mirror.ErrUnavailable) {
			w.blocked++
		} else {
			w.blocked = 0
		}
		failures := w.failures
		w.mu.Unlock()
		w.log.Warn("snapshot failed", "err", err, "failures", failures)
		if failures == StaleAfter+1 {
			w.Tick(ctx) // stale footer appears
		}
		return
	}
	w.mu.Lock()
	prev := w.cur
	w.cur = snap
	w.failures, w.blocked = 0, 0
	w.mu.Unlock()
	if err := w.store.SaveSnapshot(snap); err != nil {
		w.log.Error("persist snapshot", "err", err)
	}

	users, err := w.users()
	if err != nil {
		w.log.Error("list users", "err", err)
		return
	}
	houses := w.refreshHouses(ctx, users)
	for _, u := range users {
		if ctx.Err() != nil {
			return
		}
		var house *schedule.House
		if hs, ok := houses[streetKey{u.Address.City, u.Address.Street}]; ok {
			if h, ok := hs[u.Address.House]; ok {
				house = &h
			}
		}
		addr := u.Address
		fn := func(cu *store.User, now time.Time) (bool, schedule.Change) {
			if cu.Address != addr {
				house = nil // address changed meanwhile: house data is not for it
			}
			return Decide(cu, snap, prev, house, now)
		}
		if err := w.deliver.Sync(ctx, u.ChatID, fn); err != nil {
			w.log.Warn("deliver", "chat", u.ChatID, "err", err)
		}
	}
}

// Tick silently re-renders every active user's live message. No source calls.
func (w *Watcher) Tick(ctx context.Context) {
	users, err := w.users()
	if err != nil {
		w.log.Error("list users", "err", err)
		return
	}
	for _, u := range users {
		if ctx.Err() != nil {
			return
		}
		if err := w.deliver.Sync(ctx, u.ChatID, nil); err != nil {
			w.log.Warn("re-render", "chat", u.ChatID, "err", err)
		}
	}
}

// Decide is the per-user notify-vs-edit decision for a poll. It refreshes
// u.Groups / u.Outage from fresh house data (when non-nil) and reports a
// notification when the fingerprint of the user's schedule (today's
// remaining + tomorrow's slots, publication horizon) changed against the
// last shown one, or an emergency outage started/ended. An empty stored
// fingerprint (never rendered) is a silent baseline.
func Decide(u *store.User, cur, prev schedule.Snapshot, house *schedule.House, now time.Time) (bool, schedule.Change) {
	oldGroups := u.Groups
	if house != nil && len(house.Groups) > 0 && !slices.Equal(house.Groups, u.Groups) {
		u.Groups = slices.Clone(house.Groups)
	}
	var change schedule.Change
	notify := false
	if u.Fingerprint != "" {
		days := cur.Days(u.Groups, now, bot.DaysShown)
		fp := schedule.Fingerprint(days, now)
		if schedule.FingerprintChanged(u.Fingerprint, fp, now) {
			notify = true
			change = schedule.Diff(prev.Days(oldGroups, now, bot.DaysShown), days, now)
		}
	}
	if house != nil {
		change = change.WithOutage(u.Outage, house.Current)
		if change.OutageStarted || change.OutageEnded {
			notify = true
		}
		u.Outage = house.Current
	}
	return notify, change
}

type streetKey struct{ city, street string }

// users returns active users (configured, not blocked).
func (w *Watcher) users() ([]store.User, error) {
	var out []store.User
	err := w.store.ForEach(func(u store.User) error {
		if !u.Blocked && len(u.Groups) > 0 {
			out = append(out, u)
		}
		return nil
	})
	return out, err
}

// refreshHouses fetches houses for each distinct (city, street), sequentially
// with pacing. Without a HouseSource it does nothing. It stops early on any error other than ErrNotFound. Failed
// streets are absent.
func (w *Watcher) refreshHouses(ctx context.Context, users []store.User) map[streetKey]map[string]schedule.House {
	out := make(map[streetKey]map[string]schedule.House)
	if w.houses == nil {
		return out
	}
	seen := make(map[streetKey]bool)
	first := true
	for _, u := range users {
		k := streetKey{u.Address.City, u.Address.Street}
		if k.city == "" || k.street == "" || seen[k] {
			continue
		}
		seen[k] = true
		if !first {
			if err := w.sleep(ctx, w.pacing); err != nil {
				return out
			}
		}
		first = false
		hs, err := w.houses.Houses(ctx, k.city, k.street)
		if err != nil {
			w.log.Warn("houses refresh failed", "city", k.city, "street", k.street, "err", err)
			// Only "no such street/houses" is per-street. Any other failure
			// (blocked, site down, failed re-bootstrap) would repeat for every
			// remaining street — each possibly re-fetching the whole page — so
			// stop and retry next cycle instead of hammering the site.
			if !errors.Is(err, dtek.ErrNotFound) || ctx.Err() != nil {
				return out
			}
			continue
		}
		out[k] = hs
	}
	return out
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
