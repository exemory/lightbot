package bot

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"lightbot/internal/schedule"
	"lightbot/internal/store"
)

// call is one recorded Sender call.
type call struct {
	Op     string // send, edit, delete, answer
	Chat   int64
	Msg    int
	Text   string
	KB     Keyboard
	Silent bool
}

// fakeSender records calls; errors can be injected per op.
type fakeSender struct {
	mu        sync.Mutex
	calls     []call
	nextID    int
	sendErr   func() error
	editErr   func(msgID int) error
	deleteErr func(msgID int) error
}

func newFakeSender() *fakeSender { return &fakeSender{nextID: 100} }

func (f *fakeSender) Send(_ context.Context, chat int64, text string, kb Keyboard, silent bool) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		if err := f.sendErr(); err != nil {
			f.calls = append(f.calls, call{Op: "send-failed", Chat: chat, Text: text})
			return 0, err
		}
	}
	f.nextID++
	f.calls = append(f.calls, call{Op: "send", Chat: chat, Msg: f.nextID, Text: text, KB: kb, Silent: silent})
	return f.nextID, nil
}

func (f *fakeSender) Edit(_ context.Context, chat int64, msg int, text string, kb Keyboard) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{Op: "edit", Chat: chat, Msg: msg, Text: text, KB: kb})
	if f.editErr != nil {
		return f.editErr(msg)
	}
	return nil
}

func (f *fakeSender) Delete(_ context.Context, chat int64, msg int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{Op: "delete", Chat: chat, Msg: msg})
	if f.deleteErr != nil {
		return f.deleteErr(msg)
	}
	return nil
}

func (f *fakeSender) AnswerCallback(_ context.Context, id, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{Op: "answer", Text: text})
	return nil
}

// take returns and clears recorded calls.
func (f *fakeSender) take() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

func ops(cs []call) string {
	var s []string
	for _, c := range cs {
		s = append(s, c.Op)
	}
	return strings.Join(s, ",")
}

func last(t *testing.T, cs []call, op string) call {
	t.Helper()
	for i := len(cs) - 1; i >= 0; i-- {
		if cs[i].Op == op {
			return cs[i]
		}
	}
	t.Fatalf("no %q call in %s", op, ops(cs))
	return call{}
}

// fakeDir is an in-memory address directory.
type fakeDir struct {
	streets map[string][]string
	houses  map[string]map[string]schedule.House // key city+"|"+street
	err     error
	calls   int
}

func (d *fakeDir) Cities(context.Context) ([]string, error) {
	d.calls++
	if d.err != nil {
		return nil, d.err
	}
	var out []string
	for c := range d.streets {
		out = append(out, c)
	}
	return out, nil
}

func (d *fakeDir) Streets(_ context.Context, city string) ([]string, error) {
	d.calls++
	if d.err != nil {
		return nil, d.err
	}
	s, ok := d.streets[city]
	if !ok {
		return nil, fmt.Errorf("no city %q", city)
	}
	return s, nil
}

func (d *fakeDir) Houses(_ context.Context, city, street string) (map[string]schedule.House, error) {
	d.calls++
	if d.err != nil {
		return nil, d.err
	}
	return d.houses[city+"|"+street], nil
}

// fakeSched is a settable schedule source.
type fakeSched struct {
	mu    sync.Mutex
	snap  schedule.Snapshot
	stale bool
}

func (s *fakeSched) Current() (schedule.Snapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap, s.stale
}

func (s *fakeSched) set(snap schedule.Snapshot, stale bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snap, s.stale = snap, stale
}

// Test clock: Tue 15.12.2026 12:10 Kyiv.
var (
	testNow   = time.Date(2026, 12, 15, 12, 10, 0, 0, schedule.Kyiv)
	testToday = schedule.Midnight(testNow)
)

// slotsOff returns slots with [from,to) half-hour slots Off.
func slotsOff(ranges ...[2]int) [schedule.SlotsPerDay]schedule.State {
	var s [schedule.SlotsPerDay]schedule.State
	for _, r := range ranges {
		for i := r[0]; i < r[1]; i++ {
			s[i] = schedule.Off
		}
	}
	return s
}

func snapWith(g schedule.Group, days ...[schedule.SlotsPerDay]schedule.State) schedule.Snapshot {
	var ds []schedule.Day
	for i, s := range days {
		ds = append(ds, schedule.Day{Date: schedule.AddDays(testToday, i), Slots: s})
	}
	return schedule.Snapshot{
		Fact:      map[schedule.Group][]schedule.Day{g: ds},
		UpdatedAt: testNow.Add(-time.Hour),
		FetchedAt: testNow,
	}
}

type env struct {
	t     *testing.T
	b     *Bot
	st    *store.Store
	send  *fakeSender
	dir   *fakeDir
	sched *fakeSched
	now   time.Time
	code  string // Telegram language_code of the user's updates
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e := &env{t: t, st: st, send: newFakeSender(), dir: &fakeDir{}, sched: &fakeSched{}, now: testNow}
	e.sched.set(snapWith("GPV1.1", slotsOff([2]int{34, 44})), false)
	e.b = New(Config{Store: st, Sender: e.send, Directory: e.dir, Schedules: e.sched, Now: func() time.Time { return e.now }})
	n := 0
	e.b.nonce = func() string { n++; return fmt.Sprintf("n%d", n) }
	return e
}

const chat = int64(42)

func (e *env) text(s string) {
	e.b.HandleUpdate(context.Background(), &models.Update{Message: &models.Message{
		ID: 1, Chat: models.Chat{ID: chat, Type: models.ChatTypePrivate}, Text: s,
		From: &models.User{ID: chat, LanguageCode: e.code},
	}})
}

func (e *env) press(data string) {
	e.b.HandleUpdate(context.Background(), &models.Update{CallbackQuery: &models.CallbackQuery{
		ID: "cb", From: models.User{ID: chat, LanguageCode: e.code}, Data: data,
	}})
}

// pressOn presses a button on the bot message msgID.
func (e *env) pressOn(msgID int, data string) {
	e.b.HandleUpdate(context.Background(), &models.Update{CallbackQuery: &models.CallbackQuery{
		ID: "cb", From: models.User{ID: chat, LanguageCode: e.code}, Data: data,
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: msgID, Chat: models.Chat{ID: chat, Type: models.ChatTypePrivate}}},
	}})
}

func (e *env) user() store.User {
	e.t.Helper()
	u, ok, err := e.st.Get(chat)
	if err != nil || !ok {
		e.t.Fatalf("get user: ok=%v err=%v", ok, err)
	}
	return u
}

// putUser stores a configured user with a live message.
func (e *env) putUser(mut func(*store.User)) store.User {
	e.t.Helper()
	u := store.NewUser(chat, e.now)
	u.Groups = []schedule.Group{"GPV1.1"}
	u.Address = schedule.Address{City: "м. Біла Церква", Street: "вул. Чорних Запорожців", House: "18"}
	u.LiveMsgID = 10
	if mut != nil {
		mut(&u)
	}
	if err := e.st.Put(u); err != nil {
		e.t.Fatal(err)
	}
	return u
}
