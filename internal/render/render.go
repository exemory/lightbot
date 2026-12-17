// Package render turns schedule data into Telegram HTML text in the user's
// UI language (i18n catalog). All functions are pure; all dynamic text
// (including Ukrainian source data such as addresses, outage kinds and the
// DTEK banner, which is never translated) is HTML-escaped.
package render

import (
	"strings"
	"time"

	"lightbot/internal/i18n"
	"lightbot/internal/schedule"
)

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Escape escapes text for Telegram HTML parse mode (only <, >, & need it).
func Escape(s string) string { return htmlEscaper.Replace(s) }

// View is everything the live schedule message shows.
type View struct {
	Address   schedule.Address
	Groups    []schedule.Group
	Days      []schedule.Day  // usually today + tomorrow: Snapshot.Days(groups, now, 2)
	Current   schedule.Outage // current outage at the address (getHomeNum)
	UpdatedAt time.Time       // DTEK's fact.update; zero = unknown
	Now       time.Time
	Stale     bool      // source failing for > 2 poll cycles, or flagged stale by the source
	Notice    string    // source announcement banner (Snapshot.Notice); "" = none
	Lang      i18n.Lang // UI language; "" = English
}

// QueueLabel returns "Queue 1.1" or "Queues 4.2, 5.2" in language l ("" for
// no groups).
func QueueLabel(l i18n.Lang, groups []schedule.Group) string {
	if len(groups) == 0 {
		return ""
	}
	names := make([]string, len(groups))
	for i, g := range groups {
		names[i] = g.Short()
	}
	t := i18n.T(l)
	if len(groups) == 1 {
		return t.QueueOne + " " + Escape(names[0])
	}
	return t.QueueMany + " " + Escape(strings.Join(names, ", "))
}

// Live renders the live schedule message.
func Live(v View) string {
	now := v.Now.In(schedule.Kyiv)
	t := i18n.T(v.Lang)
	var b strings.Builder

	b.WriteString(header(v))
	b.WriteByte('\n')
	b.WriteString(statusLine(t, v.Days, now))
	b.WriteByte('\n')
	if line := outageLine(t, v.Current, now); line != "" {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if n := noticeBlock(v.Notice); n != "" {
		b.WriteByte('\n')
		b.WriteString(n)
		b.WriteByte('\n')
	}

	for _, d := range v.Days {
		b.WriteByte('\n') // one blank line before each day block
		b.WriteString("<b>")
		b.WriteString(dayTitle(t, d.Date, now))
		b.WriteString("</b>\n")
		for _, line := range dayLines(t, d, now) {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}

	var footer []string
	if !v.UpdatedAt.IsZero() {
		footer = append(footer, t.UpdatedBy+": "+v.UpdatedAt.In(schedule.Kyiv).Format("02.01 15:04"))
	}
	if v.Stale {
		footer = append(footer, t.StaleFooter)
	}
	if len(footer) > 0 {
		b.WriteByte('\n')
		b.WriteString(strings.Join(footer, "\n"))
	}
	return strings.TrimRight(b.String(), "\n")
}

// Notification renders a "schedule changed" message: the one-line change
// summary (so the push preview is useful), a blank line, then the live text.
func Notification(c schedule.Change, v View) string {
	line := ChangeLine(v.Lang, c, v.Now)
	if line == "" {
		return Live(v)
	}
	return line + "\n\n" + Live(v)
}

// StaleFooter marks possibly outdated data. It is source-neutral: the data
// source (DTEK or a mirror) may be failing or merely lagging.
func StaleFooter(l i18n.Lang) string { return i18n.T(l).StaleFooter }

// StaleStub is the text an old live message is edited to when it cannot be
// deleted.
func StaleStub(l i18n.Lang) string { return i18n.T(l).StaleStub }

// MaxNoticeRunes caps the rendered announcement banner so the live message
// stays far below Telegram's 4096-character limit.
const MaxNoticeRunes = 500

// noticeBlock renders the source's announcement banner: "📢 <i>…</i>", line
// breaks kept, blank lines and surrounding whitespace dropped, capped at
// MaxNoticeRunes (rune boundary, "…" appended), HTML-escaped. "" when empty.
func noticeBlock(notice string) string {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(notice, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	text := strings.Join(lines, "\n")
	if text == "" {
		return ""
	}
	if r := []rune(text); len(r) > MaxNoticeRunes {
		text = strings.TrimRight(string(r[:MaxNoticeRunes]), " \t\n") + "…"
	}
	return "📢 <i>" + Escape(text) + "</i>"
}

func header(v View) string {
	var parts []string
	a := v.Address
	for _, p := range []string{a.City, a.Street, a.House} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, Escape(p))
		}
	}
	addr := strings.Join(parts, ", ")
	q := QueueLabel(v.Lang, v.Groups)
	switch {
	case addr != "" && q != "":
		return "📍 " + addr + " · " + q
	case addr != "":
		return "📍 " + addr
	case q != "":
		return "📍 " + q
	}
	return i18n.T(v.Lang).NoAddress
}

