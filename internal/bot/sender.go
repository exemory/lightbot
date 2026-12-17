package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// Button is one inline keyboard button.
type Button struct {
	Text string
	Data string // callback data, <= 64 bytes
}

// Keyboard is an inline keyboard (rows of buttons). nil/empty = no keyboard.
type Keyboard [][]Button

// Normalised Telegram errors returned by Sender implementations.
var (
	// ErrNotModified: the edit would not change the message (treat as success).
	ErrNotModified = errors.New("telegram: message is not modified")
	// ErrMessageGone: the message to edit/delete does not exist (user deleted it,
	// chat cleared) or can no longer be edited.
	ErrMessageGone = errors.New("telegram: message not found")
	// ErrCantDelete: the message exists but cannot be deleted (e.g. older than 48h).
	ErrCantDelete = errors.New("telegram: message can't be deleted")
	// ErrBotBlocked: the user blocked the bot or the chat is unavailable (403).
	ErrBotBlocked = errors.New("telegram: bot blocked by user")
)

// Sender is the small Telegram surface the bot needs. Implementations map
// API errors onto the Err* values above.
type Sender interface {
	// Send sends an HTML message and returns its message ID.
	Send(ctx context.Context, chatID int64, text string, kb Keyboard, silent bool) (int, error)
	// Edit replaces text and keyboard of a message (nil kb removes the keyboard).
	Edit(ctx context.Context, chatID int64, msgID int, text string, kb Keyboard) error
	// Delete deletes a message.
	Delete(ctx context.Context, chatID int64, msgID int) error
	// AnswerCallback answers a callback query with an optional toast.
	AnswerCallback(ctx context.Context, callbackID, text string) error
}

// TelegramSender adapts github.com/go-telegram/bot to Sender. It applies a
// global rate limit and honours retry_after on 429.
type TelegramSender struct {
	b       *tg.Bot
	log     *slog.Logger
	limiter *limiter
	sleep   func(ctx context.Context, d time.Duration) error
}

// MaxPerSecond is the global outgoing message rate limit.
const MaxPerSecond = 25

const max429Retries = 3

// NewTelegramSender wraps a go-telegram bot.
func NewTelegramSender(b *tg.Bot, log *slog.Logger) *TelegramSender {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &TelegramSender{
		b:       b,
		log:     log.With("component", "telegram"),
		limiter: newLimiter(time.Second / MaxPerSecond),
		sleep:   sleepCtx,
	}
}

func markup(kb Keyboard) *models.InlineKeyboardMarkup {
	rows := make([][]models.InlineKeyboardButton, 0, len(kb))
	for _, r := range kb {
		row := make([]models.InlineKeyboardButton, 0, len(r))
		for _, btn := range r {
			row = append(row, models.InlineKeyboardButton{Text: btn.Text, CallbackData: btn.Data})
		}
		rows = append(rows, row)
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

// Send implements Sender.
func (s *TelegramSender) Send(ctx context.Context, chatID int64, text string, kb Keyboard, silent bool) (int, error) {
	p := &tg.SendMessageParams{
		ChatID:              chatID,
		Text:                text,
		ParseMode:           models.ParseModeHTML,
		DisableNotification: silent,
		LinkPreviewOptions:  &models.LinkPreviewOptions{IsDisabled: tg.True()},
	}
	if len(kb) > 0 {
		p.ReplyMarkup = markup(kb)
	}
	var id int
	err := s.call(ctx, "sendMessage", func() error {
		m, err := s.b.SendMessage(ctx, p)
		if err == nil {
			id = m.ID
		}
		return err
	})
	return id, err
}

// Edit implements Sender. A nil keyboard is sent as an empty inline keyboard,
// which removes any existing buttons.
func (s *TelegramSender) Edit(ctx context.Context, chatID int64, msgID int, text string, kb Keyboard) error {
	p := &tg.EditMessageTextParams{
		ChatID:             chatID,
		MessageID:          msgID,
		Text:               text,
		ParseMode:          models.ParseModeHTML,
		LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: tg.True()},
		ReplyMarkup:        markup(kb),
	}
	return s.call(ctx, "editMessageText", func() error {
		_, err := s.b.EditMessageText(ctx, p)
		return err
	})
}

// Delete implements Sender.
func (s *TelegramSender) Delete(ctx context.Context, chatID int64, msgID int) error {
	return s.call(ctx, "deleteMessage", func() error {
		_, err := s.b.DeleteMessage(ctx, &tg.DeleteMessageParams{ChatID: chatID, MessageID: msgID})
		return err
	})
}

// AnswerCallback implements Sender (not rate limited: it is not a message).
func (s *TelegramSender) AnswerCallback(ctx context.Context, callbackID, text string) error {
	_, err := s.b.AnswerCallbackQuery(ctx, &tg.AnswerCallbackQueryParams{CallbackQueryID: callbackID, Text: text})
	return classify(err)
}

// call runs fn under the global rate limit, retrying on 429 after retry_after.
func (s *TelegramSender) call(ctx context.Context, method string, fn func() error) error {
	for attempt := 0; ; attempt++ {
		if err := s.limiter.wait(ctx); err != nil {
			return err
		}
		err := fn()
		var tooMany *tg.TooManyRequestsError
		if errors.As(err, &tooMany) && attempt < max429Retries {
			wait := time.Duration(tooMany.RetryAfter) * time.Second
			if wait <= 0 {
				wait = time.Second
			}
			s.log.Warn("rate limited by telegram", "method", method, "retry_after", wait)
			s.limiter.pause(wait)
			if err := s.sleep(ctx, wait); err != nil {
				return err
			}
			continue
		}
		return classify(err)
	}
}

// classify maps go-telegram/bot errors (formatted "<sentinel>, <description>")
// onto the Sender error values, keeping the original error in the chain.
func classify(err error) error {
	if err == nil {
		return nil
	}
	desc := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, tg.ErrorForbidden):
		return fmt.Errorf("%w: %w", ErrBotBlocked, err)
	case !errors.Is(err, tg.ErrorBadRequest):
		return err
	case strings.Contains(desc, "message is not modified"):
		return fmt.Errorf("%w: %w", ErrNotModified, err)
	case strings.Contains(desc, "message to edit not found"),
		strings.Contains(desc, "message to delete not found"),
		strings.Contains(desc, "message can't be edited"),
		strings.Contains(desc, "message_id_invalid"):
		return fmt.Errorf("%w: %w", ErrMessageGone, err)
	case strings.Contains(desc, "message can't be deleted"):
		return fmt.Errorf("%w: %w", ErrCantDelete, err)
	case strings.Contains(desc, "chat not found"), strings.Contains(desc, "user is deactivated"):
		return fmt.Errorf("%w: %w", ErrBotBlocked, err)
	}
	return err
}

// limiter spaces calls at least `every` apart (global token schedule).
type limiter struct {
	mu    sync.Mutex
	every time.Duration
	next  time.Time
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

func newLimiter(every time.Duration) *limiter {
	return &limiter{every: every, now: time.Now, sleep: sleepCtx}
}

func (l *limiter) wait(ctx context.Context) error {
	l.mu.Lock()
	now := l.now()
	t := l.next
	if t.Before(now) {
		t = now
	}
	l.next = t.Add(l.every)
	l.mu.Unlock()
	if d := t.Sub(now); d > 0 {
		return l.sleep(ctx, d)
	}
	return nil
}

// pause delays all subsequent calls by at least d (global 429 back-off).
func (l *limiter) pause(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.now().Add(d); t.After(l.next) {
		l.next = t
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
