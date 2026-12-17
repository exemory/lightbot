package render

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lightbot/internal/i18n"
	"lightbot/internal/schedule"
)

var update = flag.Bool("update", false, "rewrite golden files")

func kyiv(m time.Month, d, hh, mm int) time.Time {
	return time.Date(2026, m, d, hh, mm, 0, 0, schedule.Kyiv)
}

// day builds a day; ranges are [fromSlot, toSlot, state] triples.
func day(date time.Time, planned bool, ranges ...[3]int) schedule.Day {
	d := schedule.Day{Date: date, Planned: planned}
	for _, r := range ranges {
		for i := r[0]; i < r[1]; i++ {
			d.Slots[i] = schedule.State(r[2])
		}
	}
	return d
}

const (
	off   = int(schedule.Off)
	maybe = int(schedule.Maybe)
)

var (
	dec15 = kyiv(12, 15, 0, 0)
	dec16 = kyiv(12, 16, 0, 0)
)

func specToday() schedule.Day {
	// 06:00–10:30 off, 15:30–22:00 off, 23:00–24:00 maybe
	return day(dec15, false, [3]int{12, 21, off}, [3]int{31, 44, off}, [3]int{46, 48, maybe})
}

func TestLiveGolden(t *testing.T) {
	cases := []struct {
		name string
		v    View
	}{
		{"spec_example", View{
			Address:   schedule.Address{City: "м. Біла Церква", Street: "вул. Чорних Запорожців", House: "18"},
			Groups:    []schedule.Group{"GPV1.1"},
			Days:      []schedule.Day{specToday(), {Date: dec16, Planned: true, Missing: true}},
			Current:   schedule.Outage{Kind: "Аварійні ремонтні роботи", From: kyiv(12, 15, 10, 3), To: kyiv(12, 15, 20, 0)},
			UpdatedAt: kyiv(12, 15, 16, 6),
			Now:       kyiv(12, 15, 18, 0),
		}},
		{"light_on_manual_queue_preset_tomorrow_stale", View{
			Groups:    []schedule.Group{"GPV3.2"},
			Days:      []schedule.Day{day(dec15, false), day(dec16, true, [3]int{16, 24, maybe}, [3]int{40, 44, off})},
			Current:   schedule.Outage{Kind: "Стабілізаційне відключення (Згідно графіку погодинних відключень)", From: kyiv(12, 15, 15, 34)},
			UpdatedAt: kyiv(12, 15, 16, 6),
			Now:       kyiv(12, 15, 9, 30),
			Stale:     true,
		}},
		{"multi_group_escaping_tomorrow_fact", View{
			Address: schedule.Address{City: "с. Гореничі", Street: `вул. <Салютна> & "Нова"`, House: "45А"},
			Groups:  []schedule.Group{"GPV4.2", "GPV5.2"},
			Days: []schedule.Day{
				day(dec15, false, [3]int{0, 4, off}, [3]int{44, 48, off}),
				day(dec16, false, [3]int{0, 4, off}),
			},
			Current: schedule.Outage{Kind: "Аварійні <роботи>", To: kyiv(12, 16, 2, 0)},
			Now:     kyiv(12, 15, 22, 40),
		}},
		{"maybe_now_planned_today", View{
			Address:   schedule.Address{City: "м. Обухів", Street: "вул. Київська", House: "1"},
			Groups:    []schedule.Group{"GPV2.1"},
			Days:      []schedule.Day{day(dec15, true, [3]int{20, 30, off}), {Date: dec16, Planned: true, Missing: true}},
			UpdatedAt: kyiv(12, 15, 7, 0),
			Now:       kyiv(12, 15, 11, 0),
		}},
		{"notice_multiline_escaping", View{
			Groups:    []schedule.Group{"GPV1.1"},
			Days:      []schedule.Day{specToday(), {Date: dec16, Planned: true, Missing: true}},
			Current:   schedule.Outage{Kind: "Екстрені відключення", From: kyiv(12, 15, 17, 0)},
			UpdatedAt: kyiv(12, 15, 16, 6),
			Now:       kyiv(12, 15, 18, 0),
			Notice:    "  За наказом НЕК Укренерго 15.12 діють стабілізаційні відключення електроенергії.\r\n\n  \nВ частині <Бучанського> району & сіл застосовуються екстрені відключення.  \n",
		}},
		{"no_data", View{
			Days: []schedule.Day{{Date: dec15, Planned: true, Missing: true}, {Date: dec16, Planned: true, Missing: true}},
			Now:  kyiv(12, 15, 11, 0),
		}},
	}
	for _, tc := range cases {
		for _, l := range i18n.All {
			name := tc.name
			if l != i18n.EN {
				name += "." + string(l) // English goldens keep their original names
			}
			t.Run(name, func(t *testing.T) {
				v := tc.v
				v.Lang = l
				got := Live(v)
				golden(t, name, got)
				checkSpacing(t, got)
				if strings.Contains(got, "min") || strings.Contains(got, "хв") || strings.Contains(got, "мин") {
					t.Error("live text must not contain minute countdowns")
				}
			})
		}
	}
}

