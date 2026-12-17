package bot

import (
	"context"
	"errors"
	"strings"

	"lightbot/internal/i18n"
	"lightbot/internal/render"
	"lightbot/internal/store"
)

// UI language handling. Every handler runs with the chat's language in its
// context (set by HandleUpdate after auto-detection); the live message is
// always rendered from the stored User.Lang, because the watcher pushes
// updates without any incoming message.

// cbLangPrefix is the callback data prefix of the language picker buttons:
// "lang:<code>".
const cbLangPrefix = "lang:"

type langKey struct{}

// reqLang is the language of the update being handled: lang is what texts
// are rendered in; detected is the language derived from a non-empty
// Telegram language_code ("" when the update had none), stored for users
// created while handling the update.
type reqLang struct {
	lang     i18n.Lang
	detected i18n.Lang
}

func withLang(ctx context.Context, rl reqLang) context.Context {
	return context.WithValue(ctx, langKey{}, rl)
}

func langOf(ctx context.Context) reqLang {
	rl, _ := ctx.Value(langKey{}).(reqLang)
	if rl.lang == "" {
		rl.lang = i18n.Default
	}
	return rl
}

// ctxLang is the language of texts written while handling the current update.
func ctxLang(ctx context.Context) i18n.Lang { return langOf(ctx).lang }

// tr is the catalog of the current update's language.
func tr(ctx context.Context) *i18n.Catalog { return i18n.T(ctxLang(ctx)) }

// userLang is the language a user's live message is rendered in.
func userLang(u store.User) i18n.Lang { return i18n.Normalize(u.Lang) }

// detectLang applies the auto-detection rules for a user-originated update
// and returns ctx carrying the chat's language:
//   - a user without a stored language gets the one from language_code;
//   - /start re-detects unless the language was chosen manually;
//   - a manual choice is never overwritten, and an empty language_code never
//     changes a stored language.
//
// Unknown chats are not created here: the detected language is applied by
// upsert when a handler creates the user.
func (b *Bot) detectLang(ctx context.Context, chatID int64, code string, start bool) context.Context {
	rl := reqLang{lang: i18n.Parse(code)}
	if strings.TrimSpace(code) != "" {
		rl.detected = rl.lang
	}
	u, ok, err := b.store.Get(chatID)
	if err != nil {
		b.log.Warn("load user for language detection", "chat", chatID, "err", err)
		return withLang(ctx, rl)
	}
	if !ok {
		return withLang(ctx, rl)
	}
	want := u.Lang
	if rl.detected != "" && !u.LangManual && (u.Lang == "" || start) {
		want = string(rl.detected)
	}
	if want != u.Lang {
		saved, err := b.store.Update(chatID, func(s *store.User) error {
			if !s.LangManual {
				s.Lang = want
			}
			return nil
		})
		switch {
		case err == nil:
			u = saved
		case !errors.Is(err, store.ErrNotFound):
			b.log.Warn("save detected language", "chat", chatID, "err", err)
		}
	}
	rl.lang = userLang(u)
	return withLang(ctx, rl)
}

// upsert is store.Upsert that also records the detected language on a user
// who has none yet (new users, users saved before languages existed).
func (b *Bot) upsert(ctx context.Context, chatID int64, fn func(*store.User) error) (store.User, error) {
	det := langOf(ctx).detected
	return b.store.Upsert(chatID, func(u *store.User) error {
		if u.Lang == "" && det != "" {
			u.Lang = string(det)
		}
		return fn(u)
	})
}

// languageKeyboard lists the languages by their native names, one per row.
func languageKeyboard() Keyboard {
	kb := make(Keyboard, 0, len(i18n.All))
	for _, l := range i18n.All {
		kb = append(kb, []Button{{Text: i18n.T(l).Name, Data: cbLangPrefix + string(l)}})
	}
	return kb
}

