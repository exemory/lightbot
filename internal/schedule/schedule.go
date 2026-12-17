// Package schedule is the pure domain model of DTEK outage schedules:
// half-hour slots, per-day schedules, merged outage intervals, current
// status, change fingerprints and human-meaningful diffs. It performs no I/O.
package schedule

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // embed the tz database so Europe/Kyiv works in distroless images
)

// Kyiv is the Europe/Kyiv location; all schedule dates are Kyiv-local.
var Kyiv = mustLoadKyiv()

func mustLoadKyiv() *time.Location {
	loc, err := time.LoadLocation("Europe/Kyiv")
	if err != nil {
		panic(fmt.Sprintf("schedule: load Europe/Kyiv: %v", err))
	}
	return loc
}

// SlotsPerDay is the number of half-hour slots in a schedule day.
const SlotsPerDay = 48

// Group is a DTEK outage queue identifier, e.g. "GPV1.1".
type Group string

// Short returns the human queue number, e.g. "GPV1.1" -> "1.1".
func (g Group) Short() string { return strings.TrimPrefix(string(g), "GPV") }

// State is the power state of one half-hour slot. The numeric order is the
// severity order used for multi-group union: On < Maybe < Off.
type State uint8

const (
	On    State = iota // power is on (also used for unknown values)
	Maybe              // power possibly off
	Off                // power off
)

func (s State) String() string {
	switch s {
	case On:
		return "on"
	case Maybe:
		return "maybe"
	case Off:
		return "off"
	}
	return fmt.Sprintf("State(%d)", uint8(s))
}

// Union combines states of several groups: Off > Maybe > On.
func Union(a, b State) State {
	if b > a {
		return b
	}
	return a
}

// HourSlots maps a DTEK hour state to its two half-hour slot states.
// Unknown values map to On.
func HourSlots(state string) (first, second State) {
	switch state {
	case "yes":
		return On, On
	case "no":
		return Off, Off
	case "first":
		return Off, On
	case "second":
		return On, Off
	case "maybe":
		return Maybe, Maybe
	case "mfirst":
		return Maybe, On
	case "msecond":
		return On, Maybe
	}
	return On, On
}

// SlotsFromHours converts a DTEK hour map ("1".."24" -> state; hour N covers
// N-1..N) into 48 half-hour slots. Missing or malformed hours are On.
func SlotsFromHours(hours map[string]string) [SlotsPerDay]State {
	var slots [SlotsPerDay]State
	for h := 1; h <= 24; h++ {
		st, ok := hours[fmt.Sprint(h)]
		if !ok {
			continue
		}
		slots[2*(h-1)], slots[2*(h-1)+1] = HourSlots(st)
	}
	return slots
}

// Midnight returns the Kyiv-local midnight of the day containing t.
func Midnight(t time.Time) time.Time {
	t = t.In(Kyiv)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, Kyiv)
}

// AddDays returns Kyiv midnight n calendar days after the day containing t.
func AddDays(t time.Time, n int) time.Time {
	t = t.In(Kyiv)
	return time.Date(t.Year(), t.Month(), t.Day()+n, 0, 0, 0, 0, Kyiv)
}

// SameDay reports whether a and b fall on the same Kyiv calendar day.
func SameDay(a, b time.Time) bool { return dateKey(a) == dateKey(b) }

func dateKey(t time.Time) int {
	t = t.In(Kyiv)
	return t.Year()*10000 + int(t.Month())*100 + t.Day()
}

// SlotStart returns the start of half-hour slot i (0..48) of the Kyiv day
// containing date. i == 48 yields the next midnight. Times are wall-clock
// based; wall times that do not exist (spring-forward gap) are clamped to the
// end of the gap, so on that day the gap slots are empty and starts stay
// monotonic.
func SlotStart(date time.Time, i int) time.Time {
	d := date.In(Kyiv)
	h, m := i/2, (i%2)*30
	t := time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, Kyiv)
	if h < 24 && (t.Hour() != h || t.Minute() != m) {
		// Nonexistent wall time; Kyiv gaps are whole hours.
		return time.Date(d.Year(), d.Month(), d.Day(), h+1, 0, 0, 0, Kyiv)
	}
	return t
}

