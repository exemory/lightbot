package schedule

import "time"

// Change is a human-meaningful summary of what changed between two versions
// of a user's schedule, restricted to the future (slots ending after now).
// A renderer turns it into a one-line notification.
type Change struct {
	// Published are fact days present in new but not (as fact) in old,
	// e.g. tomorrow's schedule appeared. Their slots are not repeated in
	// Added/Removed.
	Published []Day
	// Added are future periods whose state became worse or different and
	// not On: newly scheduled outages (State Off) or possible outages
	// (State Maybe), including Maybe->Off upgrades and Off->Maybe downgrades.
	Added []Interval
	// Removed are future periods that were Off/Maybe in old and are On in
	// new (cancelled outages). State is the old state.
	Removed []Interval
	// Unpublished is true when a fact day of old has no fact data in new.
	Unpublished bool

	// Emergency outage transitions, filled by WithOutage.
	OutageStarted bool
	OutageEnded   bool
	Outage        Outage // the new emergency outage when OutageStarted, else the ended one
}

// IsZero reports whether nothing meaningful changed.
func (c Change) IsZero() bool {
	return len(c.Published) == 0 && len(c.Added) == 0 && len(c.Removed) == 0 &&
		!c.Unpublished && !c.OutageStarted && !c.OutageEnded
}

// Diff compares the fact slots of old and new that end after now. Days are
// aligned by date (not by position), so windows may differ (day rollover).
// Planned/Missing days are ignored except for detecting publication.
func Diff(old, new []Day, now time.Time) Change {
	var c Change
	oldFact := make(map[int]Day, len(old))
	for _, d := range old {
		if d.IsFact() {
			oldFact[dateKey(d.Date)] = d
		}
	}
	newFact := make(map[int]bool, len(new))
	var added, removed []Day
	for _, n := range new {
		if !n.IsFact() || !n.End().After(now) {
			continue
		}
		key := dateKey(n.Date)
		newFact[key] = true
		o, ok := oldFact[key]
		if !ok {
			c.Published = append(c.Published, n)
			continue
		}
		a := Day{Date: n.Date}
		r := Day{Date: n.Date}
		var anyA, anyR bool
		for i := 0; i < SlotsPerDay; i++ {
			if !n.SlotStart(i + 1).After(now) {
				continue // past slot
			}
			ns, os := n.Slots[i], o.Slots[i]
			if ns == os {
				continue
			}
			if ns != On {
				a.Slots[i], anyA = ns, true
			} else {
				r.Slots[i], anyR = os, true
			}
		}
		if anyA {
			added = append(added, a)
		}
		if anyR {
			removed = append(removed, r)
		}
	}
	for key, d := range oldFact {
		if d.End().After(now) && !newFact[key] {
			c.Unpublished = true
		}
	}
	c.Added = Intervals(added)
	c.Removed = Intervals(removed)
	return c
}

// WithOutage records emergency-outage transitions between the previous and
// the current outage at an address and returns the updated change.
func (c Change) WithOutage(old, new Outage) Change {
	switch {
	case new.Emergency() && (!old.Emergency() || !old.Equal(new)):
		c.OutageStarted = true
		c.Outage = new
	case old.Emergency() && !new.Emergency():
		c.OutageEnded = true
		c.Outage = old
	}
	return c
}
