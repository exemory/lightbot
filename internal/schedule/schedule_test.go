package schedule

import (
	"strings"
	"testing"
	"time"
)

// pat builds 48 slots from a pattern: '.' On, 'x' Off, '?' Maybe. Spaces are
// ignored, so patterns can be grouped by hour for readability.
func pat(t *testing.T, s string) [SlotsPerDay]State {
	t.Helper()
	s = strings.ReplaceAll(s, " ", "")
	if len(s) != SlotsPerDay {
		t.Fatalf("pattern has %d slots, want 48", len(s))
	}
	var out [SlotsPerDay]State
	for i, c := range s {
		switch c {
		case '.':
			out[i] = On
		case 'x':
			out[i] = Off
		case '?':
			out[i] = Maybe
		default:
			t.Fatalf("bad pattern char %q", c)
		}
	}
	return out
}

// allOn is a 48-slot pattern with power on all day.
var allOn = strings.Repeat(".", 48)

// withRange returns allOn with slots [from,to) set to c.
func withRange(from, to int, c byte) string {
	b := []byte(allOn)
	for i := from; i < to; i++ {
		b[i] = c
	}
	return string(b)
}

func kyiv(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, Kyiv)
}

var (
	dec15 = kyiv(2026, 12, 15, 0, 0)
	dec16 = kyiv(2026, 12, 16, 0, 0)
	dec17 = kyiv(2026, 12, 17, 0, 0)
)

func factDay(t *testing.T, date time.Time, p string) Day {
	return Day{Date: date, Slots: pat(t, p)}
}

func TestKyivMidnightMatchesDTEKTimestamp(t *testing.T) {
	// fact.today from the observed page.
	if got := time.Unix(1797285600, 0); !got.Equal(dec15) {
		t.Fatalf("1797285600 = %v, want %v", got.In(Kyiv), dec15)
	}
	if wd := dec15.Weekday(); wd != time.Tuesday {
		t.Fatalf("15.12.2026 is %v, want Tuesday", wd)
	}
}

func TestHourSlots(t *testing.T) {
	tests := []struct {
		in     string
		a, b   State
		reason string
	}{
		{"yes", On, On, ""},
		{"no", Off, Off, ""},
		{"first", Off, On, ""},
		{"second", On, Off, ""},
		{"maybe", Maybe, Maybe, ""},
		{"mfirst", Maybe, On, ""},
		{"msecond", On, Maybe, ""},
		{"", On, On, "empty"},
		{"garbage", On, On, "unknown"},
	}
	for _, tt := range tests {
		a, b := HourSlots(tt.in)
		if a != tt.a || b != tt.b {
			t.Errorf("HourSlots(%q) = %v,%v want %v,%v", tt.in, a, b, tt.a, tt.b)
		}
	}
}

