package bot

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"testing"
	"time"

	"lightbot/internal/i18n"
	"lightbot/internal/render"
	"lightbot/internal/schedule"
	"lightbot/internal/store"
)

// literalEscape matches a backslash followed by n or t: an escape sequence
// that ended up in a raw string (or was double-escaped) and would be shown
// literally in Telegram.
var literalEscape = regexp.MustCompile(`\\[nt]`)

// doubleEscaped matches HTML entities escaped twice ("&amp;lt;").
var doubleEscaped = regexp.MustCompile(`&amp;(amp|lt|gt|quot);`)

// collectTexts drives the user-facing flows of one mode and UI language
// through the fake sender and returns every text the bot wrote: messages,
// edits, callback toasts, button labels, command descriptions and the static
// prompts.
func collectTexts(t *testing.T, mirror bool, lang i18n.Lang) []string {
	t.Helper()
	e := newEnv(t)
	e.code = string(lang)
	if mirror {
		e.b.dir = nil
	} else {
		e.dir.streets = map[string][]string{
			"м. Біла Церква": manyStreets(),
			"с. Біла":        {"Без вулиці", "вул. Садова"},
			"с. Білогородка": {"вул. Миру", "вул. Лісова"},
		}
		houses := manyHouses()
		houses["99"] = schedule.House{Number: "99"} // no groups -> manual pick
		e.dir.houses = map[string]map[string]schedule.House{"м. Біла Церква|вул. Чорних Запорожців": houses}
	}

	var texts []string
	collect := func() {
		for _, c := range e.send.take() {
			texts = append(texts, c.Text)
			for _, row := range c.KB {
				for _, btn := range row {
					texts = append(texts, btn.Text)
				}
			}
		}
	}
	ctx := context.Background()

	// Not yet a user: callback toast and /schedule hint.
	e.press(cbRefresh)
	e.text("/schedule")
	collect()

	// Setup.
	e.text("/start")
	collect()
	if mirror {
		e.text("nonsense") // not a queue -> pick again
		e.press("w:stale:0")
		e.press(cbRefresh) // not configured yet
		e.text("3.2")
	} else {
		e.text("неіснуюче місто")
		e.text("біл") // several matches -> buttons + "none of these"
		e.press("w:stale:0")
		e.press("w:n1:x")
		e.text("біла церква")
		e.text("неіснуюча вулиця")
		e.text("Чорних")
		e.text("777")
		e.text("45") // prefix matches -> buttons
		e.press("w:m:m")
		e.text("/address")
		e.text("біла церква")
		e.text("Чорних")
		e.text("99") // house without queues
		e.text("1.1")
		e.text("/address")
		e.text("с. Біла") // few streets -> buttons
		e.text("/address")
		e.text("біла церква")
		e.text("Чорних")
		e.text("45А")
	}
	collect()

	// Live message flows.
	e.press(cbRefresh)
	e.press(cbNotify)
	e.press(cbNotify)
	e.text("hello")
	e.text("/help")
	e.text("/bogus")
	e.text("/language")
	collect()
	if u := e.user(); u.Lang != string(lang) {
		t.Fatalf("language not detected: %q, want %q", u.Lang, lang)
	}
	e.pressOn(7, cbLangPrefix+string(lang)) // same language: confirmation only
	e.pressOn(7, "lang:xx")
	collect()

	ch := schedule.Change{
		Added:     []schedule.Interval{{From: testToday.Add(17 * time.Hour), To: testToday.Add(22 * time.Hour), State: schedule.Off}},
		Removed:   []schedule.Interval{{From: testToday.Add(19 * time.Hour), To: testToday.Add(20 * time.Hour), State: schedule.Maybe}},
		Published: []schedule.Day{{Date: schedule.AddDays(testToday, 1)}},
	}
	snap := snapWith("GPV4.2", slotsOff([2]int{34, 44}))
	snap.Notice = "Шановні клієнти!\nТекст оголошення."
	e.sched.set(snap, true)
	if err := e.b.Sync(ctx, chat, notifyFn(ch)); err != nil {
		t.Fatal(err)
	}
	e.send.deleteErr = func(int) error { return ErrCantDelete }
	if err := e.b.Sync(ctx, chat, notifyFn(schedule.Change{})); err != nil {
		t.Fatal(err)
	}
	e.send.deleteErr = nil
	collect()

	// Wizard with the DTEK site failing / streets without houses.
	if !mirror {
		e.dir.err = errors.New("unavailable")
		e.text("/address")
		e.text("біла")
		e.dir.err = nil
		e.b.dir = notFoundHouses{e.dir}
		e.text("/address")
		e.text("біла церква")
		e.text("Чорних")
		e.b.dir = e.dir
		collect()
	}

	e.text("/stop")
	e.press(cbNotify)
	collect()

	tc := i18n.T(lang)
	for _, c := range e.b.Commands(lang) {
		texts = append(texts, c.Description)
	}
	for _, row := range languageKeyboard() {
		texts = append(texts, row[0].Text)
	}
	texts = append(texts, e.b.helpText(tc), e.b.greeting(tc), e.b.addressButton(tc),
		tc.AskCity, tc.AskStreet, tc.AskHouse, tc.StaleButton, tc.NoneFits, tc.Manual, tc.NoHouses, tc.QueuePick,
		tc.LanguagePrompt, tc.LanguageSet,
		askText(tc, store.StepCity), askText(tc, store.StepStreet), askText(tc, store.StepHouse), askText(tc, store.StepManualGroup),
		render.StaleStub(lang), render.StaleFooter(lang))
	return texts
}

// allCatalogTexts returns every string of a catalog (format functions called
// with sample arguments).
func allCatalogTexts(c *i18n.Catalog) []string {
	var out []string
	v := reflect.ValueOf(*c)
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		switch f.Kind() {
		case reflect.String:
			out = append(out, f.String())
		case reflect.Array:
			for j := 0; j < f.Len(); j++ {
				out = append(out, f.Index(j).String())
			}
		case reflect.Func:
			args := make([]reflect.Value, f.Type().NumIn())
			for a := range args {
				if f.Type().In(a).Kind() == reflect.Int {
					args[a] = reflect.ValueOf(2)
				} else {
					args[a] = reflect.ValueOf("x &amp; y")
				}
			}
			out = append(out, f.Call(args)[0].String())
		}
	}
	return out
}

func TestUserFacingTextsHaveNoLiteralEscapes(t *testing.T) {
	for _, lang := range i18n.All {
		for _, mode := range []struct {
			name   string
			mirror bool
		}{{"dtek", false}, {"mirror", true}} {
			t.Run(string(lang)+"/"+mode.name, func(t *testing.T) {
				texts := collectTexts(t, mode.mirror, lang)
				if len(texts) < 40 {
					t.Fatalf("too few texts collected: %d", len(texts))
				}
				texts = append(texts, allCatalogTexts(i18n.T(lang))...)
				for _, s := range texts {
					if literalEscape.MatchString(s) {
						t.Errorf("literal escape sequence in user-facing text: %q", s)
					}
					if doubleEscaped.MatchString(s) {
						t.Errorf("double-escaped HTML entity in user-facing text: %q", s)
					}
				}
			})
		}
	}
}
