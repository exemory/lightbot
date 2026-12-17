package schedule

import (
	"strings"
	"testing"
)

func TestFingerprintIgnoresPastSlots(t *testing.T) {
	// Outage 06:00-10:30 today, 17:00-22:00 today.
	p := withRange(12, 21, 'x')
	p = p[:34] + strings.Repeat("x", 10) + p[44:]
	days := []Day{factDay(t, dec15, p), {Date: dec16, Planned: true}}

	fp1 := Fingerprint(days, kyiv(2026, 12, 15, 5, 0))
	fp2 := Fingerprint(days, kyiv(2026, 12, 15, 12, 0)) // morning outage has passed
	if fp1 == fp2 {
		t.Fatalf("expected the encoding itself to drop the ended interval")
	}
	if FingerprintChanged(fp1, fp2, kyiv(2026, 12, 15, 12, 0)) {
		t.Fatalf("time passing must not be a change:\n%s\n%s", fp1, fp2)
	}

	// DTEK rewriting a past slot is not a change.
	p2 := withRange(10, 21, 'x') // morning outage "started" earlier, already past
	p2 = p2[:34] + strings.Repeat("x", 10) + p2[44:]
	fp3 := Fingerprint([]Day{factDay(t, dec15, p2), {Date: dec16, Planned: true}}, kyiv(2026, 12, 15, 12, 0))
	if FingerprintChanged(fp1, fp3, kyiv(2026, 12, 15, 12, 0)) {
		t.Fatal("past-slot edit must not be a change")
	}

	// A change to a future slot is a change.
	p4 := p[:34] + strings.Repeat("x", 12) + p[46:] // until 23:00
	fp4 := Fingerprint([]Day{factDay(t, dec15, p4), {Date: dec16, Planned: true}}, kyiv(2026, 12, 15, 12, 0))
	if !FingerprintChanged(fp1, fp4, kyiv(2026, 12, 15, 12, 0)) {
		t.Fatal("future change not detected")
	}
	// Maybe vs Off matters.
	p5 := p[:34] + strings.Repeat("?", 10) + p[44:]
	fp5 := Fingerprint([]Day{factDay(t, dec15, p5), {Date: dec16, Planned: true}}, kyiv(2026, 12, 15, 12, 0))
	if !FingerprintChanged(fp1, fp5, kyiv(2026, 12, 15, 12, 0)) {
		t.Fatal("state change not detected")
	}
	// In-progress interval being cut short is a change.
	p6 := p[:34] + strings.Repeat("x", 4) + strings.Repeat(".", 6) + p[44:]
	fp6 := Fingerprint([]Day{factDay(t, dec15, p6), {Date: dec16, Planned: true}}, kyiv(2026, 12, 15, 18, 0))
	if !FingerprintChanged(fp1, fp6, kyiv(2026, 12, 15, 18, 0)) {
		t.Fatal("cut-short outage not detected")
	}
}

func TestFingerprintStableAcrossRollover(t *testing.T) {
	today := factDay(t, dec15, withRange(46, 48, 'x')) // 23:00-24:00
	tomorrow := factDay(t, dec16, withRange(0, 4, 'x')+"")
	tomorrow.Slots = pat(t, "xxxx"+strings.Repeat(".", 30)+strings.Repeat("x", 6)+strings.Repeat(".", 8))
	before := Fingerprint([]Day{today, tomorrow}, kyiv(2026, 12, 15, 20, 0))

	// After midnight the window is 16.12 (fact) + 17.12 (not published,
	// preset fallback with arbitrary content).
	var presetSlots [SlotsPerDay]State
	for i := range presetSlots {
		presetSlots[i] = Maybe
	}
	day17 := Day{Date: dec17, Planned: true, Slots: presetSlots}
	after := Fingerprint([]Day{tomorrow, day17}, kyiv(2026, 12, 16, 0, 10))
	if FingerprintChanged(before, after, kyiv(2026, 12, 16, 0, 10)) {
		t.Fatalf("rollover must not be a change:\n%s\n%s", before, after)
	}

	// Publication of 17.12 is a change, even if it is all-on.
	pub := Fingerprint([]Day{tomorrow, factDay(t, dec17, allOn)}, kyiv(2026, 12, 16, 9, 0))
	if !FingerprintChanged(after, pub, kyiv(2026, 12, 16, 9, 0)) {
		t.Fatal("new published day not detected")
	}

	// Rollover when tomorrow was never published: horizons both in the past.
	onlyToday := Fingerprint([]Day{factDay(t, dec15, allOn), {Date: dec16, Planned: true}}, kyiv(2026, 12, 15, 22, 0))
	nothing := Fingerprint([]Day{{Date: dec16, Planned: true, Missing: true}, {Date: dec17, Planned: true, Missing: true}}, kyiv(2026, 12, 16, 0, 5))
	if FingerprintChanged(onlyToday, nothing, kyiv(2026, 12, 16, 0, 5)) {
		t.Fatalf("rollover without data must not be a change: %s vs %s", onlyToday, nothing)
	}
}

func TestFingerprintIgnoresPreset(t *testing.T) {
	now := kyiv(2026, 12, 15, 10, 0)
	a := Fingerprint([]Day{factDay(t, dec15, allOn), {Date: dec16, Planned: true, Slots: pat(t, withRange(0, 10, 'x'))}}, now)
	b := Fingerprint([]Day{factDay(t, dec15, allOn), {Date: dec16, Planned: true, Slots: pat(t, withRange(5, 30, '?'))}}, now)
	if FingerprintChanged(a, b, now) || a != b {
		t.Fatalf("preset must not affect fingerprint: %s vs %s", a, b)
	}
}