// Day is the schedule of one Kyiv calendar day.
type Day struct {
	Date    time.Time // Kyiv midnight
	Slots   [SlotsPerDay]State
	Planned bool // true = not from the actual ("fact") schedule: preset fallback or no data
	Missing bool // neither fact nor preset data available (implies Planned)
}

// SlotStart returns the start of slot i (0..48) of the day.
func (d Day) SlotStart(i int) time.Time { return SlotStart(d.Date, i) }

// End returns the next midnight after the day's start.
func (d Day) End() time.Time { return AddDays(d.Date, 1) }

// IsFact reports whether the day comes from the actual (fact) schedule.
func (d Day) IsFact() bool { return !d.Planned && !d.Missing }

// AllOn reports whether no slot of the day is Off or Maybe.
func (d Day) AllOn() bool {
	for _, s := range d.Slots {
		if s != On {
			return false
		}
	}
	return true
}

// Interval is a run of merged consecutive non-On slots of the same state.
// It may cross midnight when merged across consecutive days.
type Interval struct {
	From, To time.Time
	State    State
}

// Snapshot is everything fetched from DTEK in one poll.
type Snapshot struct {
	Fact      map[Group][]Day                 // sorted by date
	Preset    map[Group][7][SlotsPerDay]State // index 0 = Monday
	UpdatedAt time.Time                       // DTEK's fact.update
	FetchedAt time.Time
	// SourceStale is set by sources that can tell their own data may be
	// outdated (e.g. a mirror that has not refreshed recently).
	SourceStale bool `json:",omitempty"`
	// Notice is the source's free-text announcement banner (DTEK's
	// "Шановні клієнти!" text, region-level, plain text with \n line breaks;
	// "" = none). Display only: it is deliberately not part of Fingerprint
	// or Diff, so it never triggers a notification.
	Notice string `json:",omitempty"`
}

// IsZero reports whether the snapshot holds no schedule data at all.
func (s Snapshot) IsZero() bool { return len(s.Fact) == 0 && len(s.Preset) == 0 }

// Outage is the currently active outage at an address (from getHomeNum).
// The zero value means no outage.
type Outage struct {
	Kind     string
	From, To time.Time
}

// IsZero reports whether there is no outage.
func (o Outage) IsZero() bool { return o.Kind == "" && o.From.IsZero() && o.To.IsZero() }

// Equal compares outages by kind and instants (ignoring time.Location).
func (o Outage) Equal(p Outage) bool {
	return o.Kind == p.Kind && o.From.Equal(p.From) && o.To.Equal(p.To)
}

// Scheduled reports whether the outage is the regular scheduled
// ("Стабілізаційне відключення ...") kind, which the schedule already shows.
func (o Outage) Scheduled() bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(o.Kind)), "стабілізаційн")
}

// Emergency reports whether this is an active non-scheduled outage
// (e.g. "Аварійні ремонтні роботи") worth showing and notifying about.
func (o Outage) Emergency() bool { return !o.IsZero() && !o.Scheduled() }

// House is one house number of a street with its queue(s) and current outage.
type House struct {
	Number  string
	Groups  []Group
	Current Outage
}

// Address is a saved user address.
type Address struct {
	City, Street, House string
}

// IsZero reports whether the address is empty (e.g. manual queue pick).
func (a Address) IsZero() bool { return a == Address{} }

