package bot

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tg "github.com/go-telegram/bot"

	"lightbot/internal/i18n"
	"lightbot/internal/schedule"
	"lightbot/internal/store"
)

var (
	ukT = i18n.T(i18n.UK)
	ruT = i18n.T(i18n.RU)
)

func kbLabels(kb Keyboard) []string {
	var out []string
	for _, row := range kb {
		for _, b := range row {
			out = append(out, b.Text)
		}
	}
	return out
}

func TestAutoDetectOnFirstInteraction(t *testing.T) {
	e := newEnv(t)
	e.b.dir = nil
	e.code = "uk-UA"
	e.text("/start")
	cs := e.send.take()
	if ops(cs) != "send,send" || cs[0].Text != ukT.GreetQueues || cs[1].Text != ukT.QueuePick {
		t.Fatalf("/start in uk: %v", cs)
	}
	if u := e.user(); u.Lang != "uk" || u.LangManual {
		t.Fatalf("user: lang=%q manual=%v", u.Lang, u.LangManual)
	}
	e.text("черга 3.2")
	cs = e.send.take()
	if ops(cs) != "send,send" || !strings.Contains(cs[0].Text, "Обрано: <b>Черга 3.2</b>") {
		t.Fatalf("confirmation: %v", cs)
	}
	live := cs[1]
	if !strings.HasPrefix(live.Text, "📍 Черга 3.2\n") || !slices.Equal(kbLabels(live.KB), []string{"🔄 Оновити", "📍 Черга", "🔔 Зі звуком"}) {
		t.Fatalf("live: %q %v", live.Text, kbLabels(live.KB))
	}

	// Not a user yet: replies use language_code without creating a record.
	e2 := newEnv(t)
	e2.code = "ru"
	e2.text("/schedule")
	if cs := e2.send.take(); ops(cs) != "send" || cs[0].Text != ruT.NotSetUp {
		t.Fatalf("ru /schedule: %v", cs)
	}
	e2.press(cbRefresh)
	if cs := e2.send.take(); cs[0].Text != ruT.ToastStart {
		t.Fatalf("ru toast: %v", cs)
	}
	if _, ok, _ := e2.st.Get(chat); ok {
		t.Fatal("user created by a hint")
	}
	// Unknown language_code: English, stored as such.
	e3 := newEnv(t)
	e3.code = "de"
	e3.text("/start")
	if cs := e3.send.take(); cs[0].Text != enT.GreetDirectory {
		t.Fatalf("de: %v", cs)
	}
	if u := e3.user(); u.Lang != "en" {
		t.Fatalf("de stored as %q", u.Lang)
	}
}

func TestExistingUserWithoutLangGetsDetected(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil) // saved before languages existed: Lang == ""
	e.code = ""    // no language_code: nothing stored, English shown
	e.press(cbRefresh)
	cs := e.send.take()
	if ops(cs) != "edit,answer" || cs[1].Text != "Refreshed" || !strings.Contains(cs[0].Text, "Queue 1.1") {
		t.Fatalf("no code: %v", cs)
	}
	if u := e.user(); u.Lang != "" {
		t.Fatalf("empty code stored %q", u.Lang)
	}
	e.code = "ru-RU"
	e.press(cbRefresh)
	cs = e.send.take()
	if ops(cs) != "edit,answer" || cs[1].Text != ruT.ToastRefreshed || !strings.Contains(cs[0].Text, "Очередь 1.1") ||
		cs[0].KB[0][0].Text != "🔄 Обновить" {
		t.Fatalf("ru: %v", cs)
	}
	if u := e.user(); u.Lang != "ru" || u.LangManual {
		t.Fatalf("user: %q %v", u.Lang, u.LangManual)
	}
	// Later updates with another language_code do not change it (only /start does).
	e.code = "uk"
	e.text("що там?")
	if u := e.user(); u.Lang != "ru" {
		t.Fatalf("plain text re-detected: %q", u.Lang)
	}
}