// checkSpacing asserts no leading/trailing blank lines and no double blank
// lines.
func checkSpacing(t *testing.T, got string) {
	t.Helper()
	if strings.Contains(got, "\n\n\n") || strings.HasPrefix(got, "\n") || strings.HasSuffix(got, "\n") {
		t.Errorf("bad blank lines in:\n%q", got)
	}
}

// Consecutive day blocks are separated by exactly one blank line; the
// footer stays one blank line after the last block.
func TestLiveDayBlockSpacing(t *testing.T) {
	tomorrowAllOn := day(dec16, false)
	cases := []struct {
		name string
		v    View
		want []string
	}{
		{"two days", View{
			Groups: []schedule.Group{"GPV1.1"}, Days: []schedule.Day{specToday(), tomorrowAllOn},
			UpdatedAt: kyiv(12, 15, 16, 6), Now: kyiv(12, 15, 18, 0),
		}, []string{"🟡 23:00–24:00 possible\n\n<b>Tomorrow, Wed 16.12</b>\nPower on all day ✅\n\nUpdated by DTEK: 15.12 16:06"}},
		{"one day stale", View{
			Groups: []schedule.Group{"GPV1.1"}, Days: []schedule.Day{specToday()},
			Now: kyiv(12, 15, 18, 0), Stale: true, Notice: "Увага",
		}, []string{"\n\n📢 <i>Увага</i>\n\n<b>Today, Tue 15.12</b>\n", "possible\n\n" + StaleFooter(i18n.EN)}},
		{"no days", View{Groups: []schedule.Group{"GPV1.1"}, Now: kyiv(12, 15, 18, 0), Stale: true}, nil},
	}
	for _, tc := range cases {
		for _, l := range i18n.All {
			v := tc.v
			v.Lang = l
			got := Live(v)
			checkSpacing(t, got)
			if n := len(v.Days); n > 0 {
				if c := strings.Count(got, "\n\n<b>"); c != n {
					t.Errorf("%s/%s: %d day headers preceded by one blank line, want %d:\n%s", tc.name, l, c, n, got)
				}
			}
			if l != i18n.EN {
				continue
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("%s: %q missing in:\n%s", tc.name, w, got)
				}
			}
		}
	}
}

func TestEmptyLangIsEnglish(t *testing.T) {
	v := View{Groups: []schedule.Group{"GPV1.1"}, Days: []schedule.Day{specToday()}, Now: kyiv(12, 15, 18, 0), Stale: true}
	en := v
	en.Lang = i18n.EN
	if Live(v) != Live(en) || !strings.Contains(Live(v), "Power is off") {
		t.Fatalf("empty Lang must render English:\n%s", Live(v))
	}
	if StaleStub("") != StaleStub(i18n.EN) || StaleFooter("xx") != StaleFooter(i18n.EN) {
		t.Fatal("stub/footer fallback")
	}
}

