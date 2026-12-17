// Package bot is the Telegram layer: command handlers, the address wizard and
// the live schedule message manager. It depends on Telegram only through the
// Sender interface; HandleUpdate takes go-telegram/bot update models.
package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"lightbot/internal/i18n"
	"lightbot/internal/render"
	"lightbot/internal/schedule"
	"lightbot/internal/store"
)

// Directory is the address directory (implemented by *dtek.Client). It is
// optional: without it (mirror mode) /address and 📍 are a manual queue pick.
type Directory interface {
	Cities(ctx context.Context) ([]string, error)
	Streets(ctx context.Context, city string) ([]string, error)
	Houses(ctx context.Context, city, street string) (map[string]schedule.House, error)
}

// Config holds the Bot dependencies.
type Config struct {
	Store     *store.Store
	Sender    Sender
	Directory Directory // optional; must be a nil interface (not a typed nil) when absent
	Schedules Schedules
	Log       *slog.Logger
	Now       func() time.Time // default time.Now
}

// Bot handles Telegram updates and owns the live messages.
type Bot struct {
	store *store.Store
	send  Sender
	dir   Directory
	sched Schedules
	log   *slog.Logger
	now   func() time.Time
	locks chatLocks
	nonce func() string
}

// New creates a Bot.
func New(c Config) *Bot {
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Bot{
		store: c.Store,
		send:  c.Sender,
		dir:   c.Directory,
		sched: c.Schedules,
		log:   c.Log.With("component", "bot"),
		now:   c.Now,
		nonce: randomNonce,
	}
}

// SetSender sets the sender (used when the Telegram client is created after
// the Bot because it needs the Bot's handler).
func (b *Bot) SetSender(s Sender) { b.send = s }

// Commands returns the command list registered via setMyCommands, with
// descriptions in language l.
func (b *Bot) Commands(l i18n.Lang) []models.BotCommand {
	t := i18n.T(l)
	address := t.CmdAddress
	if b.dir == nil {
		address = t.CmdQueue
	}
	return []models.BotCommand{
		{Command: "schedule", Description: t.CmdSchedule},
		{Command: "address", Description: address},
		{Command: "language", Description: t.CmdLanguage},
		{Command: "start", Description: t.CmdStart},
		{Command: "stop", Description: t.CmdStop},
		{Command: "help", Description: t.CmdHelp},
	}
}

// CommandSetter is the setMyCommands call (implemented by *tg.Bot).
type CommandSetter interface {
	SetMyCommands(ctx context.Context, params *tg.SetMyCommandsParams) (bool, error)
}

// RegisterCommands calls setMyCommands once without a language code
// (English, the fallback) and once per other UI language. Telegram picks the
// list by the app's language, not by the language chosen in the bot.
func (b *Bot) RegisterCommands(ctx context.Context, t CommandSetter) error {
	var errs []error
	for _, l := range i18n.All {
		p := &tg.SetMyCommandsParams{Commands: b.Commands(l)}
		if l != i18n.Default {
			p.LanguageCode = string(l)
		}
		if _, err := t.SetMyCommands(ctx, p); err != nil {
			errs = append(errs, fmt.Errorf("setMyCommands %q: %w", p.LanguageCode, err))
		}
	}
	return errors.Join(errs...)
}

// addressButton is the label of the live message's 📍 button.
func (b *Bot) addressButton(t *i18n.Catalog) string {
	if b.dir == nil {
		return t.BtnQueue
	}
	return t.BtnAddress
}

// Handler adapts HandleUpdate to the go-telegram/bot handler signature.
func (b *Bot) Handler(ctx context.Context, _ *tg.Bot, u *models.Update) { b.HandleUpdate(ctx, u) }

