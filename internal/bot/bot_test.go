package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	tg "github.com/go-telegram/bot"

	"lightbot/internal/dtek"
	"lightbot/internal/i18n"
	"lightbot/internal/render"
	"lightbot/internal/schedule"
	"lightbot/internal/store"
)

// enT is the English catalog (the default UI language of these tests).
var enT = i18n.T(i18n.EN)

func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		"м. Біла Церква":         "біла церква",
		"  БІЛА   церква ":       "біла церква",
		"м.Біла Церква":          "біла церква",
		"вул. Чорних Запорожців": "чорних запорожців",
		"пров. Шевченка":         "шевченка",
		"смт Гостомель":          "гостомель",
		"с-ще Ґрунтове":          "грунтове",
		"вул. Слов’янська":       "слов'янська",
		"вул. Словʼянська":       "слов'янська",
		"просп. Незалежності, 1": "незалежності 1",
		"с. Гореничі":            "гореничі",
		"вул. «Героїв Майдану»":  "героїв майдану",
		"Без вулиці":             "без вулиці",
		"вул. Ярослава Мудрого ": "ярослава мудрого",
	}
	for in, want := range cases {
		if got := NormalizeName(in); got != want {
			t.Errorf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeHouse(t *testing.T) {
	cases := map[string]string{
		"45A":     "45а", // Latin A
		"45а":     "45а",
		"45 А":    "45а",
		"буд. 18": "18",
		"12B":     "12в",
		"7/1":     "7/1",
	}
	for in, want := range cases {
		if got := NormalizeHouse(in); got != want {
			t.Errorf("NormalizeHouse(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatchRanking(t *testing.T) {
	opts := []string{"с. Білогородка", "м. Біла Церква", "с. Мала Біла", "с. Біла", "с. Небілиця"}
	got, exact := Match("біла", opts, NormalizeName)
	want := []string{"с. Біла", "м. Біла Церква", "с. Мала Біла"} // exact > prefix > word prefix
	if !slices.Equal(got, want) || exact != 1 {
		t.Fatalf("Match = %q exact=%d, want %q exact=1", got, exact, want)
	}
	got, exact = Match("біл", opts, NormalizeName)
	if exact != 0 || len(got) != 5 || got[0] != "с. Біла" || got[3] != "с. Мала Біла" || got[4] != "с. Небілиця" {
		t.Fatalf("Match(біл) = %q exact=%d", got, exact)
	}
	if got, _ := Match("  ", opts, NormalizeName); got != nil {
		t.Fatalf("empty query matched %q", got)
	}
	if got, _ := Match("xyz", opts, NormalizeName); len(got) != 0 {
		t.Fatalf("no-match query matched %q", got)
	}
	// Apostrophe variants and ґ fold.
	if got, exact := Match("словʼянська", []string{"вул. Слов'янська"}, NormalizeName); len(got) != 1 || exact != 1 {
		t.Fatalf("apostrophe fold: %q %d", got, exact)
	}
}

func TestMatchHouse(t *testing.T) {
	houses := []string{"1", "10", "100", "1А", "18", "45А", "45Б"}
	got, exact := MatchHouse("45a", houses)
	if !slices.Equal(got, []string{"45А"}) || exact != 1 {
		t.Fatalf("45a: %q %d", got, exact)
	}
	got, exact = MatchHouse("1", houses)
	if exact != 1 || !slices.Equal(got, []string{"1", "1А", "10", "18", "100"}) {
		t.Fatalf("1: %q %d", got, exact)
	}
	got, exact = MatchHouse("45", houses)
	if exact != 0 || !slices.Equal(got, []string{"45А", "45Б"}) {
		t.Fatalf("45: %q %d", got, exact)
	}
}

func TestParseGroup(t *testing.T) {
	for in, want := range map[string]schedule.Group{"1.1": "GPV1.1", "GPV6.2": "GPV6.2", "черга 4.2": "GPV4.2", "3,1": "GPV3.1"} {
		if g, ok := parseGroup(in); !ok || g != want {
			t.Errorf("parseGroup(%q) = %q %v", in, g, ok)
		}
	}
	if _, ok := parseGroup("7.1"); ok {
		t.Error("7.1 accepted")
	}
}

func TestCommandParse(t *testing.T) {
	for in, want := range map[string]string{"/start": "start", "/Schedule@lightbot x": "schedule", "hello": "", "/": ""} {
		if got := command(in); got != want {
			t.Errorf("command(%q) = %q, want %q", in, got, want)
		}
	}
}

func manyStreets() []string {
	s := []string{"вул. Чорних Запорожців", "пров. Шевченка", "вул. Шевченка"}
	for i := 0; i < 10; i++ {
		s = append(s, fmt.Sprintf("вул. Вулиця %d", i))
	}
	return s
}

func manyHouses() map[string]schedule.House {
	h := map[string]schedule.House{
		"18":  {Number: "18", Groups: []schedule.Group{"GPV1.1"}},
		"45А": {Number: "45А", Groups: []schedule.Group{"GPV4.2", "GPV5.2"}, Current: schedule.Outage{Kind: "Аварійні ремонтні роботи", From: testNow.Add(-2 * time.Hour), To: testNow.Add(8 * time.Hour)}},
		"45Б": {Number: "45Б", Groups: []schedule.Group{"GPV4.2"}},
	}
	for i := 1; i <= 10; i++ {
		n := fmt.Sprint(i)
		h[n] = schedule.House{Number: n, Groups: []schedule.Group{"GPV2.1"}}
	}
	return h
}

func TestWizardFullFlowTyped(t *testing.T) {
	e := newEnv(t)
	e.dir.streets = map[string][]string{
		"м. Біла Церква": manyStreets(),
		"с. Біла":        {"Без вулиці", "вул. Садова"},
		"с. Білогородка": {"вул. Миру", "вул. Лісова"},
	}
	e.dir.houses = map[string]map[string]schedule.House{"м. Біла Церква|вул. Чорних Запорожців": manyHouses()}

	e.text("/start")
	cs := e.send.take()
	if ops(cs) != "send,send" || last(t, cs, "send").Text != enT.AskCity {
		t.Fatalf("/start: %s %v", ops(cs), cs)
	}
	if w := e.user().Wizard; w == nil || w.Step != store.StepCity {
		t.Fatalf("wizard: %+v", w)
	}

	e.text("біла церква") // single exact match -> auto-select; >8 streets -> ask text
	cs = e.send.take()
	if s := last(t, cs, "send"); !strings.Contains(s.Text, enT.AskStreet) || !strings.Contains(s.Text, "м. Біла Церква") {
		t.Fatalf("street prompt: %q", s.Text)
	}
	if w := e.user().Wizard; w.Step != store.StepStreet || w.City != "м. Біла Церква" {
		t.Fatalf("wizard after city: %+v", w)
	}

	e.text("Чорних") // single prefix match; >8 houses -> ask text
	cs = e.send.take()
	if s := last(t, cs, "send"); !strings.Contains(s.Text, enT.AskHouse) {
		t.Fatalf("house prompt: %q", s.Text)
	}

	e.text("99")
	if s := last(t, e.send.take(), "send"); !strings.Contains(s.Text, "not found") {
		t.Fatalf("unknown house: %q", s.Text)
	}

	e.text("45a") // Latin a
	cs = e.send.take()
	if ops(cs) != "send,send" {
		t.Fatalf("completion ops: %s", ops(cs))
	}
	if !strings.Contains(cs[0].Text, "Address saved") || !strings.Contains(cs[0].Text, "Queues 4.2, 5.2") {
		t.Fatalf("confirmation: %q", cs[0].Text)
	}
	live := cs[1]
	if len(live.KB) != 1 || live.KB[0][0].Data != cbRefresh || !strings.Contains(live.Text, "Аварійні ремонтні роботи") {
		t.Fatalf("live message: %q kb=%v", live.Text, live.KB)
	}
	u := e.user()
	if u.Wizard != nil || u.Address.House != "45А" || !slices.Equal(u.Groups, []schedule.Group{"GPV4.2", "GPV5.2"}) ||
		u.LiveMsgID != live.Msg || u.Fingerprint == "" || u.LiveText != live.Text || !u.Outage.Emergency() {
		t.Fatalf("user after wizard: %+v", u)
	}
}

func TestWizardButtonsAndStaleNonce(t *testing.T) {
	e := newEnv(t)
	e.dir.streets = map[string][]string{
		"м. Біла Церква": {"вул. Чорних Запорожців", "вул. Садова"},
		"с. Біла":        {"Без вулиці"},
		"с. Білогородка": {"вул. Миру"},
	}
	e.dir.houses = map[string]map[string]schedule.House{
		"с. Біла|Без вулиці": {"5": {Number: "5", Groups: []schedule.Group{"GPV3.2"}}, "7": {Number: "7", Groups: []schedule.Group{"GPV3.1"}}},
	}
	e.text("/address")
	e.send.take()
	e.text("біл") // prefix matches only -> buttons
	cs := e.send.take()
	offer := last(t, cs, "send")
	if len(offer.KB) != 4 || offer.KB[3][0].Text != enT.NoneFits {
		t.Fatalf("offer kb: %v", offer.KB)
	}
	w := e.user().Wizard
	if w.Nonce != "n1" || len(w.Candidates) != 3 || w.MsgID != offer.Msg {
		t.Fatalf("wizard: %+v", w)
	}

	e.press("w:bogus:0")
	if cs := e.send.take(); ops(cs) != "answer" || cs[0].Text != enT.StaleButton {
		t.Fatalf("stale press: %v", cs)
	}

	// "None fits" -> asked again for the city, buttons removed.
	e.press("w:n1:x")
	cs = e.send.take()
	if ops(cs) != "answer,edit" || cs[1].Text != enT.AskCity || cs[1].KB != nil {
		t.Fatalf("none fits: %v", cs)
	}

	e.text("біл")
	e.send.take()
	idx := slices.Index(e.user().Wizard.Candidates, "с. Біла")
	e.press(fmt.Sprintf("w:n2:%d", idx)) // city with a single street -> auto street -> 2 houses -> buttons
	cs = e.send.take()
	ed := last(t, cs, "edit")
	if ed.Msg != offer.Msg+1 || len(ed.KB) != 3 || !strings.Contains(ed.Text, "Без вулиці") {
		t.Fatalf("house buttons: %+v", ed)
	}
	w = e.user().Wizard
	if w.Step != store.StepHouse || w.City != "с. Біла" || w.Street != "Без вулиці" {
		t.Fatalf("wizard: %+v", w)
	}
	e.press("w:n2:0") // old nonce
	if cs := e.send.take(); cs[0].Text != enT.StaleButton {
		t.Fatalf("old nonce accepted: %v", cs)
	}
	e.press(fmt.Sprintf("w:n3:%d", slices.Index(w.Candidates, "7")))
	u := e.user()
	if u.Address != (schedule.Address{City: "с. Біла", Street: "Без вулиці", House: "7"}) || u.Groups[0] != "GPV3.1" || u.LiveMsgID == 0 {
		t.Fatalf("user: %+v", u)
	}
}

func TestWizardBlockedManualPick(t *testing.T) {
	e := newEnv(t)
	e.dir.err = fmt.Errorf("wrap: %w", dtek.ErrBlocked)
	e.text("/start")
	e.send.take()
	e.text("Біла Церква")
	cs := e.send.take()
	offer := last(t, cs, "send")
	if offer.Text != enT.Manual || len(offer.KB) != 3 || len(offer.KB[0]) != 4 || offer.KB[0][0].Text != "1.1" {
		t.Fatalf("manual offer: %q %v", offer.Text, offer.KB)
	}
	if w := e.user().Wizard; w.Step != store.StepManualGroup {
		t.Fatalf("step %q", w.Step)
	}
	e.press("w:n1:3") // GPV2.2
	cs = e.send.take()
	if ops(cs) != "answer,edit,send" || !strings.Contains(cs[1].Text, "Queue 2.2") {
		t.Fatalf("manual pick: %s %v", ops(cs), cs)
	}
	u := e.user()
	if !u.Address.IsZero() || !slices.Equal(u.Groups, []schedule.Group{"GPV2.2"}) || u.Wizard != nil {
		t.Fatalf("user: %+v", u)
	}
	// Typed queue also works.
	e.text("/address")
	e.text("Біла")
	e.text("6.2")
	if u := e.user(); u.Groups[0] != "GPV6.2" {
		t.Fatalf("typed queue: %+v", u.Groups)
	}
}

func TestWizardStreetWithoutHousesOffersManual(t *testing.T) {
	e := newEnv(t)
	e.dir.streets = map[string][]string{"с. Гореничі": {"вул. Салютна"}}
	e.b.dir = notFoundHouses{e.dir}
	e.text("/start")
	e.text("гореничі")
	if s := last(t, e.send.take(), "send"); s.Text != enT.NoHouses {
		t.Fatalf("got %q", s.Text)
	}
}

type notFoundHouses struct{ *fakeDir }

// Mirror mode: no address directory. The wizard is the queue pick with a
// lookup link; /address and 📍 mean "change queue".
func TestWizardWithoutDirectory(t *testing.T) {
	e := newEnv(t)
	e.b.dir = nil
	e.text("/start")
	cs := e.send.take()
	if ops(cs) != "send,send" || !strings.Contains(cs[0].Text, "queue") {
		t.Fatalf("/start: %s %v", ops(cs), cs)
	}
	offer := cs[1]
	if offer.Text != enT.QueuePick || !strings.Contains(offer.Text, `<a href="https://www.dtek-krem.com.ua/ua/shutdowns">`) ||
		len(offer.KB) != 3 || len(offer.KB[0]) != 4 || offer.KB[0][0].Text != "1.1" {
		t.Fatalf("queue offer: %q %v", offer.Text, offer.KB)
	}
	if w := e.user().Wizard; w == nil || w.Step != store.StepManualGroup {
		t.Fatalf("wizard: %+v", w)
	}
	e.press("w:n1:3") // GPV2.2
	cs = e.send.take()
	if ops(cs) != "answer,edit,send" || !strings.Contains(cs[1].Text, "Queue 2.2") || !strings.Contains(cs[1].Text, "Change queue") {
		t.Fatalf("pick: %s %v", ops(cs), cs)
	}
	if kb := cs[2].KB; len(kb) != 1 || kb[0][1].Text != "📍 Queue" || kb[0][1].Data != cbAddress {
		t.Fatalf("live keyboard: %v", kb)
	}
	if e.dir.calls != 0 {
		t.Fatal("directory used")
	}

	// 📍 button and /address: queue pick again; typed queue works.
	e.press(cbAddress)
	if cs := e.send.take(); ops(cs) != "answer,send" || cs[1].Text != enT.QueuePick {
		t.Fatalf("address button: %v", cs)
	}
	e.text("6.2")
	if u := e.user(); u.Groups[0] != "GPV6.2" || u.Wizard != nil {
		t.Fatalf("typed queue: %+v", u)
	}
	e.send.take()

	e.text("/help")
	if cs := e.send.take(); !strings.Contains(cs[0].Text, "change queue") || !strings.Contains(cs[0].Text, "mirror") {
		t.Fatalf("help: %q", cs[0].Text)
	}
	if cmds := e.b.Commands(i18n.EN); cmds[1].Command != "address" || cmds[1].Description != "Change queue" {
		t.Fatalf("commands: %v", cmds)
	}
}

// A user saved with an address in dtek mode (possibly mid-wizard) keeps
// working in mirror mode: stored groups are shown, a persisted address step
// turns into the queue pick.
func TestLegacyAddressUserWithoutDirectory(t *testing.T) {
	e := newEnv(t)
	e.b.dir = nil
	e.putUser(nil)
	e.text("/schedule")
	cs := e.send.take()
	if ops(cs) != "send,delete" || !strings.Contains(cs[0].Text, "Чорних Запорожців") || !strings.Contains(cs[0].Text, "Queue 1.1") {
		t.Fatalf("legacy schedule: %v", cs)
	}
	e.putUser(func(u *store.User) {
		u.Wizard = &store.WizardState{Step: store.StepStreet, City: "м. Біла Церква", Nonce: "old", Candidates: []string{"a"}, MsgID: 7}
	})
	e.text("Шевченка")
	if s := last(t, e.send.take(), "send"); s.Text != enT.QueuePick {
		t.Fatalf("persisted address step: %q", s.Text)
	}
	e.putUser(func(u *store.User) {
		u.Wizard = &store.WizardState{Step: store.StepHouse, City: "c", Street: "s", Nonce: "old", Candidates: []string{"1"}, MsgID: 7}
	})
	e.press("w:old:0")
	if cs := e.send.take(); ops(cs) != "answer,edit" || cs[1].Text != enT.QueuePick || cs[1].Msg != 7 {
		t.Fatalf("persisted house button: %v", cs)
	}
	if e.dir.calls != 0 {
		t.Fatal("directory used")
	}
}

func (notFoundHouses) Houses(context.Context, string, string) (map[string]schedule.House, error) {
	return nil, dtek.ErrNotFound
}

// --- live message manager ---

func notifyFn(change schedule.Change) SyncFunc {
	return func(*store.User, time.Time) (bool, schedule.Change) { return true, change }
}

func TestSyncSilentEditOnlyWhenTextChanges(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	ctx := context.Background()
	if err := e.b.Sync(ctx, chat, nil); err != nil {
		t.Fatal(err)
	}
	cs := e.send.take()
	if ops(cs) != "edit" || cs[0].Msg != 10 || len(cs[0].KB) != 1 {
		t.Fatalf("first sync: %v", cs)
	}
	u := e.user()
	if u.LiveText != cs[0].Text || u.Fingerprint == "" || u.LiveMsgID != 10 {
		t.Fatalf("user: %+v", u)
	}
	if err := e.b.Sync(ctx, chat, nil); err != nil {
		t.Fatal(err)
	}
	if cs := e.send.take(); len(cs) != 0 {
		t.Fatalf("no-op sync made calls: %v", cs)
	}
	// Time passes to the next half hour while the outage runs: status line changes.
	e.now = time.Date(2026, 12, 15, 17, 0, 0, 0, schedule.Kyiv)
	if err := e.b.Sync(ctx, chat, nil); err != nil {
		t.Fatal(err)
	}
	if cs := e.send.take(); ops(cs) != "edit" || !strings.Contains(cs[0].Text, "Power is off") {
		t.Fatalf("time passing: %v", cs)
	}
}

func TestSyncNotifyReplacesLiveMessage(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	ch := schedule.Change{Added: []schedule.Interval{{From: testToday.Add(17 * time.Hour), To: testToday.Add(22 * time.Hour), State: schedule.Off}}}
	if err := e.b.Sync(context.Background(), chat, notifyFn(ch)); err != nil {
		t.Fatal(err)
	}
	cs := e.send.take()
	if ops(cs) != "send,delete" {
		t.Fatalf("ops %s", ops(cs))
	}
	if cs[0].Silent || !strings.HasPrefix(cs[0].Text, "⚡ Schedule changed: power off 17:00–22:00\n\n📍") {
		t.Fatalf("notification: silent=%v %q", cs[0].Silent, cs[0].Text)
	}
	if cs[1].Msg != 10 {
		t.Fatalf("deleted %d", cs[1].Msg)
	}
	if u := e.user(); u.LiveMsgID != cs[0].Msg || u.LiveMsgSentAt.IsZero() {
		t.Fatalf("user %+v", u)
	}
}

func TestSyncNotifyZeroChangeHasGenericLine(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	_ = e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{}))
	if cs := e.send.take(); !strings.HasPrefix(cs[0].Text, "⚡ Schedule updated\n\n") {
		t.Fatalf("%q", cs[0].Text)
	}
}

func TestSyncNotifyDeleteFailsFallsBackToStub(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	e.send.deleteErr = func(int) error { return ErrCantDelete }
	_ = e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{}))
	cs := e.send.take()
	if ops(cs) != "send,delete,edit" || cs[2].Msg != 10 || cs[2].Text != render.StaleStub(i18n.EN) || cs[2].KB != nil {
		t.Fatalf("stub fallback: %v", cs)
	}
}

func TestSyncNotifyMutedOrWizardEditsInstead(t *testing.T) {
	e := newEnv(t)
	e.putUser(func(u *store.User) { u.Notify = false })
	_ = e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{}))
	cs := e.send.take()
	if ops(cs) != "edit" || len(cs[0].KB) != 1 || !strings.HasPrefix(cs[0].KB[0][2].Text, "🔕") {
		t.Fatalf("muted: %v", cs)
	}
	e.putUser(func(u *store.User) { u.Wizard = &store.WizardState{Step: store.StepCity} })
	_ = e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{}))
	if cs := e.send.take(); ops(cs) != "edit" {
		t.Fatalf("wizard in progress: %v", cs)
	}
}

