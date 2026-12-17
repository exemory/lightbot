package watcher

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lightbot/internal/bot"
	"lightbot/internal/dtek"
	"lightbot/internal/i18n"
	"lightbot/internal/mirror"
	"lightbot/internal/render"
	"lightbot/internal/schedule"
	"lightbot/internal/store"
)

var (
	now0  = time.Date(2026, 12, 15, 12, 10, 0, 0, schedule.Kyiv)
	today = schedule.Midnight(now0)
)

func off(ranges ...[2]int) [schedule.SlotsPerDay]schedule.State {
	var s [schedule.SlotsPerDay]schedule.State
	for _, r := range ranges {
		for i := r[0]; i < r[1]; i++ {
			s[i] = schedule.Off
		}
	}
	return s
}

func snap(updated time.Time, byGroup map[schedule.Group][][schedule.SlotsPerDay]schedule.State) schedule.Snapshot {
	s := schedule.Snapshot{Fact: map[schedule.Group][]schedule.Day{}, UpdatedAt: updated, FetchedAt: now0}
	for g, days := range byGroup {
		for i, sl := range days {
			s.Fact[g] = append(s.Fact[g], schedule.Day{Date: schedule.AddDays(today, i), Slots: sl})
		}
	}
	return s
}

// --- Decide ---

func TestDecide(t *testing.T) {
	g := []schedule.Group{"GPV1.1"}
	s1 := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	fp1 := schedule.Fingerprint(s1.Days(g, now0, bot.DaysShown), now0)

	t.Run("unchanged", func(t *testing.T) {
		u := &store.User{Groups: g, Fingerprint: fp1}
		if n, c := Decide(u, s1, s1, nil, now0.Add(time.Hour)); n || !c.IsZero() {
			t.Fatalf("notify=%v change=%+v", n, c)
		}
	})
	t.Run("empty fingerprint is a silent baseline", func(t *testing.T) {
		u := &store.User{Groups: g}
		if n, _ := Decide(u, s1, schedule.Snapshot{}, nil, now0); n {
			t.Fatal("notified on empty fingerprint")
		}
	})
	t.Run("new outage", func(t *testing.T) {
		s2 := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{30, 44})}})
		u := &store.User{Groups: g, Fingerprint: fp1}
		n, c := Decide(u, s2, s1, nil, now0)
		if !n || len(c.Added) != 1 || !c.Added[0].From.Equal(today.Add(15*time.Hour)) {
			t.Fatalf("notify=%v change=%+v", n, c)
		}
	})
	t.Run("tomorrow published", func(t *testing.T) {
		s2 := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44}), off([2]int{0, 4})}})
		u := &store.User{Groups: g, Fingerprint: fp1}
		n, c := Decide(u, s2, s1, nil, now0)
		if !n || len(c.Published) != 1 {
			t.Fatalf("notify=%v change=%+v", n, c)
		}
	})
	t.Run("past slot change ignored", func(t *testing.T) {
		s2 := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{2, 6}, [2]int{34, 44})}})
		u := &store.User{Groups: g, Fingerprint: fp1}
		if n, _ := Decide(u, s2, s1, nil, now0); n {
			t.Fatal("past change notified")
		}
	})
	t.Run("emergency outage start/end and group refresh", func(t *testing.T) {
		u := &store.User{Groups: g, Fingerprint: fp1}
		h := &schedule.House{Number: "18", Groups: []schedule.Group{"GPV1.1"},
			Current: schedule.Outage{Kind: "Аварійні ремонтні роботи", From: now0, To: now0.Add(3 * time.Hour)}}
		n, c := Decide(u, s1, s1, h, now0)
		if !n || !c.OutageStarted || !u.Outage.Equal(h.Current) {
			t.Fatalf("start: notify=%v change=%+v", n, c)
		}
		if n, _ := Decide(u, s1, s1, h, now0); n {
			t.Fatal("same outage notified twice")
		}
		h2 := &schedule.House{Number: "18", Groups: []schedule.Group{"GPV1.1"}}
		if n, c := Decide(u, s1, s1, h2, now0); !n || !c.OutageEnded {
			t.Fatalf("end: notify=%v change=%+v", n, c)
		}
		// Scheduled ("Стабілізаційне") outage is not a notification by itself.
		h3 := &schedule.House{Groups: g, Current: schedule.Outage{Kind: "Стабілізаційне відключення", From: now0}}
		if n, _ := Decide(u, s1, s1, h3, now0); n {
			t.Fatal("scheduled outage notified")
		}
		// Group change from DTEK is applied; schedule of new group differs -> notify.
		s3 := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}, "GPV2.1": {off([2]int{26, 30})}})
		h4 := &schedule.House{Groups: []schedule.Group{"GPV2.1"}}
		n, _ = Decide(u, s3, s1, h4, now0)
		if !n || u.Groups[0] != "GPV2.1" {
			t.Fatalf("group change: notify=%v groups=%v", n, u.Groups)
		}
	})
}