func TestStartRedetectsUnlessManual(t *testing.T) {
	e := newEnv(t)
	e.putUser(func(u *store.User) { u.Lang = "en" })
	e.code = "uk"
	e.text("/start")
	cs := e.send.take()
	if u := e.user(); u.Lang != "uk" {
		t.Fatalf("/start did not re-detect: %q", u.Lang)
	}
	if s := last(t, cs, "send"); !strings.Contains(s.Text, "Черга 1.1") {
		t.Fatalf("live after /start: %q", s.Text)
	}
	e.code = "" // empty code never changes a stored language
	e.text("/start")
	if u := e.user(); u.Lang != "uk" {
		t.Fatalf("empty code changed language: %q", u.Lang)
	}
	e.send.take()

	// Manual choice survives /start and later updates.
	e.code = "uk"
	e.text("/language")
	picker := last(t, e.send.take(), "send")
	e.pressOn(picker.Msg, "lang:ru")
	e.send.take()
	if u := e.user(); u.Lang != "ru" || !u.LangManual {
		t.Fatalf("manual: %q %v", u.Lang, u.LangManual)
	}
	e.text("/start")
	cs = e.send.take()
	if u := e.user(); u.Lang != "ru" || !u.LangManual {
		t.Fatalf("manual overwritten by /start: %q", u.Lang)
	}
	if s := last(t, cs, "send"); !strings.Contains(s.Text, "Очередь 1.1") {
		t.Fatalf("live after manual /start: %q", s.Text)
	}
	e.code = "en"
	e.press(cbNotify)
	if cs := e.send.take(); last(t, cs, "answer").Text != ruT.ToastAlertsOff {
		t.Fatalf("toast after manual: %v", cs)
	}
}

func TestLanguagePickerFlow(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	ctx := context.Background()
	if err := e.b.Sync(ctx, chat, nil); err != nil { // baseline: LiveText + fingerprint
		t.Fatal(err)
	}
	e.send.take()
	before := e.user()

	e.text("/language")
	cs := e.send.take()
	if ops(cs) != "send" || cs[0].Text != enT.LanguagePrompt || !cs[0].Silent {
		t.Fatalf("/language: %v", cs)
	}
	picker := cs[0]
	if !slices.Equal(kbLabels(picker.KB), []string{"🇬🇧 English", "🇺🇦 Українська", "🇷🇺 Русский"}) || len(picker.KB) != 3 ||
		picker.KB[1][0].Data != "lang:uk" {
		t.Fatalf("picker kb: %v", picker.KB)
	}

	// Garbage payloads are ignored.
	for _, data := range []string{"lang:xx", "lang:", "lang:UK", "lang:uk-UA", "lang:ua"} {
		e.pressOn(picker.Msg, data)
		if cs := e.send.take(); ops(cs) != "answer" || cs[0].Text != "" {
			t.Fatalf("%q: %v", data, cs)
		}
	}
	if u := e.user(); u.Lang != "" || u.LangManual {
		t.Fatalf("garbage changed language: %+v", u)
	}

	// Switch: toast in the new language, picker deleted, live message edited
	// silently in place — no new message, fingerprint unchanged.
	e.pressOn(picker.Msg, "lang:uk")
	cs = e.send.take()
	if ops(cs) != "answer,delete,edit" || cs[0].Text != "✅ Мова бота: українська" || cs[1].Msg != picker.Msg || cs[2].Msg != 10 {
		t.Fatalf("switch: %s %v", ops(cs), cs)
	}
	ed := cs[2]
	if !strings.Contains(ed.Text, "📍 м. Біла Церква, вул. Чорних Запорожців, 18 · Черга 1.1") || !strings.Contains(ed.Text, "Сьогодні, Вт 15.12") ||
		!slices.Equal(kbLabels(ed.KB), []string{"🔄 Оновити", "📍 Адреса", "🔔 Зі звуком"}) {
		t.Fatalf("edited live: %q %v", ed.Text, kbLabels(ed.KB))
	}
	u := e.user()
	if u.Lang != "uk" || !u.LangManual || u.LiveMsgID != 10 || u.LiveText != ed.Text || u.Fingerprint != before.Fingerprint ||
		!u.LiveMsgSentAt.Equal(before.LiveMsgSentAt) {
		t.Fatalf("user after switch: %+v", u)
	}
	// The next poll with unchanged data is a no-op (no notification).
	if err := e.b.Sync(ctx, chat, nil); err != nil {
		t.Fatal(err)
	}
	if cs := e.send.take(); len(cs) != 0 {
		t.Fatalf("sync after switch: %v", cs)
	}
	// A real change afterwards notifies in the new language.
	ch := schedule.Change{Added: []schedule.Interval{{From: testToday.Add(17 * time.Hour), To: testToday.Add(22 * time.Hour), State: schedule.Off}}}
	if err := e.b.Sync(ctx, chat, notifyFn(ch)); err != nil {
		t.Fatal(err)
	}
	cs = e.send.take()
	if ops(cs) != "send,delete" || !strings.HasPrefix(cs[0].Text, "⚡ Графік змінився: відключення 17:00–22:00\n\n📍") {
		t.Fatalf("notification in uk: %v", cs)
	}

	// Picker that cannot be deleted becomes a confirmation without keyboard.
	e.text("/language")
	picker = last(t, e.send.take(), "send")
	if picker.Text != ukT.LanguagePrompt {
		t.Fatalf("prompt in uk: %q", picker.Text)
	}
	e.send.deleteErr = func(int) error { return ErrCantDelete }
	e.pressOn(picker.Msg, "lang:ru")
	cs = e.send.take()
	if ops(cs) != "answer,delete,edit,edit" || cs[2].Msg != picker.Msg || cs[2].Text != ruT.LanguageSet || cs[2].KB != nil ||
		!strings.Contains(cs[3].Text, "Очередь 1.1") {
		t.Fatalf("undeletable picker: %s %v", ops(cs), cs)
	}
}

