package bot

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"lightbot/internal/i18n"
	"lightbot/internal/render"
	"lightbot/internal/schedule"
	"lightbot/internal/store"
)

// Live message manager: implements the "single live message, replace on real
// change, silent edit otherwise" rules. All *Locked methods assume the chat
// lock is held by the caller.

// Schedules provides the current schedule snapshot (implemented by the
// watcher). ok=false means no data has ever been loaded.
type Schedules interface {
	Current() (snap schedule.Snapshot, stale bool)
}

// SyncFunc is called by Sync under the chat lock with the freshly loaded user.
// It may mutate u (Groups, Outage) and returns whether the change is a real
// schedule change worth a new, notifying message, and its summary.
type SyncFunc func(u *store.User, now time.Time) (notify bool, change schedule.Change)

// DaysShown is the number of days rendered in the live message.
const DaysShown = 2

// Callback data of the live message keyboard.
const (
	cbRefresh = "r"
	cbAddress = "a"
	cbNotify  = "n"
)

// liveKeyboard is the live message keyboard in the user's language.
func (b *Bot) liveKeyboard(u store.User) Keyboard {
	t := i18n.T(userLang(u))
	bell := t.BtnAlertsOn
	if !u.Notify {
		bell = t.BtnAlertsOff
	}
	return Keyboard{{
		{Text: t.BtnRefresh, Data: cbRefresh},
		{Text: b.addressButton(t), Data: cbAddress},
		{Text: bell, Data: cbNotify},
	}}
}

// chatLocks serialises all Telegram operations per chat.
type chatLocks struct {
	mu sync.Mutex
	m  map[int64]*chatLock
}

type chatLock struct {
	mu   sync.Mutex
	refs int
}

func (c *chatLocks) lock(chatID int64) func() {
	c.mu.Lock()
	if c.m == nil {
		c.m = make(map[int64]*chatLock)
	}
	l := c.m[chatID]
	if l == nil {
		l = &chatLock{}
		c.m[chatID] = l
	}
	l.refs++
	c.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		c.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(c.m, chatID)
		}
		c.mu.Unlock()
	}
}

// view builds the live message view for a user from the current snapshot,
// in the user's stored language.
func (b *Bot) view(u store.User, now time.Time) render.View {
	snap, stale := b.sched.Current()
	return render.View{
		Address:   u.Address,
		Groups:    u.Groups,
		Days:      snap.Days(u.Groups, now, DaysShown),
		Current:   u.Outage,
		UpdatedAt: snap.UpdatedAt,
		Now:       now,
		Stale:     stale,
		Notice:    snap.Notice,
		Lang:      userLang(u),
	}
}

// active reports whether the chat should receive live messages.
func active(u store.User) bool { return !u.Blocked && len(u.Groups) > 0 }

// Sync is the watcher entry point: under the chat lock it loads the user,
// lets fn decide (and mutate groups/outage), then either replaces the live
// message with a notifying one (real change, notifications on, no recent
// wizard in progress) or silently edits it in place. Unknown, blocked or not yet
// configured users are skipped.
func (b *Bot) Sync(ctx context.Context, chatID int64, fn SyncFunc) error {
	defer b.locks.lock(chatID)()
	u, ok, err := b.store.Get(chatID)
	if err != nil || !ok || !active(u) {
		return err
	}
	now := b.now()
	notify, change := false, schedule.Change{}
	if fn != nil {
		notify, change = fn(&u, now)
	}
	if !active(u) {
		return nil
	}
	if notify && u.Notify && !wizardActive(u, now) {
		return b.notifyLiveLocked(ctx, &u, now, change)
	}
	return b.editLiveLocked(ctx, &u, now, false)
}

// WizardIdle bounds how long an unfinished address wizard holds back change
// notifications; an abandoned wizard must not mute a user forever.
const WizardIdle = time.Hour

// wizardActive reports whether an address wizard is in progress recently
// enough to defer notifications (zero StartedAt counts as in progress).
func wizardActive(u store.User, now time.Time) bool {
	w := u.Wizard
	return w != nil && (w.StartedAt.IsZero() || now.Sub(w.StartedAt) < WizardIdle)
}

// Rerender silently re-renders the live message (time passing, stale footer).
func (b *Bot) Rerender(ctx context.Context, chatID int64) error { return b.Sync(ctx, chatID, nil) }