// HandleUpdate routes one update. Operations of one chat are serialised.
func (b *Bot) HandleUpdate(ctx context.Context, upd *models.Update) {
	switch {
	case upd.Message != nil:
		m := upd.Message
		if m.Text == "" {
			return
		}
		defer b.locks.lock(m.Chat.ID)()
		text := strings.TrimSpace(m.Text)
		code := ""
		if m.From != nil {
			code = m.From.LanguageCode
		}
		ctx = b.detectLang(ctx, m.Chat.ID, code, command(text) == "start")
		b.logErr(b.onText(ctx, m.Chat.ID, text), m.Chat.ID, "text")
	case upd.CallbackQuery != nil:
		cq := upd.CallbackQuery
		chatID, msgID := cq.From.ID, 0
		switch {
		case cq.Message.Message != nil:
			chatID, msgID = cq.Message.Message.Chat.ID, cq.Message.Message.ID
		case cq.Message.InaccessibleMessage != nil:
			chatID, msgID = cq.Message.InaccessibleMessage.Chat.ID, cq.Message.InaccessibleMessage.MessageID
		}
		defer b.locks.lock(chatID)()
		ctx = b.detectLang(ctx, chatID, cq.From.LanguageCode, false)
		b.logErr(b.onCallback(ctx, chatID, cq.ID, msgID, cq.Data), chatID, "callback")
	}
}

func (b *Bot) logErr(err error, chatID int64, what string) {
	if err != nil && !errors.Is(err, context.Canceled) {
		b.log.Error("handler failed", "what", what, "chat", chatID, "err", err)
	}
}

// command splits "/cmd@bot args" into "cmd" (lowercase); "" if not a command.
func command(text string) string {
	if !strings.HasPrefix(text, "/") {
		return ""
	}
	cmd := strings.Fields(text)[0][1:]
	if i := strings.IndexByte(cmd, '@'); i >= 0 {
		cmd = cmd[:i]
	}
	return strings.ToLower(cmd)
}

func (b *Bot) helpText(t *i18n.Catalog) string {
	if b.dir == nil {
		return t.HelpQueues
	}
	return t.HelpDirectory
}

func (b *Bot) onText(ctx context.Context, chatID int64, text string) error {
	switch command(text) {
	case "start":
		return b.cmdStart(ctx, chatID)
	case "address":
		return b.startWizard(ctx, chatID, 0)
	case "schedule":
		return b.cmdSchedule(ctx, chatID)
	case "stop":
		return b.cmdStop(ctx, chatID)
	case "language":
		return b.cmdLanguage(ctx, chatID)
	case "help":
		_, err := b.send.Send(ctx, chatID, b.helpText(tr(ctx)), nil, true)
		return b.blockedOK(chatID, err)
	case "":
	default:
		_, err := b.send.Send(ctx, chatID, tr(ctx).UnknownCommand, nil, true)
		return b.blockedOK(chatID, err)
	}
	u, ok, err := b.store.Get(chatID)
	if err != nil {
		return err
	}
	if ok && u.Wizard != nil {
		return b.wizardText(ctx, u, text)
	}
	// Non-command text outside a wizard: bring the live message to the bottom.
	return b.cmdSchedule(ctx, chatID)
}