// Switching languages must never send a message with a notification.
func TestLanguageSwitchNeverNotifies(t *testing.T) {
	e := newEnv(t)
	e.putUser(func(u *store.User) { u.Lang = "en" })
	_ = e.b.Sync(context.Background(), chat, nil)
	e.send.take()
	for _, l := range []string{"ru", "uk", "en", "en"} {
		e.pressOn(55, "lang:"+l)
		for _, c := range e.send.take() {
			if c.Op == "send" || c.Op == "send-failed" {
				t.Fatalf("switch to %s sent a message: %+v", l, c)
			}
		}
	}
}

func TestLanguageWithoutQueue(t *testing.T) {
	e := newEnv(t)
	e.text("/language") // not a user yet
	picker := last(t, e.send.take(), "send")
	if _, ok, _ := e.st.Get(chat); ok {
		t.Fatal("/language created a user")
	}
	e.pressOn(picker.Msg, "lang:ru")
	cs := e.send.take()
	if ops(cs) != "answer,edit" || cs[0].Text != ruT.LanguageSet || cs[1].Text != ruT.LanguageSet || cs[1].KB != nil {
		t.Fatalf("confirmation: %v", cs)
	}
	if u := e.user(); u.Lang != "ru" || !u.LangManual || len(u.Groups) != 0 {
		t.Fatalf("user: %+v", u)
	}
	e.code = "uk"
	e.text("/start")
	cs = e.send.take()
	if ops(cs) != "send,send" || cs[0].Text != ruT.GreetDirectory || cs[1].Text != ruT.AskCity {
		t.Fatalf("/start after manual ru: %v", cs)
	}
}

func TestLanguageSwitchReshowsWizard(t *testing.T) {
	// Mirror mode: queue pick re-shown in place with fresh buttons.
	e := newEnv(t)
	e.b.dir = nil
	e.text("/start")
	cs := e.send.take()
	wiz := cs[1]
	e.text("/language")
	picker := last(t, e.send.take(), "send")
	e.pressOn(picker.Msg, "lang:uk")
	cs = e.send.take()
	if ops(cs) != "answer,edit,edit" || cs[1].Msg != picker.Msg || cs[1].Text != ukT.LanguageSet ||
		cs[2].Msg != wiz.Msg || cs[2].Text != ukT.QueuePick || len(cs[2].KB) != 3 {
		t.Fatalf("mirror wizard: %s %v", ops(cs), cs)
	}
	e.press(cs[2].KB[0][1].Data) // GPV1.2 via the new buttons
	cs = e.send.take()
	if !strings.Contains(cs[1].Text, "Обрано: <b>Черга 1.2</b>. Змінити чергу: /address.") {
		t.Fatalf("pick after switch: %v", cs)
	}

	// Address step: prompt re-shown in the new language.
	e = newEnv(t)
	e.dir.streets = map[string][]string{"м. Біла Церква": manyStreets()}
	e.text("/start")
	e.text("біла церква")
	wiz = last(t, e.send.take(), "send")
	e.text("/language")
	picker = last(t, e.send.take(), "send")
	e.pressOn(picker.Msg, "lang:ru")
	cs = e.send.take()
	if ops(cs) != "answer,edit,edit" || cs[2].Msg != wiz.Msg ||
		cs[2].Text != "Населённый пункт: <b>м. Біла Церква</b>\n"+ruT.AskStreet {
		t.Fatalf("address wizard: %s %v", ops(cs), cs)
	}
	if w := e.user().Wizard; w == nil || w.Step != store.StepStreet || w.City != "м. Біла Церква" {
		t.Fatalf("wizard state: %+v", w)
	}
}

