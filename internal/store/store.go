// Package store persists users and the last good DTEK snapshot in bbolt.
// Values are JSON-encoded.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"

	"lightbot/internal/schedule"
)

var (
	bucketUsers = []byte("users")
	bucketCache = []byte("cache")
	keySnapshot = []byte("snapshot")
)

// ErrNotFound is returned by Update when the user does not exist.
var ErrNotFound = errors.New("store: user not found")

// WizardStep is the current step of the address wizard.
type WizardStep string

const (
	StepCity        WizardStep = "city"         // waiting for city text / city button
	StepStreet      WizardStep = "street"       // waiting for street text / street button
	StepHouse       WizardStep = "house"        // waiting for house number / house button
	StepManualGroup WizardStep = "manual_group" // DTEK unavailable: pick a queue manually
)

// WizardState is an in-progress address selection. Candidates are the
// options currently offered as inline buttons; callback data carries Nonce
// and an index into Candidates (Telegram limits callback data to 64 bytes).
type WizardState struct {
	Step       WizardStep
	City       string   // chosen city (after StepCity)
	Street     string   // chosen street (after StepStreet)
	Candidates []string // currently offered options (cities, streets, houses or groups)
	Nonce      string   // identifies the current candidate list; stale buttons are ignored
	MsgID      int      // message carrying the current wizard prompt/buttons, 0 if none
	StartedAt  time.Time
}

// User is one chat's persistent state.
type User struct {
	ChatID  int64
	Address schedule.Address
	Groups  []schedule.Group

	LiveMsgID     int
	LiveMsgSentAt time.Time
	LiveText      string // last rendered text (to skip no-op edits)

	Fingerprint string          // last notified schedule fingerprint (schedule.Fingerprint)
	Outage      schedule.Outage // last seen current outage at the address (for change detection)
	Notify      bool            // default true
	Blocked     bool            // user blocked the bot (403): send nothing until next /start

	Wizard *WizardState // in-progress address selection, nil when none

	// Lang is the UI language (i18n code); "" = not detected yet, rendered as
	// English. LangManual: chosen via /language, never auto-detected again.
	Lang       string `json:",omitempty"`
	LangManual bool   `json:",omitempty"`

	CreatedAt, UpdatedAt time.Time
}

// NewUser returns a user with defaults (Notify on).
func NewUser(chatID int64, now time.Time) User {
	return User{ChatID: chatID, Notify: true, CreatedAt: now, UpdatedAt: now}
}

// Store is a bbolt-backed store. Safe for concurrent use.
type Store struct {
	db  *bolt.DB
	now func() time.Time
}

// Open opens (creating if needed) the database file at path, creating parent
// directories and buckets.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("store: mkdir: %w", err)
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bucketUsers, bucketCache} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: init buckets: %w", err)
	}
	return &Store{db: db, now: time.Now}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func userKey(chatID int64) []byte { return []byte(strconv.FormatInt(chatID, 10)) }

// Get returns the user and whether it exists.
func (s *Store) Get(chatID int64) (User, bool, error) {
	var u User
	var found bool
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketUsers).Get(userKey(chatID))
		if v == nil {
			return nil
		}
		found = true
		return json.Unmarshal(v, &u) // decodes from v while the tx is open
	})
	if err != nil {
		return User{}, false, fmt.Errorf("store: get %d: %w", chatID, err)
	}
	return u, found, nil
}

// Put stores the user as is (UpdatedAt is set to now; CreatedAt if zero).
func (s *Store) Put(u User) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return s.putTx(tx, &u)
	})
}

func (s *Store) putTx(tx *bolt.Tx, u *User) error {
	now := s.now()
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.UpdatedAt = now
	b, err := json.Marshal(u)
	if err != nil {
		return fmt.Errorf("store: marshal user %d: %w", u.ChatID, err)
	}
	return tx.Bucket(bucketUsers).Put(userKey(u.ChatID), b)
}

// Delete removes the user (no error if absent).
func (s *Store) Delete(chatID int64) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketUsers).Delete(userKey(chatID))
	})
}

// ForEach calls fn for every user. Users are read in one read transaction and
// fn runs after it is closed, so fn may freely call Update/Put/Delete.
// Iteration stops at the first error from fn.
func (s *Store) ForEach(fn func(User) error) error {
	var users []User
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketUsers).ForEach(func(k, v []byte) error {
			var u User
			if err := json.Unmarshal(v, &u); err != nil {
				return fmt.Errorf("store: decode user %s: %w", k, err)
			}
			users = append(users, u)
			return nil
		})
	})
	if err != nil {
		return err
	}
	for _, u := range users {
		if err := fn(u); err != nil {
			return err
		}
	}
	return nil
}

// Update atomically loads an existing user, applies fn and saves the result.
// It returns ErrNotFound if the user does not exist (so a concurrent /stop is
// never undone). If fn returns an error nothing is written and the error is
// returned. The saved user is returned.
func (s *Store) Update(chatID int64, fn func(*User) error) (User, error) {
	return s.update(chatID, false, fn)
}

// Upsert is like Update but starts from NewUser when the user does not exist.
func (s *Store) Upsert(chatID int64, fn func(*User) error) (User, error) {
	return s.update(chatID, true, fn)
}

func (s *Store) update(chatID int64, create bool, fn func(*User) error) (User, error) {
	var u User
	err := s.db.Update(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketUsers).Get(userKey(chatID))
		switch {
		case v != nil:
			if err := json.Unmarshal(v, &u); err != nil {
				return fmt.Errorf("store: decode user %d: %w", chatID, err)
			}
		case create:
			u = NewUser(chatID, s.now())
		default:
			return ErrNotFound
		}
		if err := fn(&u); err != nil {
			return err
		}
		u.ChatID = chatID
		return s.putTx(tx, &u)
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}

// SaveSnapshot persists the last good snapshot.
func (s *Store) SaveSnapshot(snap schedule.Snapshot) error {
	b, err := json.Marshal(snap)
	if err != nil {
		return fmt.Errorf("store: marshal snapshot: %w", err)
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketCache).Put(keySnapshot, b)
	})
}

// LoadSnapshot returns the persisted snapshot and whether one exists.
// Times are converted back to Europe/Kyiv.
func (s *Store) LoadSnapshot() (schedule.Snapshot, bool, error) {
	var snap schedule.Snapshot
	var found bool
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketCache).Get(keySnapshot)
		if v == nil {
			return nil
		}
		found = true
		return json.Unmarshal(v, &snap)
	})
	if err != nil {
		return schedule.Snapshot{}, false, fmt.Errorf("store: load snapshot: %w", err)
	}
	if !found {
		return schedule.Snapshot{}, false, nil
	}
	for g, days := range snap.Fact {
		for i := range days {
			days[i].Date = days[i].Date.In(schedule.Kyiv)
		}
		snap.Fact[g] = days
	}
	snap.UpdatedAt = snap.UpdatedAt.In(schedule.Kyiv)
	snap.FetchedAt = snap.FetchedAt.In(schedule.Kyiv)
	return snap, true, nil
}