func TestBackoffDelay(t *testing.T) {
	iv := 5 * time.Minute
	if d := BackoffDelay(iv, 0, 0); d != 300*time.Second {
		t.Errorf("min jitter %v", d)
	}
	if d := BackoffDelay(iv, 0, 0.9999); d < 359*time.Second || d > 360*time.Second {
		t.Errorf("max jitter %v", d)
	}
	for n, want := range map[int]time.Duration{1: 10 * time.Minute, 2: 20 * time.Minute, 3: 30 * time.Minute, 10: 30 * time.Minute} {
		if d := BackoffDelay(iv, n, 0.5); d != want {
			t.Errorf("blocked %d: %v, want %v", n, d, want)
		}
	}
}

func TestNextHalfHour(t *testing.T) {
	for in, want := range map[time.Time]time.Time{
		now0:                                     today.Add(12*time.Hour + 30*time.Minute),
		today.Add(12*time.Hour + 30*time.Minute): today.Add(13 * time.Hour),
		today.Add(23*time.Hour + 59*time.Minute): today.Add(24 * time.Hour),
	} {
		if got := NextHalfHour(in); !got.Equal(want) {
			t.Errorf("NextHalfHour(%v) = %v, want %v", in, got, want)
		}
	}
}

// --- poll cycle with fake source and a real bot over a fake sender ---

type fakeSource struct {
	mu     sync.Mutex
	snap   schedule.Snapshot
	err    error
	houses map[string]map[string]schedule.House
	hcalls []string
}

func (f *fakeSource) Snapshot(context.Context) (schedule.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, f.err
}

func (f *fakeSource) Houses(_ context.Context, city, street string) (map[string]schedule.House, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hcalls = append(f.hcalls, city+"|"+street)
	if f.err != nil {
		return nil, f.err
	}
	h, ok := f.houses[city+"|"+street]
	if !ok {
		return nil, dtek.ErrNotFound
	}
	return h, nil
}

type sent struct {
	op     string
	msg    int
	text   string
	silent bool
}

type fakeSender struct {
	mu    sync.Mutex
	calls []sent
	id    int
}

func (f *fakeSender) Send(_ context.Context, _ int64, text string, _ bot.Keyboard, silent bool) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.id++
	f.calls = append(f.calls, sent{"send", f.id, text, silent})
	return f.id, nil
}

func (f *fakeSender) Edit(_ context.Context, _ int64, msg int, text string, _ bot.Keyboard) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, sent{"edit", msg, text, true})
	return nil
}

func (f *fakeSender) Delete(_ context.Context, _ int64, msg int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, sent{op: "delete", msg: msg})
	return nil
}

func (f *fakeSender) AnswerCallback(context.Context, string, string) error { return nil }

func (f *fakeSender) take() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

func opsOf(cs []sent) string {
	var s []string
	for _, c := range cs {
		s = append(s, c.op)
	}
	return strings.Join(s, ",")
}

type rig struct {
	w      *Watcher
	st     *store.Store
	src    *fakeSource
	send   *fakeSender
	now    time.Time
	sleeps []time.Duration
}

func newRig(t *testing.T) *rig {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &rig{st: st, src: &fakeSource{}, send: &fakeSender{id: 500}, now: now0}
	clock := func() time.Time { return r.now }
	r.w = New(Config{
		Source: r.src, Houses: r.src, Store: st, Interval: 5 * time.Minute, Now: clock,
		Sleep: func(_ context.Context, d time.Duration) error { r.sleeps = append(r.sleeps, d); return nil },
	})
	r.w.SetDeliverer(bot.New(bot.Config{Store: st, Sender: r.send, Schedules: r.w, Now: clock}))
	return r
}