// Source data is never translated: the same Ukrainian address, outage kind
// and banner appear verbatim (escaped) in every language.
func TestSourceDataUntranslated(t *testing.T) {
	v := View{
		Address: schedule.Address{City: "м. Біла Церква", Street: "вул. Чорних Запорожців", House: "18"},
		Groups:  []schedule.Group{"GPV1.1"},
		Days:    []schedule.Day{specToday()},
		Current: schedule.Outage{Kind: "Аварійні ремонтні роботи", From: kyiv(12, 15, 10, 3), To: kyiv(12, 15, 20, 0)},
		Now:     kyiv(12, 15, 18, 0),
		Notice:  "Шановні клієнти! <увага>",
	}
	for _, l := range i18n.All {
		v.Lang = l
		got := Live(v)
		for _, want := range []string{"м. Біла Церква, вул. Чорних Запорожців, 18", "⚠️ Аварійні ремонтні роботи: 10:03–20:00", "📢 <i>Шановні клієнти! &lt;увага&gt;</i>"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q missing in:\n%s", l, want, got)
			}
		}
	}
}

func TestLiveNotice(t *testing.T) {
	base := View{
		Groups: []schedule.Group{"GPV1.1"},
		Days:   []schedule.Day{specToday()},
		Now:    kyiv(12, 15, 18, 0),
	}
	without := Live(base)
	long := strings.Repeat("ж", MaxNoticeRunes-1) + " довгий хвіст"
	cases := []struct {
		name, notice, want string
	}{
		{"empty", "", ""},
		{"blank", " \n \n", ""},
		{"single", "Увага!", "📢 <i>Увага!</i>"},
		{"html", `a <b> & "c"`, `📢 <i>a &lt;b&gt; &amp; "c"</i>`},
		{"multi-line", "Рядок 1\n\n\n  Рядок 2  ", "📢 <i>Рядок 1\nРядок 2</i>"},
		{"exact cap", strings.Repeat("я", MaxNoticeRunes), "📢 <i>" + strings.Repeat("я", MaxNoticeRunes) + "</i>"},
		{"over-long", long, "📢 <i>" + strings.Repeat("ж", MaxNoticeRunes-1) + "…</i>"},
		{"cut before escaping", strings.Repeat("я", MaxNoticeRunes-1) + "&&&", "📢 <i>" + strings.Repeat("я", MaxNoticeRunes-1) + "&amp;…</i>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := base
			v.Notice = tc.notice
			got := Live(v)
			if tc.want == "" {
				if got != without || strings.Contains(got, "📢") {
					t.Fatalf("empty notice must render no block:\n%s", got)
				}
				return
			}
			// Own block between the status line(s) and the first day section.
			wantPart := "\n\n" + tc.want + "\n\n<b>Today"
			if !strings.Contains(got, wantPart) {
				t.Fatalf("notice block missing or misplaced; want %q in:\n%s", wantPart, got)
			}
			if n := len([]rune(got)); n > len([]rune(without))+MaxNoticeRunes+40 {
				t.Fatalf("message too long: %d runes", n)
			}
		})
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	if got != string(want) {
		t.Errorf("mismatch for %s\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func TestStatusLineUntil(t *testing.T) {
	today := specToday()
	tomorrow := day(dec16, false, [3]int{0, 4, off})
	days := []schedule.Day{today, tomorrow}
	tests := []struct {
		now  time.Time
		want string
	}{
		{kyiv(12, 15, 5, 59), "🟢 Power is on — until 06:00"},
		{kyiv(12, 15, 6, 1), "🔴 Power is off — until 10:30"},
		{kyiv(12, 15, 12, 0), "🟢 Power is on — until 15:30"},
		{kyiv(12, 15, 22, 15), "🟢 Power is on — until 23:00"},
		{kyiv(12, 15, 23, 15), "🟡 Outage possible — until 24:00"},
		{kyiv(12, 16, 0, 30), "🔴 Power is off — until 02:00"},
		{kyiv(12, 16, 3, 0), "🟢 Power is on"},
	}
	for _, tt := range tests {
		if got := statusLine(i18n.T(i18n.EN), days, tt.now); got != tt.want {
			t.Errorf("statusLine(%v) = %q, want %q", tt.now.Format("02.01 15:04"), got, tt.want)
		}
	}
	// Off running into tomorrow.
	t2 := day(dec15, false, [3]int{46, 48, off})
	if got := statusLine(i18n.T(i18n.EN), []schedule.Day{t2, tomorrow}, kyiv(12, 15, 23, 10)); got != "🔴 Power is off — until tomorrow 02:00" {
		t.Errorf("across midnight: %q", got)
	}
	for l, want := range map[i18n.Lang]string{
		i18n.UK: "🔴 Світла немає — до завтра 02:00",
		i18n.RU: "🔴 Света нет — до завтра 02:00",
	} {
		if got := statusLine(i18n.T(l), []schedule.Day{t2, tomorrow}, kyiv(12, 15, 23, 10)); got != want {
			t.Errorf("%s across midnight: %q, want %q", l, got, want)
		}
	}
	if got := statusLine(i18n.T(i18n.UK), days, kyiv(12, 15, 5, 59)); got != "🟢 Світло є — до 06:00" {
		t.Errorf("uk on: %q", got)
	}
	if got := statusLine(i18n.T(i18n.RU), days, kyiv(12, 15, 23, 15)); got != "🟡 Возможно отключение — до 24:00" {
		t.Errorf("ru maybe: %q", got)
	}
}

func TestChangeLine(t *testing.T) {
	now := kyiv(12, 15, 16, 10)
	em := schedule.Outage{Kind: "Аварійні ремонтні роботи", From: kyiv(12, 15, 10, 3), To: kyiv(12, 15, 20, 0)}
	tests := []struct {
		name string
		c    schedule.Change
		want string
	}{
		{"zero", schedule.Change{}, ""},
		{"spec example", schedule.Change{Added: []schedule.Interval{
			{From: kyiv(12, 15, 17, 0), To: kyiv(12, 15, 22, 0), State: schedule.Off},
		}}, "⚡ Schedule changed: power off 17:00–22:00"},
		{"mixed", schedule.Change{
			Added: []schedule.Interval{
				{From: kyiv(12, 15, 17, 0), To: kyiv(12, 15, 18, 0), State: schedule.Off},
				{From: kyiv(12, 15, 23, 0), To: kyiv(12, 16, 0, 0), State: schedule.Maybe},
				{From: kyiv(12, 16, 6, 0), To: kyiv(12, 16, 8, 0), State: schedule.Off},
			},
			Removed: []schedule.Interval{{From: kyiv(12, 15, 19, 0), To: kyiv(12, 15, 21, 30), State: schedule.Off}},
		}, "⚡ Schedule changed: power off 17:00–18:00, tomorrow 06:00–08:00; outage possible 23:00–24:00; outage cancelled 19:00–21:30"},
		{"across midnight", schedule.Change{Added: []schedule.Interval{
			{From: kyiv(12, 15, 23, 0), To: kyiv(12, 16, 2, 0), State: schedule.Off},
		}}, "⚡ Schedule changed: power off 23:00–02:00"},
		{"many ranges capped", schedule.Change{Added: []schedule.Interval{
			{From: kyiv(12, 15, 17, 0), To: kyiv(12, 15, 18, 0), State: schedule.Off},
			{From: kyiv(12, 15, 19, 0), To: kyiv(12, 15, 20, 0), State: schedule.Off},
			{From: kyiv(12, 15, 21, 0), To: kyiv(12, 15, 22, 0), State: schedule.Off},
			{From: kyiv(12, 15, 23, 0), To: kyiv(12, 15, 23, 30), State: schedule.Off},
			{From: kyiv(12, 16, 1, 0), To: kyiv(12, 16, 2, 0), State: schedule.Off},
		}}, "⚡ Schedule changed: power off 17:00–18:00, 19:00–20:00, 21:00–22:00 and 2 more"},
		{"published tomorrow", schedule.Change{Published: []schedule.Day{
			day(dec16, false, [3]int{12, 20, off}, [3]int{36, 44, off}, [3]int{46, 48, maybe}),
		}}, "📅 Schedule for tomorrow: power off 06:00–10:00, 18:00–22:00; outage possible 23:00–24:00"},
		{"published all on", schedule.Change{Published: []schedule.Day{day(dec16, false)}}, "📅 Schedule for tomorrow: power on all day ✅"},
		{"outage started", schedule.Change{OutageStarted: true, Outage: em}, "⚠️ Аварійні ремонтні роботи: 10:03–20:00"},
		{"outage ended escaped", schedule.Change{OutageEnded: true, Outage: schedule.Outage{Kind: "A<b>&"}}, "✅ Ended: A&lt;b&gt;&amp;"},
		{"combined", schedule.Change{
			OutageStarted: true, Outage: em,
			Removed:   []schedule.Interval{{From: kyiv(12, 15, 18, 0), To: kyiv(12, 15, 19, 0), State: schedule.Maybe}},
			Published: []schedule.Day{day(dec16, false)},
		}, "⚠️ Аварійні ремонтні роботи: 10:03–20:00 · ⚡ Schedule changed: outage cancelled 18:00–19:00 · 📅 Schedule for tomorrow: power on all day ✅"},
		{"unpublished", schedule.Change{Unpublished: true}, "⚡ Schedule changed: part of the schedule withdrawn"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ChangeLine(i18n.EN, tt.c, now)
			if got != tt.want {
				t.Errorf("\n got %q\nwant %q", got, tt.want)
			}
			if strings.Contains(got, "\n") {
				t.Error("change line must be a single line")
			}
		})
	}
}

func TestChangeLineFromDiff(t *testing.T) {
	// End-to-end: domain Diff -> one-line summary.
	now := kyiv(12, 15, 12, 0)
	old := []schedule.Day{specToday(), {Date: dec16, Planned: true, Missing: true}}
	nt := specToday()
	for i := 44; i < 46; i++ {
		nt.Slots[i] = schedule.Off // 22:00–23:00 now off too
	}
	got := ChangeLine(i18n.EN, schedule.Diff(old, []schedule.Day{nt, day(dec16, false)}, now), now)
	want := "⚡ Schedule changed: power off 22:00–23:00 · 📅 Schedule for tomorrow: power on all day ✅"
	if got != want {
		t.Fatalf("\n got %q\nwant %q", got, want)
	}
}

func TestNotification(t *testing.T) {
	v := View{Groups: []schedule.Group{"GPV1.1"}, Days: []schedule.Day{specToday()}, Now: kyiv(12, 15, 12, 0)}
	c := schedule.Change{Added: []schedule.Interval{{From: kyiv(12, 15, 17, 0), To: kyiv(12, 15, 22, 0), State: schedule.Off}}}
	got := Notification(c, v)
	if !strings.HasPrefix(got, "⚡ Schedule changed: power off 17:00–22:00\n\n📍 Queue 1.1\n") {
		t.Fatalf("got %q", got)
	}
	if Notification(schedule.Change{}, v) != Live(v) {
		t.Fatal("zero change notification should be the live text")
	}
}

func TestQueueLabelAndEscape(t *testing.T) {
	if QueueLabel(i18n.EN, nil) != "" || QueueLabel(i18n.EN, []schedule.Group{"GPV1.1"}) != "Queue 1.1" ||
		QueueLabel(i18n.EN, []schedule.Group{"GPV4.2", "GPV5.2"}) != "Queues 4.2, 5.2" {
		t.Fatal("QueueLabel")
	}
	if QueueLabel(i18n.UK, []schedule.Group{"GPV1.1"}) != "Черга 1.1" || QueueLabel(i18n.UK, []schedule.Group{"GPV4.2", "GPV5.2"}) != "Черги 4.2, 5.2" ||
		QueueLabel(i18n.RU, []schedule.Group{"GPV1.1"}) != "Очередь 1.1" || QueueLabel(i18n.RU, []schedule.Group{"GPV4.2", "GPV5.2"}) != "Очереди 4.2, 5.2" ||
		QueueLabel("", []schedule.Group{"GPV1.1"}) != "Queue 1.1" {
		t.Fatal("QueueLabel translations")
	}
	if Escape(`<a href="x">&</a>`) != `&lt;a href="x"&gt;&amp;&lt;/a&gt;` {
		t.Fatal("Escape")
	}
}

func TestChangeLineTranslated(t *testing.T) {
	now := kyiv(12, 15, 16, 10)
	c := schedule.Change{
		OutageStarted: true,
		Outage:        schedule.Outage{Kind: "Аварійні ремонтні роботи", From: kyiv(12, 15, 10, 3)},
		Added: []schedule.Interval{
			{From: kyiv(12, 15, 17, 0), To: kyiv(12, 15, 18, 0), State: schedule.Off},
			{From: kyiv(12, 15, 23, 0), To: kyiv(12, 16, 0, 0), State: schedule.Maybe},
			{From: kyiv(12, 16, 6, 0), To: kyiv(12, 16, 8, 0), State: schedule.Off},
			{From: kyiv(12, 16, 9, 0), To: kyiv(12, 16, 10, 0), State: schedule.Off},
			{From: kyiv(12, 16, 11, 0), To: kyiv(12, 16, 12, 0), State: schedule.Off},
		},
		Removed:     []schedule.Interval{{From: kyiv(12, 15, 19, 0), To: kyiv(12, 15, 21, 30), State: schedule.Off}},
		Unpublished: true,
		Published:   []schedule.Day{day(dec16, false), day(kyiv(12, 17, 0, 0), false, [3]int{12, 20, off})},
	}
	want := map[i18n.Lang]string{
		i18n.EN: "⚠️ Аварійні ремонтні роботи: from 10:03 · ⚡ Schedule changed: power off 17:00–18:00, tomorrow 06:00–08:00, tomorrow 09:00–10:00 and 1 more; outage possible 23:00–24:00; outage cancelled 19:00–21:30; part of the schedule withdrawn · 📅 Schedule for tomorrow: power on all day ✅ · 📅 Schedule for Thu 17.12: power off 06:00–10:00",
		i18n.UK: "⚠️ Аварійні ремонтні роботи: з 10:03 · ⚡ Графік змінився: відключення 17:00–18:00, завтра 06:00–08:00, завтра 09:00–10:00 та ще 1; можливе відключення 23:00–24:00; скасовано відключення 19:00–21:30; частину графіка відкликано · 📅 Графік на завтра: світло весь день ✅ · 📅 Графік на Чт 17.12: відключення 06:00–10:00",
		i18n.RU: "⚠️ Аварійні ремонтні роботи: с 10:03 · ⚡ График изменился: отключение 17:00–18:00, завтра 06:00–08:00, завтра 09:00–10:00 и ещё 1; возможно отключение 23:00–24:00; отменено отключение 19:00–21:30; часть графика отозвана · 📅 График на завтра: свет весь день ✅ · 📅 График на Чт 17.12: отключение 06:00–10:00",
	}
	for l, w := range want {
		if got := ChangeLine(l, c, now); got != w {
			t.Errorf("%s:\n got %q\nwant %q", l, got, w)
		}
	}
	ended := schedule.Change{OutageEnded: true, Outage: schedule.Outage{Kind: "Аварійні <роботи>"}}
	if got := ChangeLine(i18n.UK, ended, now); got != "✅ Завершено: Аварійні &lt;роботи&gt;" {
		t.Errorf("uk ended: %q", got)
	}
	v := View{Groups: []schedule.Group{"GPV1.1"}, Days: []schedule.Day{specToday()}, Now: now, Lang: i18n.RU}
	if got := Notification(schedule.Change{Unpublished: true}, v); !strings.HasPrefix(got, "⚡ График изменился: часть графика отозвана\n\n📍 Очередь 1.1\n") {
		t.Errorf("ru notification: %q", got)
	}
}