func TestFingerprintParseErrors(t *testing.T) {
	now := kyiv(2026, 12, 15, 10, 0)
	valid := Fingerprint([]Day{factDay(t, dec15, allOn)}, now)
	for _, bad := range []string{"", "v0;h=1", "v1;x=1", "v1;h=abc", "v1;h=1;garbage"} {
		if !FingerprintChanged(bad, valid, now) {
			t.Errorf("FingerprintChanged(%q, valid) = false, want true", bad)
		}
	}
	if FingerprintChanged("", "", now) {
		t.Error("identical strings are never a change")
	}
	// Round-trip of a non-trivial fingerprint.
	fp := Fingerprint([]Day{factDay(t, dec15, withRange(30, 40, '?'))}, now)
	f, err := parseFingerprint(fp)
	if err != nil || len(f.intervals) != 1 || f.intervals[0].State != Maybe || f.encode() != fp {
		t.Fatalf("round trip failed: %v %+v", err, f)
	}
}

func TestDiff(t *testing.T) {
	now := kyiv(2026, 12, 15, 12, 0)
	oldToday := factDay(t, dec15, withRange(12, 21, 'x')) // 06:00-10:30 (past)
	newToday := factDay(t, dec15, withRange(10, 21, 'x')) // past edit only
	// Future: new outage 17:00-22:00, and 23:00-24:00 cancelled.
	o := []byte(oldToday.String48())
	n := []byte(newToday.String48())
	for i := 34; i < 44; i++ {
		n[i] = 'x'
	}
	o[46], o[47] = '?', '?'
	oldToday.Slots = pat(t, string(o))
	newToday.Slots = pat(t, string(n))
	tomorrowFact := factDay(t, dec16, withRange(0, 4, 'x'))

	c := Diff(
		[]Day{oldToday, {Date: dec16, Planned: true, Slots: pat(t, withRange(0, 48, 'x'))}},
		[]Day{newToday, tomorrowFact},
		now,
	)
	assertIntervals(t, c.Added, []Interval{{kyiv(2026, 12, 15, 17, 0), kyiv(2026, 12, 15, 22, 0), Off}})
	assertIntervals(t, c.Removed, []Interval{{kyiv(2026, 12, 15, 23, 0), kyiv(2026, 12, 16, 0, 0), Maybe}})
	if len(c.Published) != 1 || !c.Published[0].Date.Equal(dec16) {
		t.Fatalf("published = %+v", c.Published)
	}
	if c.IsZero() || c.Unpublished {
		t.Fatalf("unexpected: %+v", c)
	}

	// No future difference -> zero change.
	if c := Diff([]Day{oldToday}, []Day{oldToday}, now); !c.IsZero() {
		t.Fatalf("identical: %+v", c)
	}
	past := Diff([]Day{factDay(t, dec15, allOn)}, []Day{factDay(t, dec15, withRange(0, 10, 'x'))}, now)
	if !past.IsZero() {
		t.Fatalf("past-only change: %+v", past)
	}

	// Maybe -> Off upgrade is reported as Added Off.
	up := Diff([]Day{factDay(t, dec15, withRange(30, 34, '?'))}, []Day{factDay(t, dec15, withRange(30, 34, 'x'))}, now)
	assertIntervals(t, up.Added, []Interval{{kyiv(2026, 12, 15, 15, 0), kyiv(2026, 12, 15, 17, 0), Off}})

	// Tomorrow's fact disappearing.
	gone := Diff([]Day{newToday, tomorrowFact}, []Day{newToday, {Date: dec16, Planned: true}}, now)
	if !gone.Unpublished {
		t.Fatalf("unpublish not detected: %+v", gone)
	}

	// Rollover: old window 15+16, new window 16+17 with identical 16 -> zero.
	roll := Diff([]Day{newToday, tomorrowFact}, []Day{tomorrowFact, {Date: dec17, Planned: true}}, kyiv(2026, 12, 16, 0, 5))
	if !roll.IsZero() {
		t.Fatalf("rollover: %+v", roll)
	}
}

func TestChangeWithOutage(t *testing.T) {
	em := Outage{Kind: "Аварійні ремонтні роботи", From: kyiv(2026, 12, 15, 10, 3), To: kyiv(2026, 12, 15, 20, 0)}
	stab := Outage{Kind: "Стабілізаційне відключення", From: kyiv(2026, 12, 15, 15, 34)}

	if c := (Change{}).WithOutage(Outage{}, em); !c.OutageStarted || !c.Outage.Equal(em) {
		t.Errorf("start: %+v", c)
	}
	if c := (Change{}).WithOutage(em, Outage{}); !c.OutageEnded || c.OutageStarted {
		t.Errorf("end: %+v", c)
	}
	if c := (Change{}).WithOutage(em, em); !c.IsZero() {
		t.Errorf("same: %+v", c)
	}
	if c := (Change{}).WithOutage(Outage{}, stab); !c.IsZero() {
		t.Errorf("scheduled outage must not notify: %+v", c)
	}
	ext := em
	ext.To = kyiv(2026, 12, 15, 21, 0)
	if c := (Change{}).WithOutage(em, ext); !c.OutageStarted {
		t.Errorf("extended emergency should be reported: %+v", c)
	}
}

// String48 renders a day as a pattern (test helper).
func (d Day) String48() string {
	var b strings.Builder
	for _, s := range d.Slots {
		b.WriteByte(".?x"[s])
	}
	return b.String()
}