func (r *rig) addUser(t *testing.T, id int64, addr schedule.Address, groups []schedule.Group, fp string) {
	t.Helper()
	u := store.NewUser(id, r.now)
	u.Address, u.Groups, u.Fingerprint, u.LiveMsgID = addr, groups, fp, int(id)
	if err := r.st.Put(u); err != nil {
		t.Fatal(err)
	}
}

func TestPollRestartNoSpamThenNotifyOnChange(t *testing.T) {
	r := newRig(t)
	g := []schedule.Group{"GPV1.1"}
	s1 := snap(now0.Add(-time.Hour), map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	// Previous run: snapshot persisted and the user saw it (fingerprint computed earlier).
	if err := r.st.SaveSnapshot(s1); err != nil {
		t.Fatal(err)
	}
	earlier := now0.Add(-40 * time.Minute)
	r.addUser(t, 1, schedule.Address{}, g, schedule.Fingerprint(s1.Days(g, earlier, bot.DaysShown), earlier))

	if err := r.w.LoadCache(); err != nil {
		t.Fatal(err)
	}
	if cur, stale := r.w.Current(); cur.IsZero() || stale {
		t.Fatal("cache not loaded")
	}
	// First snapshot after startup, unchanged: silent edit only.
	r.src.snap = s1
	r.w.Poll(context.Background())
	cs := r.send.take()
	if opsOf(cs) != "edit" {
		t.Fatalf("restart poll: %s", opsOf(cs))
	}
	// Same again: nothing at all (text unchanged).
	r.w.Poll(context.Background())
	if cs := r.send.take(); len(cs) != 0 {
		t.Fatalf("repeat poll: %v", cs)
	}
	// Real change: new notifying message, old one deleted.
	r.src.snap = snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{30, 44})}})
	r.w.Poll(context.Background())
	cs = r.send.take()
	if opsOf(cs) != "send,delete" || cs[0].silent || !strings.HasPrefix(cs[0].text, "⚡ Schedule changed: power off 15:00–17:00") || cs[1].msg != 1 {
		t.Fatalf("change poll: %+v", cs)
	}
	// Persisted.
	if s, ok, _ := r.st.LoadSnapshot(); !ok || !s.UpdatedAt.Equal(now0) {
		t.Fatalf("snapshot not persisted: %v", s.UpdatedAt)
	}
	// Day rollover without schedule change: silent edit, no notification.
	r.now = today.Add(24*time.Hour + 10*time.Minute)
	r.w.Poll(context.Background())
	if cs := r.send.take(); opsOf(cs) != "edit" {
		t.Fatalf("rollover: %s", opsOf(cs))
	}
}

func TestPollBlockedBackoffAndStale(t *testing.T) {
	r := newRig(t)
	g := []schedule.Group{"GPV1.1"}
	s1 := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	r.src.snap = s1
	r.addUser(t, 1, schedule.Address{}, g, "")
	r.w.Poll(context.Background())
	r.send.take()

	r.src.err = fmt.Errorf("x: %w", dtek.ErrBlocked)
	for i := 1; i <= StaleAfter; i++ {
		r.w.Poll(context.Background())
		if _, stale := r.w.Current(); stale {
			t.Fatalf("stale after %d failures", i)
		}
	}
	if cs := r.send.take(); len(cs) != 0 {
		t.Fatalf("failures before stale sent %v", cs)
	}
	if d := r.w.NextDelay(); d != 20*time.Minute {
		t.Fatalf("backoff %v", d)
	}
	r.w.Poll(context.Background()) // 3rd failure -> stale -> silent re-render with footer
	cur, stale := r.w.Current()
	if !stale || cur.IsZero() {
		t.Fatal("expected stale with last good snapshot kept")
	}
	cs := r.send.take()
	if opsOf(cs) != "edit" || !strings.Contains(cs[0].text, render.StaleFooter(i18n.EN)) {
		t.Fatalf("stale render: %+v", cs)
	}
	for i := 0; i < 5; i++ {
		r.w.Poll(context.Background())
	}
	if d := r.w.NextDelay(); d != MaxBackoff {
		t.Fatalf("backoff cap %v", d)
	}
	// Recovery: footer disappears, no notification (fingerprint unchanged).
	r.src.err = nil
	r.w.Poll(context.Background())
	cs = r.send.take()
	if opsOf(cs) != "edit" || strings.Contains(cs[0].text, render.StaleFooter(i18n.EN)) {
		t.Fatalf("recovery: %+v", cs)
	}
	if d := r.w.NextDelay(); d > 360*time.Second {
		t.Fatalf("delay after recovery %v", d)
	}
}

