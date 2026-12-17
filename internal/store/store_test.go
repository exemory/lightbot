package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"lightbot/internal/schedule"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "sub", "lightbot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestUserCRUD(t *testing.T) {
	s := openTemp(t)
	if _, ok, err := s.Get(1); err != nil || ok {
		t.Fatalf("empty get: %v %v", ok, err)
	}
	u := NewUser(-100123, time.Now())
	u.Address = schedule.Address{City: "м. Біла Церква", Street: "вул. Чорних Запорожців", House: "18"}
	u.Groups = []schedule.Group{"GPV1.1"}
	u.LiveMsgID = 42
	u.Wizard = &WizardState{Step: StepStreet, City: "м. Біла Церква", Candidates: []string{"a", "b"}, Nonce: "n1"}
	if err := s.Put(u); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get(-100123)
	if err != nil || !ok {
		t.Fatalf("get: %v %v", ok, err)
	}
	if got.Address != u.Address || len(got.Groups) != 1 || got.LiveMsgID != 42 || !got.Notify ||
		got.Wizard == nil || got.Wizard.Step != StepStreet || len(got.Wizard.Candidates) != 2 {
		t.Fatalf("round trip: %+v", got)
	}
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatal("timestamps not set")
	}
	if err := s.Delete(-100123); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get(-100123); ok {
		t.Fatal("not deleted")
	}
	if err := s.Delete(999); err != nil {
		t.Fatalf("delete absent: %v", err)
	}
}

func TestUpdateAndUpsert(t *testing.T) {
	s := openTemp(t)
	if _, err := s.Update(7, func(*User) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	u, err := s.Upsert(7, func(u *User) error { u.LiveText = "hi"; return nil })
	if err != nil || !u.Notify || u.LiveText != "hi" || u.ChatID != 7 {
		t.Fatalf("upsert: %+v %v", u, err)
	}
	boom := errors.New("boom")
	if _, err := s.Update(7, func(u *User) error { u.LiveText = "lost"; return boom }); !errors.Is(err, boom) {
		t.Fatalf("fn error: %v", err)
	}
	got, _, _ := s.Get(7)
	if got.LiveText != "hi" {
		t.Fatalf("failed update must not write: %q", got.LiveText)
	}
	u, err = s.Update(7, func(u *User) error { u.ChatID = 999; u.Notify = false; return nil })
	if err != nil || u.ChatID != 7 || u.Notify {
		t.Fatalf("update: %+v %v", u, err)
	}
}

func TestUpdateConcurrent(t *testing.T) {
	s := openTemp(t)
	if _, err := s.Upsert(1, func(*User) error { return nil }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Update(1, func(u *User) error { u.LiveMsgID++; return nil }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	u, _, _ := s.Get(1)
	if u.LiveMsgID != 50 {
		t.Fatalf("lost updates: %d", u.LiveMsgID)
	}
}

func TestForEachAllowsWrites(t *testing.T) {
	s := openTemp(t)
	for _, id := range []int64{1, 2, 3} {
		if err := s.Put(NewUser(id, time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	seen := 0
	err := s.ForEach(func(u User) error {
		seen++
		_, err := s.Update(u.ChatID, func(u *User) error { u.Fingerprint = "x"; return nil })
		return err
	})
	if err != nil || seen != 3 {
		t.Fatalf("foreach: %d %v", seen, err)
	}
	stop := errors.New("stop")
	n := 0
	if err := s.ForEach(func(User) error { n++; return stop }); !errors.Is(err, stop) || n != 1 {
		t.Fatalf("stop: %d %v", n, err)
	}
}

func TestSnapshotCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.LoadSnapshot(); err != nil || ok {
		t.Fatalf("empty: %v %v", ok, err)
	}
	date := time.Date(2026, 12, 15, 0, 0, 0, 0, schedule.Kyiv)
	var slots [schedule.SlotsPerDay]schedule.State
	slots[12], slots[13] = schedule.Off, schedule.Maybe
	var week [7][schedule.SlotsPerDay]schedule.State
	week[6][47] = schedule.Maybe
	snap := schedule.Snapshot{
		Fact:      map[schedule.Group][]schedule.Day{"GPV1.1": {{Date: date, Slots: slots}}},
		Preset:    map[schedule.Group][7][schedule.SlotsPerDay]schedule.State{"GPV1.1": week},
		UpdatedAt: time.Date(2026, 12, 15, 16, 6, 0, 0, schedule.Kyiv),
		FetchedAt: time.Now(),
		Notice:    "Рядок 1\nРядок <2>",
	}
	if err := s.SaveSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	// Survives reopen.
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, ok, err := s.LoadSnapshot()
	if err != nil || !ok {
		t.Fatalf("load: %v %v", ok, err)
	}
	d := got.Fact["GPV1.1"][0]
	if d.Date.Location() != schedule.Kyiv || !d.Date.Equal(date) || d.Slots != slots {
		t.Fatalf("fact day: %+v", d)
	}
	if got.Preset["GPV1.1"] != week || !got.UpdatedAt.Equal(snap.UpdatedAt) {
		t.Fatalf("preset/updated mismatch")
	}
	if got.Notice != snap.Notice {
		t.Fatalf("notice = %q, want %q", got.Notice, snap.Notice)
	}
	// Days() works on the loaded snapshot exactly as on the original.
	a := snap.Days([]schedule.Group{"GPV1.1"}, date, 2)
	b := got.Days([]schedule.Group{"GPV1.1"}, date, 2)
	if schedule.Fingerprint(a, date) != schedule.Fingerprint(b, date) {
		t.Fatal("fingerprint differs after round trip")
	}
}

func TestOpenLockedTimesOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if testing.Short() {
		t.Skip("waits for lock timeout")
	}
	if _, err := Open(path); err == nil {
		t.Fatal("second open of a locked db must fail")
	}
}

// Records written before the language feature (no Lang/LangManual keys) still
// load, with an empty language; new fields round-trip and are omitted when
// unset.
func TestUserLangBackwardCompatible(t *testing.T) {
	s := openTemp(t)
	old := `{"ChatID":5,"Address":{"City":"м. Обухів","Street":"","House":""},"Groups":["GPV2.1"],"LiveMsgID":9,` +
		`"LiveMsgSentAt":"2026-12-01T10:00:00+02:00","LiveText":"x","Fingerprint":"fp","Outage":{},"Notify":true,` +
		`"Blocked":false,"Wizard":null,"CreatedAt":"2026-12-01T10:00:00+02:00","UpdatedAt":"2026-12-01T10:00:00+02:00"}`
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketUsers).Put(userKey(5), []byte(old)) }); err != nil {
		t.Fatal(err)
	}
	u, ok, err := s.Get(5)
	if err != nil || !ok || u.Lang != "" || u.LangManual || u.LiveMsgID != 9 || !u.Notify || u.Groups[0] != "GPV2.1" {
		t.Fatalf("legacy record: ok=%v err=%v %+v", ok, err, u)
	}
	u, err = s.Update(5, func(u *User) error { u.Lang, u.LangManual = "uk", true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(5); got.Lang != "uk" || !got.LangManual {
		t.Fatalf("round trip: %+v", got)
	}
	b, _ := json.Marshal(NewUser(1, time.Now()))
	if strings.Contains(string(b), "Lang") {
		t.Fatalf("unset language fields must be omitted: %s", b)
	}
}