// Regression: an abandoned wizard (📍 pressed, never finished) used to turn
// every later change into a silent edit forever.
func TestSyncAbandonedWizardStillNotifies(t *testing.T) {
	e := newEnv(t)
	e.putUser(func(u *store.User) {
		u.Wizard = &store.WizardState{Step: store.StepCity, StartedAt: e.now.Add(-WizardIdle - time.Minute)}
	})
	_ = e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{}))
	if cs := e.send.take(); ops(cs) != "send,delete" || cs[0].Silent {
		t.Fatalf("abandoned wizard: %v", cs)
	}
	e.putUser(func(u *store.User) {
		u.Wizard = &store.WizardState{Step: store.StepCity, StartedAt: e.now.Add(-time.Minute)}
	})
	_ = e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{}))
	if cs := e.send.take(); ops(cs) != "edit" {
		t.Fatalf("recent wizard: %v", cs)
	}
}

// Regression: /start for a configured user cleared the wizard only in a local
// copy, so the persisted wizard kept swallowing text and muting changes.
func TestStartClearsPersistedWizard(t *testing.T) {
	e := newEnv(t)
	e.putUser(func(u *store.User) {
		u.Wizard = &store.WizardState{Step: store.StepStreet, City: "x", StartedAt: e.now}
	})
	e.text("/start")
	e.send.take()
	if u := e.user(); u.Wizard != nil {
		t.Fatalf("wizard survived /start: %+v", u.Wizard)
	}
	_ = e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{}))
	if cs := e.send.take(); ops(cs) != "send,delete" || cs[0].Silent {
		t.Fatalf("notify after /start: %v", cs)
	}
}