// cmdLanguage sends the language picker.
func (b *Bot) cmdLanguage(ctx context.Context, chatID int64) error {
	_, err := b.send.Send(ctx, chatID, tr(ctx).LanguagePrompt, languageKeyboard(), true)
	return b.blockedOK(chatID, err)
}

// languageCallback applies a language picked from the picker (msgID is the
// picker message, 0 if unknown): it saves the choice as manual, confirms
// with a toast in the new language and re-renders what the chat shows. With
// a live message the picker is removed and the live message silently edited
// (a language switch never notifies and the live message stays the last bot
// message); otherwise the picker becomes a short confirmation. An active
// wizard prompt is re-shown in place in the new language.
func (b *Bot) languageCallback(ctx context.Context, chatID int64, cbID string, msgID int, data string) error {
	code := strings.TrimPrefix(data, cbLangPrefix)
	if !i18n.Valid(code) {
		return b.send.AnswerCallback(ctx, cbID, "")
	}
	l := i18n.Lang(code)
	prev := ctxLang(ctx)
	u, err := b.upsert(ctx, chatID, func(u *store.User) error {
		u.Lang, u.LangManual = code, true
		return nil
	})
	if err != nil {
		return err
	}
	ctx = withLang(ctx, reqLang{lang: l})
	t := i18n.T(l)
	if err := b.send.AnswerCallback(ctx, cbID, t.LanguageSet); err != nil {
		b.log.Debug("answer callback", "err", err)
	}

	if len(u.Groups) > 0 {
		if msgID != 0 {
			b.removePicker(ctx, chatID, msgID, t.LanguageSet)
		}
		if err := b.editLiveLocked(ctx, &u, b.now(), l != prev); err != nil {
			return err
		}
	} else if msgID != 0 {
		err := b.send.Edit(ctx, chatID, msgID, t.LanguageSet, nil)
		if errors.Is(err, ErrBotBlocked) {
			return b.markBlockedLocked(&u)
		}
		if err != nil && !errors.Is(err, ErrNotModified) && !errors.Is(err, ErrMessageGone) {
			b.log.Warn("language confirmation failed", "chat", chatID, "err", err)
		}
	}
	if u.Wizard != nil && !u.Blocked {
		return b.reshowWizardLocked(ctx, &u)
	}
	return nil
}

// removePicker deletes the language picker, editing it to a confirmation
// without keyboard when it cannot be deleted.
func (b *Bot) removePicker(ctx context.Context, chatID int64, msgID int, confirm string) {
	err := b.send.Delete(ctx, chatID, msgID)
	if err == nil || errors.Is(err, ErrMessageGone) || errors.Is(err, ErrBotBlocked) {
		return
	}
	if err := b.send.Edit(ctx, chatID, msgID, confirm, nil); err != nil &&
		!errors.Is(err, ErrNotModified) && !errors.Is(err, ErrMessageGone) {
		b.log.Warn("language picker cleanup failed", "chat", chatID, "msg", msgID, "err", err)
	}
}

// reshowWizardLocked re-renders the current wizard prompt (in ctx's
// language) in place of the previous one. Candidate buttons of address steps
// are dropped: the user types the name again.
func (b *Bot) reshowWizardLocked(ctx context.Context, u *store.User) error {
	t := tr(ctx)
	w := *u.Wizard
	if b.dir == nil || w.Step == store.StepManualGroup {
		text := t.ChooseQueue
		if b.dir == nil {
			text = t.QueuePick
		}
		w.Step = store.StepManualGroup
		return b.offerLocked(ctx, u, w, text, groupStrings(), w.MsgID)
	}
	w.Nonce, w.Candidates = "", nil
	text := askText(t, w.Step)
	switch w.Step {
	case store.StepStreet:
		text = t.TownTitle(render.Escape(w.City)) + text
	case store.StepHouse:
		text = t.AddressTitle(render.Escape(w.City+", "+w.Street)) + text
	}
	return b.promptLocked(ctx, u, w, text, nil, w.MsgID)
}