func TestPollHousesRefreshPacingAndOutage(t *testing.T) {
	r := newRig(t)
	g := []schedule.Group{"GPV1.1"}
	s1 := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	r.src.snap = s1
	fp := schedule.Fingerprint(s1.Days(g, now0, bot.DaysShown), now0)
	a1 := schedule.Address{City: "м. Біла Церква", Street: "вул. Чорних Запорожців", House: "18"}
	a2 := schedule.Address{City: "м. Біла Церква", Street: "вул. Чорних Запорожців", House: "20"}
	a3 := schedule.Address{City: "с. Гореничі", Street: "вул. Салютна", House: "1"}
	r.addUser(t, 1, a1, g, fp)
	r.addUser(t, 2, a2, g, fp)
	r.addUser(t, 3, a3, g, fp)
	r.addUser(t, 4, schedule.Address{}, g, fp) // manual queue: no houses request
	emergency := schedule.Outage{Kind: "Аварійні ремонтні роботи", From: now0.Add(-time.Hour), To: now0.Add(5 * time.Hour)}
	r.src.houses = map[string]map[string]schedule.House{
		"м. Біла Церква|вул. Чорних Запорожців": {
			"18": {Number: "18", Groups: g, Current: emergency},
			"20": {Number: "20", Groups: g},
		},
		"с. Гореничі|вул. Салютна": {"1": {Number: "1", Groups: []schedule.Group{"GPV1.1"}}},
	}
	r.w.Poll(context.Background())
	if len(r.src.hcalls) != 2 {
		t.Fatalf("houses calls %v (want one per distinct street)", r.src.hcalls)
	}
	if len(r.sleeps) != 1 || r.sleeps[0] != DefaultPacing {
		t.Fatalf("pacing sleeps %v", r.sleeps)
	}
	cs := r.send.take()
	var notified int
	for _, c := range cs {
		if c.op == "send" {
			notified++
			if c.silent || !strings.Contains(c.text, "⚠️ Аварійні ремонтні роботи") {
				t.Fatalf("outage notification %+v", c)
			}
		}
	}
	if notified != 1 {
		t.Fatalf("want exactly one notification (user 1), got %d: %+v", notified, cs)
	}
	u, _, _ := r.st.Get(1)
	if !u.Outage.Equal(emergency) {
		t.Fatalf("outage not stored: %+v", u.Outage)
	}
	// Blocked during houses refresh: stop early, keep users' data, no notifications.
	r.src.hcalls = nil
	r.src.mu.Lock()
	r.src.houses = nil
	r.src.mu.Unlock()
	blockedSrc := &blockHouses{fakeSource: r.src}
	r.w.houses = blockedSrc
	r.w.Poll(context.Background())
	if blockedSrc.n != 1 {
		t.Fatalf("houses after ErrBlocked: %d calls", blockedSrc.n)
	}
	for _, c := range r.send.take() {
		if c.op == "send" {
			t.Fatalf("notification while houses blocked: %+v", c)
		}
	}
	if u, _, _ := r.st.Get(1); !u.Outage.Equal(emergency) {
		t.Fatal("outage dropped without fresh data")
	}
}

// Regression: a non-blocked, non-NotFound houses failure (site down, failed
// page re-bootstrap) used to be retried for every remaining street in the same
// cycle, each attempt possibly re-fetching the whole DTEK page.
func TestPollHousesStopsOnGenericError(t *testing.T) {
	r := newRig(t)
	g := []schedule.Group{"GPV1.1"}
	r.src.snap = snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	for i := int64(1); i <= 3; i++ {
		r.addUser(t, i, schedule.Address{City: "c", Street: fmt.Sprintf("s%d", i), House: "1"}, g, "")
	}
	src := &errHouses{fakeSource: r.src, err: errors.New("dtek: page HTTP 502")}
	r.w.houses = src
	r.w.Poll(context.Background())
	if src.n != 1 {
		t.Fatalf("houses calls after generic error: %d, want 1", src.n)
	}
	// NotFound is per-street: keep going.
	src.n, src.err = 0, dtek.ErrNotFound
	r.w.Poll(context.Background())
	if src.n != 3 {
		t.Fatalf("houses calls with ErrNotFound: %d, want 3", src.n)
	}
}