// Regression: a blocked user who writes again was unblocked with Notify still
// forced off by the 403 handling, i.e. silently muted.
func TestUnblockByTextRestoresNotify(t *testing.T) {
	e := newEnv(t)
	e.putUser(func(u *store.User) { u.Blocked, u.Notify, u.LiveMsgID = true, false, 0 })
	e.text("привіт")
	cs := e.send.take()
	if ops(cs) != "send" {
		t.Fatalf("text after block: %v", cs)
	}
	if u := e.user(); u.Blocked || !u.Notify {
		t.Fatalf("user after unblock: %+v", u)
	}
}

func TestSyncEditNotModifiedIsSuccess(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	e.send.editErr = func(int) error { return ErrNotModified }
	if err := e.b.Sync(context.Background(), chat, nil); err != nil {
		t.Fatal(err)
	}
	cs := e.send.take()
	if ops(cs) != "edit" {
		t.Fatalf("ops %s", ops(cs))
	}
	if u := e.user(); u.LiveText != cs[0].Text || u.LiveMsgID != 10 {
		t.Fatalf("user %+v", u)
	}
}

func TestSyncEditGoneResendsSilently(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	e.send.editErr = func(int) error { return ErrMessageGone }
	if err := e.b.Sync(context.Background(), chat, nil); err != nil {
		t.Fatal(err)
	}
	cs := e.send.take()
	if ops(cs) != "edit,send" || !cs[1].Silent {
		t.Fatalf("resend: %v", cs)
	}
	if u := e.user(); u.LiveMsgID != cs[1].Msg {
		t.Fatalf("user %+v", u)
	}
}