// notifyLiveLocked sends a new, notifying live message whose first line is
// the one-line change summary, and retires the previous one.
func (b *Bot) notifyLiveLocked(ctx context.Context, u *store.User, now time.Time, change schedule.Change) error {
	v := b.view(*u, now)
	line := render.ChangeLine(v.Lang, change, now)
	if line == "" {
		line = i18n.T(v.Lang).ScheduleUpdated
	}
	return b.postLiveLocked(ctx, u, v, line+"\n\n"+render.Live(v), false)
}

// postLiveLocked sends text as the new live message (rule 2: send first, then
// delete the previous one, stub-editing it if deletion fails).
func (b *Bot) postLiveLocked(ctx context.Context, u *store.User, v render.View, text string, silent bool) error {
	id, err := b.send.Send(ctx, u.ChatID, text, b.liveKeyboard(*u), silent)
	if errors.Is(err, ErrBotBlocked) {
		return b.markBlockedLocked(u)
	}
	if err != nil {
		return fmt.Errorf("bot: send live message: %w", err)
	}
	if old := u.LiveMsgID; old != 0 && old != id {
		b.retireLocked(ctx, u.ChatID, old, v.Lang)
	}
	return b.saveLiveLocked(u, v, id, text, true)
}

// retireLocked deletes an old live message, falling back to a stub edit.
func (b *Bot) retireLocked(ctx context.Context, chatID int64, msgID int, l i18n.Lang) {
	err := b.send.Delete(ctx, chatID, msgID)
	if err == nil || errors.Is(err, ErrMessageGone) || errors.Is(err, ErrBotBlocked) {
		return
	}
	b.log.Debug("delete old live message failed, editing to stub", "chat", chatID, "msg", msgID, "err", err)
	if err := b.send.Edit(ctx, chatID, msgID, render.StaleStub(l), nil); err != nil &&
		!errors.Is(err, ErrNotModified) && !errors.Is(err, ErrMessageGone) {
		b.log.Warn("stub edit of old live message failed", "chat", chatID, "msg", msgID, "err", err)
	}
}

// editLiveLocked silently updates the live message in place. It edits only
// when the text differs from LiveText (or force), treats "not modified" as
// success, and resends silently when the message is gone. Without a live
// message it sends one silently.
func (b *Bot) editLiveLocked(ctx context.Context, u *store.User, now time.Time, force bool) error {
	v := b.view(*u, now)
	text := render.Live(v)
	if u.LiveMsgID == 0 {
		return b.postLiveLocked(ctx, u, v, text, true)
	}
	if text == u.LiveText && !force {
		return b.saveLiveLocked(u, v, u.LiveMsgID, text, false)
	}
	err := b.send.Edit(ctx, u.ChatID, u.LiveMsgID, text, b.liveKeyboard(*u))
	switch {
	case err == nil || errors.Is(err, ErrNotModified):
		return b.saveLiveLocked(u, v, u.LiveMsgID, text, false)
	case errors.Is(err, ErrMessageGone):
		u.LiveMsgID = 0 // nothing to retire
		return b.postLiveLocked(ctx, u, v, text, true)
	case errors.Is(err, ErrBotBlocked):
		return b.markBlockedLocked(u)
	}
	return fmt.Errorf("bot: edit live message: %w", err)
}

// saveLiveLocked persists the live message state together with the
// fingerprint of what is now shown, plus groups/outage the caller may have
// changed. A concurrently deleted user (/stop) is not resurrected.
func (b *Bot) saveLiveLocked(u *store.User, v render.View, msgID int, text string, sent bool) error {
	fp := schedule.Fingerprint(v.Days, v.Now)
	saved, err := b.store.Update(u.ChatID, func(s *store.User) error {
		s.Groups = u.Groups
		s.Outage = u.Outage
		s.LiveMsgID = msgID
		s.LiveText = text
		if sent {
			s.LiveMsgSentAt = v.Now
		}
		s.Fingerprint = fp
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err == nil {
		*u = saved
	}
	return err
}

// markBlockedLocked handles 403: notifications off, live message dropped,
// nothing is sent until the next /start.
func (b *Bot) markBlockedLocked(u *store.User) error {
	b.log.Info("bot blocked by user", "chat", u.ChatID)
	saved, err := b.store.Update(u.ChatID, func(s *store.User) error {
		s.Blocked = true
		s.Notify = false
		s.LiveMsgID = 0
		s.LiveText = ""
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err == nil {
		*u = saved
	}
	return err
}
