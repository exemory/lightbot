package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const fpVersion = "v1"

// Fingerprint returns a compact, deterministic encoding of the actual (fact)
// schedule in days, for change detection. It contains:
//
//   - the "horizon": end of the last fact day (detects a newly published day),
//   - all non-On intervals in absolute time, clipped to start no earlier than
//     the half-hour slot containing now.
//
// Planned (preset) and Missing days are excluded, so preset churn never counts
// as a change. Because times are absolute and the horizon is an end instant, a
// mere day rollover does not alter the meaning of a fingerprint.
//
// Compare fingerprints computed at different times with FingerprintChanged,
// which re-clips both to the comparison time; plain string equality is a
// sufficient but not necessary condition for "unchanged" (an interval ending
// in the meantime changes the string but not the comparison).
func Fingerprint(days []Day, now time.Time) string {
	var facts []Day
	var horizon time.Time
	for _, d := range days {
		if !d.IsFact() {
			continue
		}
		facts = append(facts, d)
		if e := d.End(); e.After(horizon) {
			horizon = e
		}
	}
	fp := fingerprint{intervals: clip(Intervals(facts), now)}
	if !horizon.IsZero() {
		fp.horizon = horizon.Unix()
	}
	return fp.encode()
}

// FingerprintChanged reports whether two fingerprints differ in anything that
// still matters at now: intervals (or parts) that have not ended yet, and the
// horizon if it lies in the future. An unparsable fingerprint (e.g. empty,
// legacy) compared to a valid one counts as changed.
func FingerprintChanged(old, new string, now time.Time) bool {
	if old == new {
		return false
	}
	a, errA := parseFingerprint(old)
	b, errB := parseFingerprint(new)
	if errA != nil || errB != nil {
		return true
	}
	a = a.at(now)
	b = b.at(now)
	if a.horizon != b.horizon || len(a.intervals) != len(b.intervals) {
		return true
	}
	for i := range a.intervals {
		x, y := a.intervals[i], b.intervals[i]
		if !x.From.Equal(y.From) || !x.To.Equal(y.To) || x.State != y.State {
			return true
		}
	}
	return false
}

type fingerprint struct {
	horizon   int64 // unix seconds; 0 = no fact data
	intervals []Interval
}

// at normalises the fingerprint to what matters at now.
func (f fingerprint) at(now time.Time) fingerprint {
	out := fingerprint{horizon: f.horizon, intervals: clip(f.intervals, now)}
	if out.horizon <= now.Unix() {
		out.horizon = 0
	}
	return out
}

// clip drops intervals that ended by now and trims the start of the
// in-progress one to the start of the slot containing now.
func clip(in []Interval, now time.Time) []Interval {
	floor := floorSlot(now)
	var out []Interval
	for _, iv := range in {
		if !iv.To.After(now) {
			continue
		}
		if iv.From.Before(floor) {
			iv.From = floor
		}
		out = append(out, iv)
	}
	return out
}

func (f fingerprint) encode() string {
	var b strings.Builder
	b.WriteString(fpVersion)
	b.WriteString(";h=")
	b.WriteString(strconv.FormatInt(f.horizon, 10))
	for _, iv := range f.intervals {
		fmt.Fprintf(&b, ";%d-%d:%d", iv.From.Unix(), iv.To.Unix(), iv.State)
	}
	return b.String()
}

func parseFingerprint(s string) (fingerprint, error) {
	parts := strings.Split(s, ";")
	if len(parts) < 2 || parts[0] != fpVersion || !strings.HasPrefix(parts[1], "h=") {
		return fingerprint{}, fmt.Errorf("schedule: bad fingerprint %q", s)
	}
	h, err := strconv.ParseInt(strings.TrimPrefix(parts[1], "h="), 10, 64)
	if err != nil {
		return fingerprint{}, fmt.Errorf("schedule: bad fingerprint horizon: %w", err)
	}
	f := fingerprint{horizon: h}
	for _, p := range parts[2:] {
		var from, to int64
		var st uint8
		if _, err := fmt.Sscanf(p, "%d-%d:%d", &from, &to, &st); err != nil {
			return fingerprint{}, fmt.Errorf("schedule: bad fingerprint interval %q: %w", p, err)
		}
		f.intervals = append(f.intervals, Interval{
			From:  time.Unix(from, 0).In(Kyiv),
			To:    time.Unix(to, 0).In(Kyiv),
			State: State(st),
		})
	}
	return f, nil
}