func TestSyncBlockedStopsUntilStart(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	e.send.sendErr = func() error { return ErrBotBlocked }
	if err := e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{})); err != nil {
		t.Fatal(err)
	}
	u := e.user()
	if !u.Blocked || u.Notify || u.LiveMsgID != 0 {
		t.Fatalf("blocked user: %+v", u)
	}
	e.send.take()
	e.send.sendErr = nil
	_ = e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{}))
	if cs := e.send.take(); len(cs) != 0 {
		t.Fatalf("blocked user got %v", cs)
	}
	e.text("/start")
	cs := e.send.take()
	if ops(cs) != "send" || !cs[0].Silent {
		t.Fatalf("/start after block: %v", cs)
	}
	if u := e.user(); u.Blocked || !u.Notify || u.LiveMsgID != cs[0].Msg {
		t.Fatalf("unblocked user: %+v", u)
	}
}

func TestSyncEditBlocked(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	e.send.editErr = func(int) error { return fmt.Errorf("%w: x", ErrBotBlocked) }
	_ = e.b.Sync(context.Background(), chat, nil)
	if u := e.user(); !u.Blocked || u.Notify {
		t.Fatalf("user %+v", u)
	}
}

func TestSyncDoesNotResurrectStoppedUser(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	e.text("/stop")
	e.send.take()
	if err := e.b.Sync(context.Background(), chat, notifyFn(schedule.Change{})); err != nil {
		t.Fatal(err)
	}
	if cs := e.send.take(); len(cs) != 0 {
		t.Fatalf("stopped user got %v", cs)
	}
	if _, ok, _ := e.st.Get(chat); ok {
		t.Fatal("user resurrected")
	}
}