func statusLine(t *i18n.Catalog, days []schedule.Day, now time.Time) string {
	var today *schedule.Day
	for i := range days {
		if schedule.SameDay(days[i].Date, now) {
			today = &days[i]
		}
	}
	if today == nil || today.Missing {
		return t.NoDataToday
	}
	st, until := schedule.StatusAt(days, now)
	var s string
	switch {
	case st == schedule.On:
		s = t.PowerOn
	case st == schedule.Off && !today.Planned:
		s = t.PowerOff
	default:
		s = t.MaybeOff
	}
	if !until.IsZero() {
		s += " — " + t.Until + " " + untilLabel(t, until, now)
	}
	return s
}

// untilLabel formats a status end time relative to now without minute
// countdowns: "17:00", "24:00", "tomorrow 02:00", "17.12 06:00".
func untilLabel(c *i18n.Catalog, t, now time.Time) string {
	t = t.In(schedule.Kyiv)
	tomorrow := schedule.AddDays(now, 1)
	switch {
	case schedule.SameDay(t, now):
		return t.Format("15:04")
	case t.Equal(tomorrow):
		return "24:00"
	case schedule.SameDay(t, tomorrow):
		return c.TomorrowRef + " " + t.Format("15:04")
	case t.Equal(schedule.AddDays(now, 2)):
		return c.TomorrowRef + " 24:00"
	}
	return t.Format("02.01 15:04")
}

func outageLine(t *i18n.Catalog, o schedule.Outage, now time.Time) string {
	if !o.Emergency() || (!o.To.IsZero() && !o.To.After(now)) {
		return ""
	}
	s := "⚠️ " + Escape(strings.TrimSpace(o.Kind))
	if span := outageSpan(t, o, now); span != "" {
		s += ": " + span
	}
	return s
}

func outageSpan(c *i18n.Catalog, o schedule.Outage, now time.Time) string {
	clock := func(t time.Time) string {
		t = t.In(schedule.Kyiv)
		if schedule.SameDay(t, now) {
			return t.Format("15:04")
		}
		return t.Format("02.01 15:04")
	}
	switch {
	case !o.From.IsZero() && !o.To.IsZero():
		return clock(o.From) + "–" + clock(o.To)
	case !o.To.IsZero():
		return c.Until + " " + clock(o.To)
	case !o.From.IsZero():
		return c.From + " " + clock(o.From)
	}
	return ""
}