func TestSlotsFromHours(t *testing.T) {
	got := SlotsFromHours(map[string]string{"1": "no", "3": "first", "4": "msecond", "24": "second", "25": "no", "x": "no"})
	want := pat(t, "xx .. x. .? ..  .. .. .. .. ..  .. .. .. .. ..  .. .. .. .. ..  .. .. .. .x")
	if got != want {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestUnion(t *testing.T) {
	if Union(On, Maybe) != Maybe || Union(Off, Maybe) != Off || Union(Maybe, Off) != Off || Union(On, On) != On {
		t.Fatal("union order must be Off > Maybe > On")
	}
}

func TestSnapshotDays(t *testing.T) {
	var preset [7][SlotsPerDay]State
	preset[2] = pat(t, withRange(10, 12, '?')) // Wednesday
	snap := Snapshot{
		Fact: map[Group][]Day{
			"GPV1.1": {factDay(t, dec15, withRange(0, 4, 'x'))},
			"GPV2.1": {factDay(t, dec15, withRange(2, 6, '?'))},
		},
		Preset: map[Group][7][SlotsPerDay]State{"GPV1.1": preset},
	}

	days := snap.Days([]Group{"GPV1.1", "GPV2.1"}, kyiv(2026, 12, 15, 13, 7), 3)
	if len(days) != 3 {
		t.Fatalf("len = %d", len(days))
	}
	if !days[0].Date.Equal(dec15) || !days[1].Date.Equal(dec16) || !days[2].Date.Equal(dec17) {
		t.Fatalf("dates: %v %v %v", days[0].Date, days[1].Date, days[2].Date)
	}
	if want := pat(t, "xxxx??"+strings.Repeat(".", 42)); days[0].Slots != want || !days[0].IsFact() {
		t.Errorf("today union = %v planned=%v", days[0].Slots, days[0].Planned)
	}
	if !days[1].Planned || days[1].Missing || days[1].Slots != preset[2] {
		t.Errorf("tomorrow should be preset Wednesday: %+v", days[1])
	}
	// GPV2.1 alone has neither fact for 16.12 nor preset -> Missing.
	only2 := snap.Days([]Group{"GPV2.1"}, dec15, 2)
	if !only2[1].Missing || !only2[1].Planned {
		t.Errorf("expected missing day, got %+v", only2[1])
	}
	if got := snap.Days(nil, dec15, 1); !got[0].Missing {
		t.Errorf("no groups must be missing")
	}
	if snap.Days([]Group{"GPV1.1"}, dec15, 0) != nil {
		t.Errorf("n=0 must return nil")
	}
}

func TestIntervals(t *testing.T) {
	today := factDay(t, dec15, withRange(12, 21, 'x')[:44]+"????")
	tomorrow := factDay(t, dec16, "xxxx"+strings.Repeat(".", 44))
	got := Intervals([]Day{today, tomorrow})
	want := []Interval{
		{kyiv(2026, 12, 15, 6, 0), kyiv(2026, 12, 15, 10, 30), Off},
		{kyiv(2026, 12, 15, 22, 0), kyiv(2026, 12, 16, 0, 0), Maybe},
		{kyiv(2026, 12, 16, 0, 0), kyiv(2026, 12, 16, 2, 0), Off},
	}
	assertIntervals(t, got, want)

	// Same state across midnight merges into one interval.
	today2 := factDay(t, dec15, withRange(46, 48, 'x'))
	got = Intervals([]Day{today2, tomorrow})
	assertIntervals(t, got, []Interval{{kyiv(2026, 12, 15, 23, 0), kyiv(2026, 12, 16, 2, 0), Off}})

	// Non-consecutive days do not merge.
	day17 := factDay(t, dec17, "xx"+strings.Repeat(".", 46))
	got = Intervals([]Day{today2, day17})
	if len(got) != 2 {
		t.Fatalf("non-consecutive days merged: %v", got)
	}

	// Fact -> planned does not merge; missing breaks.
	planned := tomorrow
	planned.Planned = true
	if got := Intervals([]Day{today2, planned}); len(got) != 2 {
		t.Fatalf("fact/planned merged: %v", got)
	}
	missing := Day{Date: dec16, Missing: true, Planned: true, Slots: pat(t, strings.Repeat("x", 48))}
	if got := Intervals([]Day{today2, missing}); len(got) != 1 {
		t.Fatalf("missing day produced intervals: %v", got)
	}
	if got := Intervals([]Day{factDay(t, dec15, allOn)}); len(got) != 0 {
		t.Fatalf("all-on day produced intervals: %v", got)
	}
}

func TestIntervalsDST(t *testing.T) {
	// 29.03.2026: Kyiv springs forward 03:00 -> 04:00. Must not panic or
	// emit empty intervals.
	spring := factDay(t, kyiv(2026, 3, 29, 0, 0), strings.Repeat("x", 48))
	got := Intervals([]Day{spring})
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
	if d := got[0].To.Sub(got[0].From); d != 23*time.Hour {
		t.Fatalf("spring day length = %v, want 23h", d)
	}
	for _, iv := range got {
		if !iv.To.After(iv.From) {
			t.Fatalf("empty interval %v", iv)
		}
	}
	// 25.10.2026: falls back 04:00 -> 03:00; the day has 25 hours.
	fall := factDay(t, kyiv(2026, 10, 25, 0, 0), strings.Repeat("x", 48))
	got = Intervals([]Day{fall})
	if len(got) != 1 || got[0].To.Sub(got[0].From) != 25*time.Hour {
		t.Fatalf("fall day: %v", got)
	}
	for i := 0; i < SlotsPerDay; i++ {
		if fall.SlotStart(i + 1).Before(fall.SlotStart(i)) {
			t.Fatalf("slot starts not monotonic at %d", i)
		}
	}
}

func assertIntervals(t *testing.T, got, want []Interval) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d intervals %v, want %d %v", len(got), got, len(want), want)
	}
	for i := range got {
		if !got[i].From.Equal(want[i].From) || !got[i].To.Equal(want[i].To) || got[i].State != want[i].State {
			t.Errorf("interval %d = %v–%v %v, want %v–%v %v", i,
				got[i].From.In(Kyiv), got[i].To.In(Kyiv), got[i].State,
				want[i].From, want[i].To, want[i].State)
		}
	}
}