type errHouses struct {
	*fakeSource
	err error
	n   int
}

func (e *errHouses) Houses(context.Context, string, string) (map[string]schedule.House, error) {
	e.n++
	return nil, e.err
}

type blockHouses struct {
	*fakeSource
	n int
}

func (b *blockHouses) Houses(context.Context, string, string) (map[string]schedule.House, error) {
	b.n++
	return nil, dtek.ErrBlocked
}

func TestTickSilentRerender(t *testing.T) {
	r := newRig(t)
	g := []schedule.Group{"GPV1.1"}
	r.src.snap = snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	r.addUser(t, 1, schedule.Address{}, g, "")
	r.w.Poll(context.Background())
	r.send.take()
	r.now = today.Add(17 * time.Hour) // outage started
	r.w.Tick(context.Background())
	cs := r.send.take()
	if opsOf(cs) != "edit" || !strings.Contains(cs[0].text, "Power is off") {
		t.Fatalf("tick: %+v", cs)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	r := newRig(t)
	r.src.err = errors.New("down")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.w.Run(ctx) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}

// Mirror mode: no HouseSource. Users with an address saved in dtek mode keep
// their stored groups, no houses lookups happen, mirror failures back off and
// go stale like DTEK blocks do.
func TestPollWithoutDirectoryMirrorErrors(t *testing.T) {
	r := newRig(t)
	r.w.houses = nil
	g := []schedule.Group{"GPV1.1"}
	r.src.snap = snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	r.addUser(t, 1, schedule.Address{City: "c", Street: "s", House: "1"}, g, "")
	r.addUser(t, 2, schedule.Address{}, []schedule.Group{"GPV1.1"}, "")
	r.w.Poll(context.Background())
	if len(r.src.hcalls) != 0 || len(r.sleeps) != 0 {
		t.Fatalf("houses lookups without directory: %v sleeps=%v", r.src.hcalls, r.sleeps)
	}
	if cs := r.send.take(); opsOf(cs) != "edit,edit" {
		t.Fatalf("initial render: %s", opsOf(cs))
	}
	u, _, _ := r.st.Get(1)
	if u.Address.City != "c" || u.Groups[0] != "GPV1.1" || u.Fingerprint == "" {
		t.Fatalf("legacy address user: %+v", u)
	}

	r.src.err = fmt.Errorf("x: %w", mirror.ErrUnavailable)
	for i := 1; i <= StaleAfter; i++ {
		r.w.Poll(context.Background())
	}
	if d := r.w.NextDelay(); d != 20*time.Minute {
		t.Fatalf("backoff %v", d)
	}
	r.w.Poll(context.Background())
	if cur, stale := r.w.Current(); !stale || cur.IsZero() {
		t.Fatal("expected stale with last good snapshot kept")
	}
	if cs := r.send.take(); opsOf(cs) != "edit,edit" || !strings.Contains(cs[0].text, render.StaleFooter(i18n.EN)) {
		t.Fatalf("stale render: %+v", cs)
	}
	// Other (non-sentinel) errors still count as failures but do not back off.
	r.src.err = errors.New("other")
	r.w.Poll(context.Background())
	if d := r.w.NextDelay(); d < 5*time.Minute || d > 6*time.Minute {
		t.Fatalf("delay on generic error %v", d)
	}
}

// A source-flagged stale snapshot (lagging mirror) shows the footer even
// though polling succeeds; a fresh one removes it without notifying.
func TestPollSourceStaleFooter(t *testing.T) {
	r := newRig(t)
	g := []schedule.Group{"GPV1.1"}
	s := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	r.src.snap = s
	r.addUser(t, 1, schedule.Address{}, g, "")
	r.w.Poll(context.Background())
	r.send.take()

	s.SourceStale = true
	r.src.snap = s
	r.w.Poll(context.Background())
	if _, stale := r.w.Current(); !stale {
		t.Fatal("source-stale snapshot not reported stale")
	}
	if cs := r.send.take(); opsOf(cs) != "edit" || !strings.Contains(cs[0].text, render.StaleFooter(i18n.EN)) {
		t.Fatalf("stale footer: %+v", cs)
	}
	s.SourceStale = false
	r.src.snap = s
	r.w.Poll(context.Background())
	if cs := r.send.take(); opsOf(cs) != "edit" || strings.Contains(cs[0].text, render.StaleFooter(i18n.EN)) {
		t.Fatalf("fresh again: %+v", cs)
	}
}

// The announcement banner is display-only: appearing, changing or
// disappearing with an unchanged schedule is a silent in-place edit, never a
// new (notifying) message, and does not alter the stored fingerprint.
func TestPollNoticeChangeIsSilentEdit(t *testing.T) {
	r := newRig(t)
	g := []schedule.Group{"GPV1.1"}
	s := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	r.src.snap = s
	r.addUser(t, 1, schedule.Address{}, g, "")
	r.w.Poll(context.Background()) // baseline render
	r.send.take()
	u0, _, _ := r.st.Get(1)
	if u0.Fingerprint == "" {
		t.Fatal("baseline fingerprint not stored")
	}

	for i, notice := range []string{"В частині Бучанського району застосовуються екстрені відключення.", "Інший текст", ""} {
		s.Notice = notice
		r.src.snap = s
		if notify, _ := Decide(&u0, s, s, nil, r.now); notify {
			t.Fatalf("step %d: Decide wants notification for notice change", i)
		}
		r.w.Poll(context.Background())
		cs := r.send.take()
		if opsOf(cs) != "edit" || cs[0].msg != 1 {
			t.Fatalf("step %d: want single edit of live message, got %+v", i, cs)
		}
		if has := strings.Contains(cs[0].text, "📢"); has != (notice != "") || !strings.Contains(cs[0].text, notice) {
			t.Fatalf("step %d: edited text has wrong banner:\n%s", i, cs[0].text)
		}
		u, _, _ := r.st.Get(1)
		if u.Fingerprint != u0.Fingerprint || u.LiveMsgID != 1 {
			t.Fatalf("step %d: fingerprint/live message changed: %q %d", i, u.Fingerprint, u.LiveMsgID)
		}
	}
}

// The watcher pushes updates without any incoming message: the live message
// is rendered in the language stored for each user, English when none is
// stored (users saved before languages existed).
func TestPollRendersInStoredLanguage(t *testing.T) {
	r := newRig(t)
	g := []schedule.Group{"GPV1.1"}
	s1 := snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{34, 44})}})
	r.src.snap = s1
	for id, lang := range map[int64]string{1: "", 2: "uk", 3: "ru", 4: "xx"} {
		r.addUser(t, id, schedule.Address{}, g, "")
		if _, err := r.st.Update(id, func(u *store.User) error { u.Lang = lang; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	r.w.Poll(context.Background())
	want := map[int]string{1: "📍 Queue 1.1\n", 2: "📍 Черга 1.1\n", 3: "📍 Очередь 1.1\n", 4: "📍 Queue 1.1\n"}
	cs := r.send.take()
	if len(cs) != 4 {
		t.Fatalf("baseline: %+v", cs)
	}
	for _, c := range cs {
		if c.op != "edit" || !strings.HasPrefix(c.text, want[c.msg]) {
			t.Errorf("user %d: %s %q", c.msg, c.op, c.text)
		}
	}
	// A real change notifies each user in their language.
	r.src.snap = snap(now0, map[schedule.Group][][schedule.SlotsPerDay]schedule.State{"GPV1.1": {off([2]int{30, 44})}})
	r.w.Poll(context.Background())
	first := map[string]bool{}
	for _, c := range r.send.take() {
		if c.op == "send" {
			first[strings.SplitN(c.text, "\n", 2)[0]] = true
		}
	}
	for _, line := range []string{
		"⚡ Schedule changed: power off 15:00–17:00",
		"⚡ Графік змінився: відключення 15:00–17:00",
		"⚡ График изменился: отключение 15:00–17:00",
	} {
		if !first[line] {
			t.Errorf("missing notification %q in %v", line, first)
		}
	}
	// Stale footer in the stored language.
	r.src.err = errors.New("down")
	for i := 0; i <= StaleAfter; i++ {
		r.w.Poll(context.Background())
	}
	footers := map[int]bool{}
	for _, c := range r.send.take() {
		for id, l := range map[int]string{1: "", 2: "uk", 3: "ru", 4: ""} {
			if c.msg != 0 && strings.HasSuffix(c.text, render.StaleFooter(i18n.Normalize(l))) {
				footers[id] = true
			}
		}
	}
	if len(footers) != 4 {
		t.Fatalf("stale footers: %v", footers)
	}
}