func TestStaleFooterOnRerender(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	_ = e.b.Rerender(context.Background(), chat)
	e.send.take()
	snap, _ := e.sched.Current()
	e.sched.set(snap, true)
	_ = e.b.Rerender(context.Background(), chat)
	if cs := e.send.take(); ops(cs) != "edit" || !strings.Contains(cs[0].Text, render.StaleFooter(i18n.EN)) {
		t.Fatalf("stale: %v", cs)
	}
}

func TestScheduleCommandRepostsAndDeletesOld(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	e.text("/schedule")
	cs := e.send.take()
	if ops(cs) != "send,delete" || cs[1].Msg != 10 {
		t.Fatalf("/schedule: %v", cs)
	}
	e.text("що там?") // free text outside wizard behaves like /schedule
	if cs := e.send.take(); ops(cs) != "send,delete" || cs[1].Msg != cs[0].Msg-1 {
		t.Fatalf("free text: %v", cs)
	}
}

func TestCallbacks(t *testing.T) {
	e := newEnv(t)
	e.putUser(nil)
	e.press(cbRefresh)
	cs := e.send.take()
	if ops(cs) != "edit,answer" || cs[1].Text != "Refreshed" {
		t.Fatalf("refresh: %v", cs)
	}
	e.press(cbRefresh) // nothing changed: no edit, still a toast
	if cs := e.send.take(); ops(cs) != "answer" {
		t.Fatalf("refresh no-op: %v", cs)
	}
	e.press(cbNotify) // toggle off: forced edit (keyboard changes)
	cs = e.send.take()
	if ops(cs) != "edit,answer" || !strings.HasPrefix(cs[0].KB[0][2].Text, "🔕") || e.user().Notify {
		t.Fatalf("toggle: %v", cs)
	}
	e.press(cbAddress)
	cs = e.send.take()
	if ops(cs) != "answer,send" || cs[1].Text != enT.AskCity {
		t.Fatalf("address: %v", cs)
	}
	e.text("/stop")
	e.send.take()
	e.press(cbRefresh)
	if cs := e.send.take(); ops(cs) != "answer" || !strings.Contains(cs[0].Text, "/start") {
		t.Fatalf("unknown user: %v", cs)
	}
}