func (b *Bot) cmdStart(ctx context.Context, chatID int64) error {
	u, err := b.upsert(ctx, chatID, func(u *store.User) error {
		unblock(u)
		if len(u.Groups) > 0 {
			u.Wizard = nil // persisted: an abandoned wizard must not keep eating text / muting changes
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(u.Groups) == 0 {
		_, err := b.send.Send(ctx, chatID, b.greeting(tr(ctx)), nil, true)
		if err := b.blockedOK(chatID, err); err != nil {
			return err
		}
		return b.startWizard(ctx, chatID, 0)
	}
	return b.repostLocked(ctx, &u)
}

func (b *Bot) cmdSchedule(ctx context.Context, chatID int64) error {
	u, ok, err := b.store.Get(chatID)
	if err != nil {
		return err
	}
	if !ok || len(u.Groups) == 0 {
		_, err := b.send.Send(ctx, chatID, tr(ctx).NotSetUp, nil, true)
		return b.blockedOK(chatID, err)
	}
	if u.Blocked {
		u, err = b.store.Update(chatID, func(u *store.User) error { unblock(u); return nil })
		if err != nil {
			return err
		}
	}
	if u.Wizard != nil {
		u, err = b.store.Update(chatID, func(u *store.User) error { u.Wizard = nil; return nil })
		if err != nil {
			return err
		}
	}
	return b.repostLocked(ctx, &u)
}

// repostLocked sends the live message anew at the bottom (deleting the old).
func (b *Bot) repostLocked(ctx context.Context, u *store.User) error {
	now := b.now()
	v := b.view(*u, now)
	return b.postLiveLocked(ctx, u, v, render.Live(v), true)
}

func (b *Bot) cmdStop(ctx context.Context, chatID int64) error {
	if err := b.store.Delete(chatID); err != nil {
		return err
	}
	_, err := b.send.Send(ctx, chatID, tr(ctx).Stopped, nil, true)
	if errors.Is(err, ErrBotBlocked) {
		return nil
	}
	return err
}

// unblock resumes a user who blocked the bot and is talking to it again:
// markBlockedLocked forced Notify=false only as part of "send nothing", so it
// is restored together with Blocked (otherwise changes stay silently muted).
func unblock(u *store.User) {
	if u.Blocked {
		u.Blocked = false
		u.Notify = true
	}
}

// blockedOK marks the user blocked on ErrBotBlocked and swallows it.
func (b *Bot) blockedOK(chatID int64, err error) error {
	if !errors.Is(err, ErrBotBlocked) {
		return err
	}
	u, ok, gerr := b.store.Get(chatID)
	if gerr != nil || !ok {
		return gerr
	}
	return b.markBlockedLocked(&u)
}

func (b *Bot) onCallback(ctx context.Context, chatID int64, id string, msgID int, data string) error {
	if strings.HasPrefix(data, cbWizardPrefix) {
		return b.wizardCallback(ctx, chatID, id, data)
	}
	if strings.HasPrefix(data, cbLangPrefix) {
		return b.languageCallback(ctx, chatID, id, msgID, data)
	}
	t := tr(ctx)
	u, ok, err := b.store.Get(chatID)
	if err != nil {
		return err
	}
	if !ok {
		return b.send.AnswerCallback(ctx, id, t.ToastStart)
	}
	switch data {
	case cbRefresh:
		if len(u.Groups) == 0 {
			return b.send.AnswerCallback(ctx, id, t.ToastSetupFirst)
		}
		if err := b.editLiveLocked(ctx, &u, b.now(), false); err != nil {
			_ = b.send.AnswerCallback(ctx, id, t.ToastRefreshFailed)
			return err
		}
		return b.send.AnswerCallback(ctx, id, t.ToastRefreshed)
	case cbAddress:
		if err := b.send.AnswerCallback(ctx, id, ""); err != nil {
			b.log.Debug("answer callback", "err", err)
		}
		return b.startWizard(ctx, chatID, 0)
	case cbNotify:
		u, err = b.store.Update(chatID, func(u *store.User) error { u.Notify = !u.Notify; return nil })
		if err != nil {
			return err
		}
		toast := t.ToastAlertsOn
		if !u.Notify {
			toast = t.ToastAlertsOff
		}
		if len(u.Groups) > 0 {
			if err := b.editLiveLocked(ctx, &u, b.now(), true); err != nil {
				b.log.Warn("re-render after notify toggle", "chat", chatID, "err", err)
			}
		}
		return b.send.AnswerCallback(ctx, id, toast)
	}
	return b.send.AnswerCallback(ctx, id, "")
}

func (b *Bot) greeting(t *i18n.Catalog) string {
	if b.dir == nil {
		return t.GreetQueues
	}
	return t.GreetDirectory
}
