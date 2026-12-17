// Command lightbot is a Telegram bot showing DTEK Kyiv-region power outage
// schedules for a saved queue/address (from a community mirror or DTEK).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	tg "github.com/go-telegram/bot"

	"lightbot/internal/bot"
	"lightbot/internal/config"
	"lightbot/internal/dtek"
	"lightbot/internal/mirror"
	"lightbot/internal/store"
	"lightbot/internal/watcher"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(log)
	log.Info("starting", "version", config.Version, "data_dir", cfg.DataDir, "poll", cfg.PollInterval)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(cfg.DBPath())
	if err != nil {
		return err
	}
	defer func() {
		if err := st.Close(); err != nil {
			log.Error("close store", "err", err)
		}
	}()

	wcfg := watcher.Config{Store: st, Interval: cfg.PollInterval, Log: log}
	bcfg := bot.Config{Store: st, Log: log}
	switch cfg.ScheduleSource {
	case config.SourceDTEK:
		client := dtek.New(cfg.DTEKBaseURL, nil, cfg.UserAgent, log)
		wcfg.Source, wcfg.Houses, bcfg.Directory = client, client, client
		log.Info("schedule source", "source", cfg.ScheduleSource, "url", cfg.DTEKBaseURL, "address_directory", true)
	default: // config.SourceMirror; Directory stays a nil interface
		wcfg.Source = mirror.New(cfg.MirrorURL, nil, cfg.UserAgent, log)
		log.Info("schedule source", "source", cfg.ScheduleSource, "url", cfg.MirrorURL, "address_directory", false)
	}
	w := watcher.New(wcfg)
	bcfg.Schedules = w
	b := bot.New(bcfg)

	opts := []tg.Option{
		tg.WithDefaultHandler(b.Handler),
		tg.WithAllowedUpdates(tg.AllowedUpdates{"message", "callback_query"}),
		tg.WithErrorsHandler(func(err error) { log.Warn("telegram polling", "err", err) }),
		tg.WithShutdownGrace(5 * time.Second),
	}
	if cfg.TelegramAPIURL != "" {
		opts = append(opts, tg.WithServerURL(cfg.TelegramAPIURL))
	}
	t, err := tg.New(cfg.TelegramToken, opts...)
	if err != nil {
		return fmt.Errorf("telegram init: %w", err)
	}
	b.SetSender(bot.NewTelegramSender(t, log))
	w.SetDeliverer(b)

	if err := b.RegisterCommands(ctx, t); err != nil {
		log.Warn("setMyCommands failed", "err", err)
	}

	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	log.Info("polling telegram")
	t.Start(ctx) // blocks until ctx is cancelled and handlers finished
	stop()       // Start may also return on its own: make sure the watcher stops before the store closes
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		log.Error("watcher stopped", "err", err)
	}
	log.Info("stopped")
	return nil
}
