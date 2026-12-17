// Package config loads runtime configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"
)

// Version is the build version, overridable via
// -ldflags "-X lightbot/internal/config.Version=1.2.3".
var Version = "dev"

// Defaults.
const (
	DefaultDataDir      = "./data"
	DefaultPollInterval = 5 * time.Minute
	DefaultDTEKBaseURL  = "https://www.dtek-krem.com.ua"
	DefaultMirrorURL    = "https://raw.githubusercontent.com/Baskerville42/outage-data-ua/main/data/kyiv-region.json"
	MinPollInterval     = time.Minute
)

// Schedule sources (SCHEDULE_SOURCE).
const (
	SourceMirror = "mirror" // community GitHub mirror of DTEK's schedule JSON (default)
	SourceDTEK   = "dtek"   // DTEK site directly (schedules + address directory)
)

// DefaultUserAgent is the honest User-Agent sent to DTEK and the mirror.
func DefaultUserAgent() string { return "lightbot/" + Version + " (+telegram bot)" }

// Config is the runtime configuration.
type Config struct {
	TelegramToken  string        // TELEGRAM_BOT_TOKEN (required)
	DataDir        string        // DATA_DIR
	PollInterval   time.Duration // POLL_INTERVAL
	DTEKBaseURL    string        // DTEK_BASE_URL
	UserAgent      string        // HTTP_USER_AGENT
	LogLevel       slog.Level    // LOG_LEVEL (debug|info|warn|error)
	TelegramAPIURL string        // TELEGRAM_API_URL (optional, tests)
	ScheduleSource string        // SCHEDULE_SOURCE (mirror|dtek)
	MirrorURL      string        // MIRROR_URL
}

// DBPath is the bbolt file inside DataDir.
func (c Config) DBPath() string { return strings.TrimRight(c.DataDir, "/") + "/lightbot.db" }

// Load reads the configuration from the process environment.
func Load() (Config, error) { return FromEnv(os.Getenv) }

// FromEnv reads the configuration using getenv (injectable for tests).
func FromEnv(getenv func(string) string) (Config, error) {
	get := func(k string) string { return strings.TrimSpace(getenv(k)) }
	c := Config{
		TelegramToken:  get("TELEGRAM_BOT_TOKEN"),
		DataDir:        orDefault(get("DATA_DIR"), DefaultDataDir),
		PollInterval:   DefaultPollInterval,
		DTEKBaseURL:    strings.TrimRight(orDefault(get("DTEK_BASE_URL"), DefaultDTEKBaseURL), "/"),
		UserAgent:      orDefault(get("HTTP_USER_AGENT"), DefaultUserAgent()),
		LogLevel:       slog.LevelInfo,
		TelegramAPIURL: strings.TrimRight(get("TELEGRAM_API_URL"), "/"),
		ScheduleSource: strings.ToLower(orDefault(get("SCHEDULE_SOURCE"), SourceMirror)),
		MirrorURL:      orDefault(get("MIRROR_URL"), DefaultMirrorURL),
	}
	var errs []error
	if c.TelegramToken == "" {
		errs = append(errs, errors.New("TELEGRAM_BOT_TOKEN is required"))
	}
	if v := get("POLL_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("POLL_INTERVAL: %w", err))
		case d < MinPollInterval:
			errs = append(errs, fmt.Errorf("POLL_INTERVAL must be >= %s, got %s", MinPollInterval, d))
		default:
			c.PollInterval = d
		}
	}
	if v := get("LOG_LEVEL"); v != "" {
		if err := c.LogLevel.UnmarshalText([]byte(v)); err != nil {
			errs = append(errs, fmt.Errorf("LOG_LEVEL: %w", err))
		}
	}
	if err := checkURL("DTEK_BASE_URL", c.DTEKBaseURL); err != nil {
		errs = append(errs, err)
	}
	if c.ScheduleSource != SourceMirror && c.ScheduleSource != SourceDTEK {
		errs = append(errs, fmt.Errorf("SCHEDULE_SOURCE must be %q or %q, got %q", SourceMirror, SourceDTEK, c.ScheduleSource))
	}
	if err := checkURL("MIRROR_URL", c.MirrorURL); err != nil {
		errs = append(errs, err)
	}
	if c.TelegramAPIURL != "" {
		if err := checkURL("TELEGRAM_API_URL", c.TelegramAPIURL); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	return c, nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func checkURL(name, v string) error {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s must be an absolute http(s) URL, got %q", name, v)
	}
	return nil
}