func TestQueuePrefixes(t *testing.T) {
	for in, want := range map[string]schedule.Group{
		"3.1": "GPV3.1", "черга 3.1": "GPV3.1", "Черга 3.1": "GPV3.1", "ЧЕРГА3.1": "GPV3.1",
		"queue 2.2": "GPV2.2", "Queue 2,2": "GPV2.2", "QUEUE 2.2": "GPV2.2",
		"очередь 5.1": "GPV5.1", "Очередь 5,1": "GPV5.1", "ОЧЕРЕДЬ 5.1": "GPV5.1",
	} {
		if g, ok := parseGroup(in); !ok || g != want {
			t.Errorf("parseGroup(%q) = %q %v", in, g, ok)
		}
	}
	for _, in := range []string{"queue", "очередь 7.1", "черга", "queue queue 1.1"} {
		if g, ok := parseGroup(in); ok {
			t.Errorf("parseGroup(%q) accepted as %q", in, g)
		}
	}
	// Any prefix works in any UI language.
	e := newEnv(t)
	e.b.dir = nil
	e.code = "en"
	e.text("/start")
	e.text("очередь 4.1")
	if u := e.user(); len(u.Groups) != 1 || u.Groups[0] != "GPV4.1" {
		t.Fatalf("typed ru prefix in en UI: %+v", u.Groups)
	}
}

type fakeCommandSetter struct {
	calls []*tg.SetMyCommandsParams
	err   error
}

func (f *fakeCommandSetter) SetMyCommands(_ context.Context, p *tg.SetMyCommandsParams) (bool, error) {
	f.calls = append(f.calls, p)
	return f.err == nil, f.err
}

func TestRegisterCommandsInThreeLanguages(t *testing.T) {
	e := newEnv(t)
	f := &fakeCommandSetter{}
	if err := e.b.RegisterCommands(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 3 || f.calls[0].LanguageCode != "" || f.calls[1].LanguageCode != "uk" || f.calls[2].LanguageCode != "ru" {
		t.Fatalf("calls: %+v", f.calls)
	}
	want := map[int]string{0: "Show the schedule", 1: "Показати графік", 2: "Показать график"}
	for i, p := range f.calls {
		if p.Scope != nil {
			t.Errorf("call %d has a scope", i)
		}
		if p.Commands[0].Command != "schedule" || p.Commands[0].Description != want[i] {
			t.Errorf("call %d: %+v", i, p.Commands[0])
		}
		var names []string
		for _, c := range p.Commands {
			names = append(names, c.Command)
			if c.Description == "" {
				t.Errorf("call %d: empty description for %s", i, c.Command)
			}
		}
		if !slices.Equal(names, []string{"schedule", "address", "language", "start", "stop", "help"}) {
			t.Errorf("call %d commands: %v", i, names)
		}
	}
	if f.calls[1].Commands[1].Description != "Змінити адресу" || f.calls[2].Commands[2].Description != "Изменить язык" {
		t.Fatalf("translated descriptions: %+v %+v", f.calls[1].Commands, f.calls[2].Commands)
	}
	e.b.dir = nil
	if d := e.b.Commands(i18n.UK)[1].Description; d != "Змінити чергу" {
		t.Fatalf("mirror uk address command: %q", d)
	}
	// Failures are reported but all languages are attempted.
	f = &fakeCommandSetter{err: errors.New("boom")}
	if err := e.b.RegisterCommands(context.Background(), f); err == nil || len(f.calls) != 3 {
		t.Fatalf("err=%v calls=%d", err, len(f.calls))
	}
}

func TestHelpAndGreetingMentionLanguage(t *testing.T) {
	for _, l := range i18n.All {
		c := i18n.T(l)
		for _, s := range []string{c.HelpDirectory, c.HelpQueues, c.GreetDirectory, c.GreetQueues} {
			if !strings.Contains(s, "/language") {
				t.Errorf("%s: /language missing in %q", l, s)
			}
		}
	}
	e := newEnv(t)
	e.code = "uk"
	e.putUser(nil)
	e.text("/help")
	if cs := e.send.take(); cs[0].Text != ukT.HelpDirectory {
		t.Fatalf("uk help: %v", cs)
	}
	e.text("/nonsense")
	if cs := e.send.take(); cs[0].Text != ukT.UnknownCommand {
		t.Fatalf("uk unknown: %v", cs)
	}
}