func TestStatusAt(t *testing.T) {
	today := factDay(t, dec15, withRange(12, 21, 'x')[:44]+"????")
	tomorrow := factDay(t, dec16, "xxxx"+strings.Repeat(".", 44))
	days := []Day{today, tomorrow}
	tests := []struct {
		now   time.Time
		state State
		until time.Time
	}{
		{kyiv(2026, 12, 15, 0, 0), On, kyiv(2026, 12, 15, 6, 0)},
		{kyiv(2026, 12, 15, 7, 15), Off, kyiv(2026, 12, 15, 10, 30)},
		{kyiv(2026, 12, 15, 10, 30), On, kyiv(2026, 12, 15, 22, 0)},
		{kyiv(2026, 12, 15, 23, 59), Maybe, kyiv(2026, 12, 16, 0, 0)},
		{kyiv(2026, 12, 16, 1, 0), Off, kyiv(2026, 12, 16, 2, 0)},
		{kyiv(2026, 12, 16, 3, 0), On, time.Time{}}, // no change within data
		{kyiv(2026, 12, 17, 3, 0), On, time.Time{}}, // outside data
	}
	for _, tt := range tests {
		st, until := StatusAt(days, tt.now)
		if st != tt.state || !until.Equal(tt.until) {
			t.Errorf("StatusAt(%v) = %v, %v; want %v, %v", tt.now, st, until, tt.state, tt.until)
		}
	}

	// Off continuing through midnight into tomorrow.
	t2 := factDay(t, dec15, withRange(46, 48, 'x'))
	st, until := StatusAt([]Day{t2, tomorrow}, kyiv(2026, 12, 15, 23, 10))
	if st != Off || !until.Equal(kyiv(2026, 12, 16, 2, 0)) {
		t.Errorf("across midnight: %v %v", st, until)
	}
	// Does not run into a planned day.
	planned := tomorrow
	planned.Planned = true
	st, until = StatusAt([]Day{t2, planned}, kyiv(2026, 12, 15, 23, 10))
	if st != Off || !until.IsZero() {
		t.Errorf("into planned: %v %v", st, until)
	}
	// Missing day.
	if st, until := StatusAt([]Day{{Date: dec15, Missing: true, Planned: true}}, kyiv(2026, 12, 15, 9, 0)); st != On || !until.IsZero() {
		t.Errorf("missing: %v %v", st, until)
	}
}

func TestOutageKinds(t *testing.T) {
	if (Outage{}).Emergency() {
		t.Error("zero outage is not emergency")
	}
	if (Outage{Kind: "Стабілізаційне відключення (Згідно графіку погодинних відключень)"}).Emergency() {
		t.Error("stabilisation outage is scheduled, not emergency")
	}
	if !(Outage{Kind: "Аварійні ремонтні роботи"}).Emergency() {
		t.Error("emergency repair must be emergency")
	}
	if Group("GPV4.2").Short() != "4.2" {
		t.Error("Short")
	}
}