// --- telegram adapter ---

func TestClassify(t *testing.T) {
	bad := func(d string) error { return fmt.Errorf("%w, %s", tg.ErrorBadRequest, d) }
	cases := []struct {
		err  error
		want error
	}{
		{bad("Bad Request: message is not modified: specified new message content and reply markup are exactly the same"), ErrNotModified},
		{bad("Bad Request: message to edit not found"), ErrMessageGone},
		{bad("Bad Request: message to delete not found"), ErrMessageGone},
		{bad("Bad Request: message can't be deleted for everyone"), ErrCantDelete},
		{fmt.Errorf("%w, %s", tg.ErrorForbidden, "Forbidden: bot was blocked by the user"), ErrBotBlocked},
		{bad("Bad Request: chat not found"), ErrBotBlocked},
	}
	for _, c := range cases {
		if got := classify(c.err); !errors.Is(got, c.want) {
			t.Errorf("classify(%v) = %v, want %v", c.err, got, c.want)
		}
	}
	other := bad("Bad Request: can't parse entities")
	if got := classify(other); got != other {
		t.Errorf("unrelated error changed: %v", got)
	}
	if classify(nil) != nil {
		t.Error("nil")
	}
}

func TestSenderRetriesAfter429(t *testing.T) {
	var slept []time.Duration
	sleep := func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	lim := newLimiter(time.Second / MaxPerSecond)
	lim.sleep = sleep
	s := &TelegramSender{log: slog.New(slog.DiscardHandler), limiter: lim, sleep: sleep}
	n := 0
	err := s.call(context.Background(), "sendMessage", func() error {
		n++
		if n < 3 {
			return &tg.TooManyRequestsError{Message: "too many requests", RetryAfter: 7}
		}
		return nil
	})
	if err != nil || n != 3 {
		t.Fatalf("err=%v n=%d", err, n)
	}
	var retry int
	for _, d := range slept {
		if d == 7*time.Second {
			retry++
		}
	}
	if retry != 2 {
		t.Fatalf("slept %v", slept)
	}
	// Persistent 429 gives up after max429Retries.
	n = 0
	err = s.call(context.Background(), "sendMessage", func() error {
		n++
		return &tg.TooManyRequestsError{Message: "too many requests", RetryAfter: 1}
	})
	if err == nil || n != max429Retries+1 {
		t.Fatalf("persistent 429: err=%v n=%d", err, n)
	}
}

func TestLimiterSpacing(t *testing.T) {
	now := testNow
	var waits []time.Duration
	l := newLimiter(40 * time.Millisecond)
	l.now = func() time.Time { return now }
	l.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	for i := 0; i < 3; i++ {
		_ = l.wait(context.Background())
	}
	if !slices.Equal(waits, []time.Duration{40 * time.Millisecond, 80 * time.Millisecond}) {
		t.Fatalf("waits %v", waits)
	}
	now = now.Add(time.Second) // idle: no wait
	waits = nil
	_ = l.wait(context.Background())
	if len(waits) != 0 {
		t.Fatalf("idle waits %v", waits)
	}
}

func TestChatLocksSerialise(t *testing.T) {
	var l chatLocks
	unlock := l.lock(1)
	got, done := make(chan struct{}), make(chan struct{})
	go func() {
		release := l.lock(1)
		close(got)
		release()
		close(done)
	}()
	select {
	case <-got:
		t.Fatal("second lock acquired while held")
	case <-time.After(20 * time.Millisecond):
	}
	l.lock(2)() // other chats are independent
	unlock()
	<-done
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.m) != 0 {
		t.Fatalf("locks leaked: %d", len(l.m))
	}
}