func dayTitle(t *i18n.Catalog, date, now time.Time) string {
	d := date.In(schedule.Kyiv)
	short := t.Weekdays[d.Weekday()] + " " + d.Format("02.01")
	switch {
	case schedule.SameDay(d, now):
		return t.Today + ", " + short
	case schedule.SameDay(d, schedule.AddDays(now, 1)):
		return t.Tomorrow + ", " + short
	case schedule.SameDay(d, schedule.AddDays(now, -1)):
		return t.Yesterday + ", " + short
	}
	return capitalize(short)
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

func dayLines(t *i18n.Catalog, d schedule.Day, now time.Time) []string {
	if d.Missing {
		return []string{t.NotPublished}
	}
	ivs := schedule.Intervals([]schedule.Day{d})
	if d.Planned {
		lines := []string{t.NotPublished}
		if len(ivs) > 0 {
			ranges := make([]string, len(ivs))
			for i, iv := range ivs {
				ranges[i] = clockRange(iv.From, iv.To)
			}
			lines = append(lines, t.PossibleOutages+": "+strings.Join(ranges, ", "))
		}
		return lines
	}
	if len(ivs) == 0 {
		return []string{t.AllDayOn}
	}
	lines := make([]string, 0, len(ivs))
	for _, iv := range ivs {
		emoji, suffix := "🔴", ""
		if iv.State == schedule.Maybe {
			emoji, suffix = "🟡", " "+t.PossibleSuffix
		}
		r := clockRange(iv.From, iv.To)
		if !iv.To.After(now) {
			r = "<s>" + r + "</s>"
		}
		lines = append(lines, emoji+" "+r+suffix)
	}
	return lines
}

// clockRange formats a range within (or ending at the end of) one day:
// "06:00–10:30", "23:00–24:00".
func clockRange(from, to time.Time) string {
	return from.In(schedule.Kyiv).Format("15:04") + "–" + endClock(from, to)
}

// endClock formats an interval end; a midnight end right after from's day is
// "24:00".
func endClock(from, to time.Time) string {
	to = to.In(schedule.Kyiv)
	if to.Equal(schedule.AddDays(from, 1)) {
		return "24:00"
	}
	return to.Format("15:04")
}

// rangeLabel formats an interval relative to now for the change line:
// "17:00–22:00", "tomorrow 06:00–10:00", "23:00–02:00", "17.12 06:00–10:00".
func rangeLabel(t *i18n.Catalog, iv schedule.Interval, now time.Time) string {
	from := iv.From.In(schedule.Kyiv)
	prefix := ""
	switch {
	case schedule.SameDay(from, now):
	case schedule.SameDay(from, schedule.AddDays(now, 1)):
		prefix = t.TomorrowRef + " "
	default:
		prefix = from.Format("02.01") + " "
	}
	return prefix + clockRange(iv.From, iv.To)
}

const maxRanges = 3

// rangeList joins at most maxRanges formatted intervals ("… and N more").
func rangeList(t *i18n.Catalog, ivs []schedule.Interval, format func(schedule.Interval) string) string {
	n := len(ivs)
	if n > maxRanges {
		ivs = ivs[:maxRanges]
	}
	parts := make([]string, len(ivs))
	for i, iv := range ivs {
		parts[i] = format(iv)
	}
	s := strings.Join(parts, ", ")
	if n > maxRanges {
		s += t.AndMore(n - maxRanges)
	}
	return s
}

func byState(ivs []schedule.Interval, st schedule.State) []schedule.Interval {
	var out []schedule.Interval
	for _, iv := range ivs {
		if iv.State == st {
			out = append(out, iv)
		}
	}
	return out
}

// ChangeLine renders a one-line summary of a change in language l, e.g.
// "⚡ Schedule changed: power off 17:00–22:00". Empty for a zero change.
func ChangeLine(l i18n.Lang, c schedule.Change, now time.Time) string {
	now = now.In(schedule.Kyiv)
	t := i18n.T(l)
	var parts []string

	if c.OutageStarted {
		s := "⚠️ " + Escape(strings.TrimSpace(c.Outage.Kind))
		if span := outageSpan(t, c.Outage, now); span != "" {
			s += ": " + span
		}
		parts = append(parts, s)
	}

	rel := func(iv schedule.Interval) string { return rangeLabel(t, iv, now) }
	var items []string
	if off := byState(c.Added, schedule.Off); len(off) > 0 {
		items = append(items, t.ChangeOff+" "+rangeList(t, off, rel))
	}
	if maybe := byState(c.Added, schedule.Maybe); len(maybe) > 0 {
		items = append(items, t.ChangeMaybe+" "+rangeList(t, maybe, rel))
	}
	if len(c.Removed) > 0 {
		items = append(items, t.ChangeCancelled+" "+rangeList(t, c.Removed, rel))
	}
	if c.Unpublished {
		items = append(items, t.ChangeWithdrawn)
	}
	if len(items) > 0 {
		parts = append(parts, t.Changed+": "+strings.Join(items, "; "))
	}

	for _, d := range c.Published {
		parts = append(parts, t.PublishedFor+" "+dayRef(t, d.Date, now)+": "+publishedSummary(t, d))
	}

	if c.OutageEnded {
		parts = append(parts, t.Ended+": "+Escape(strings.TrimSpace(c.Outage.Kind)))
	}
	return strings.Join(parts, " · ")
}

func dayRef(t *i18n.Catalog, date, now time.Time) string {
	d := date.In(schedule.Kyiv)
	switch {
	case schedule.SameDay(d, now):
		return t.TodayRef
	case schedule.SameDay(d, schedule.AddDays(now, 1)):
		return t.TomorrowRef
	}
	return t.Weekdays[d.Weekday()] + " " + d.Format("02.01")
}

func publishedSummary(t *i18n.Catalog, d schedule.Day) string {
	ivs := schedule.Intervals([]schedule.Day{d})
	// Ranges lie within the published day: no day prefix needed.
	clock := func(iv schedule.Interval) string { return clockRange(iv.From, iv.To) }
	var items []string
	if off := byState(ivs, schedule.Off); len(off) > 0 {
		items = append(items, t.ChangeOff+" "+rangeList(t, off, clock))
	}
	if maybe := byState(ivs, schedule.Maybe); len(maybe) > 0 {
		items = append(items, t.ChangeMaybe+" "+rangeList(t, maybe, clock))
	}
	if len(items) == 0 {
		return t.PublishedAllOn
	}
	return strings.Join(items, "; ")
}