// Days returns n consecutive days starting at the Kyiv day containing from,
// combining the given groups (multi-group houses) with Off > Maybe > On.
//
// For each day: if any group has fact data, the union of the groups that have
// fact data is used (Planned=false). Otherwise, if any group has preset data,
// the union of the preset is used (Planned=true). Otherwise the day is Missing.
func (s Snapshot) Days(groups []Group, from time.Time, n int) []Day {
	if n <= 0 {
		return nil
	}
	out := make([]Day, 0, n)
	for i := 0; i < n; i++ {
		date := AddDays(from, i)
		key := dateKey(date)
		day := Day{Date: date}
		var fact, preset bool
		var factSlots, presetSlots [SlotsPerDay]State
		for _, g := range groups {
			for _, fd := range s.Fact[g] {
				if dateKey(fd.Date) == key {
					fact = true
					unionInto(&factSlots, fd.Slots)
					break
				}
			}
			if p, ok := s.Preset[g]; ok {
				preset = true
				unionInto(&presetSlots, p[weekdayIndex(date)])
			}
		}
		switch {
		case fact:
			day.Slots = factSlots
		case preset:
			day.Slots = presetSlots
			day.Planned = true
		default:
			day.Planned = true
			day.Missing = true
		}
		out = append(out, day)
	}
	return out
}

func unionInto(dst *[SlotsPerDay]State, src [SlotsPerDay]State) {
	for i := range dst {
		dst[i] = Union(dst[i], src[i])
	}
}

// weekdayIndex returns 0 for Monday .. 6 for Sunday.
func weekdayIndex(t time.Time) int { return (int(t.In(Kyiv).Weekday()) + 6) % 7 }

// Intervals merges consecutive non-On slots of equal state into intervals,
// across midnight when days are consecutive. Missing days break runs, and runs
// never merge between a fact day and a planned day. Empty (DST) slots are skipped.
func Intervals(days []Day) []Interval {
	var out []Interval
	open := false
	var cur Interval
	flush := func() {
		if open {
			out = append(out, cur)
			open = false
		}
	}
	for di, d := range days {
		if d.Missing {
			flush()
			continue
		}
		if di > 0 && days[di-1].Planned != d.Planned {
			flush()
		}
		for i, st := range d.Slots {
			if st == On {
				flush()
				continue
			}
			from, to := d.SlotStart(i), d.SlotStart(i+1)
			if !to.After(from) {
				continue // nonexistent wall-clock slot (spring-forward)
			}
			if open && cur.State == st && cur.To.Equal(from) {
				cur.To = to
				continue
			}
			flush()
			cur = Interval{From: from, To: to, State: st}
			open = true
		}
	}
	flush()
	return out
}

// StatusAt returns the state at now and when it next changes. until is zero
// when now is outside the given days, the day is Missing, or no change occurs
// within the contiguous known data (same Planned-ness, not Missing).
func StatusAt(days []Day, now time.Time) (cur State, until time.Time) {
	di, si := locate(days, now)
	if di < 0 || days[di].Missing {
		return On, time.Time{}
	}
	cur = days[di].Slots[si]
	planned := days[di].Planned
	prevEnd := days[di].End()
	for d := di; d < len(days); d++ {
		day := days[d]
		start := 0
		if d == di {
			start = si + 1
		} else {
			if day.Missing || day.Planned != planned || !day.Date.Equal(prevEnd) {
				return cur, time.Time{}
			}
			prevEnd = day.End()
		}
		for i := start; i < SlotsPerDay; i++ {
			if day.Slots[i] != cur {
				return cur, day.SlotStart(i)
			}
		}
	}
	return cur, time.Time{}
}

// locate finds the day and slot containing now, or (-1, -1).
func locate(days []Day, now time.Time) (int, int) {
	for di, d := range days {
		if now.Before(d.Date) || !now.Before(d.End()) {
			continue
		}
		for i := SlotsPerDay - 1; i >= 0; i-- {
			if !now.Before(d.SlotStart(i)) {
				return di, i
			}
		}
	}
	return -1, -1
}

// floorSlot rounds t down to a half-hour boundary. Kyiv offsets are whole
// hours, so UTC half-hour boundaries coincide with Kyiv slot boundaries.
func floorSlot(t time.Time) time.Time { return t.Truncate(30 * time.Minute) }
