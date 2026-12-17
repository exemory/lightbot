package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := FromEnv(env(map[string]string{"TELEGRAM_BOT_TOKEN": "123:abc"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "./data" || c.PollInterval != 5*time.Minute || c.DTEKBaseURL != "https://www.dtek-krem.com.ua" ||
		c.UserAgent != "lightbot/dev (+telegram bot)" || c.LogLevel != slog.LevelInfo || c.TelegramAPIURL != "" ||
		c.ScheduleSource != SourceMirror || c.MirrorURL != DefaultMirrorURL {
		t.Fatalf("defaults: %+v", c)
	}
	if c.DBPath() != "./data/lightbot.db" {
		t.Fatalf("db path %q", c.DBPath())
	}
}

func TestOverrides(t *testing.T) {
	c, err := FromEnv(env(map[string]string{
		"TELEGRAM_BOT_TOKEN": " 123:abc ",
		"DATA_DIR":           "/data/",
		"POLL_INTERVAL":      "10m",
		"DTEK_BASE_URL":      "http://127.0.0.1:8080/",
		"HTTP_USER_AGENT":    "custom/1",
		"LOG_LEVEL":          "debug",
		"TELEGRAM_API_URL":   "http://localhost:9000/",
		"SCHEDULE_SOURCE":    "DTEK",
		"MIRROR_URL":         "http://127.0.0.1:8081/kr.json",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.TelegramToken != "123:abc" || c.PollInterval != 10*time.Minute || c.DTEKBaseURL != "http://127.0.0.1:8080" ||
		c.UserAgent != "custom/1" || c.LogLevel != slog.LevelDebug || c.TelegramAPIURL != "http://localhost:9000" ||
		c.DBPath() != "/data/lightbot.db" || c.ScheduleSource != SourceDTEK || c.MirrorURL != "http://127.0.0.1:8081/kr.json" {
		t.Fatalf("overrides: %+v", c)
	}
}

func TestErrors(t *testing.T) {
	_, err := FromEnv(env(map[string]string{
		"POLL_INTERVAL":    "10s",
		"LOG_LEVEL":        "loud",
		"DTEK_BASE_URL":    "ftp://x",
		"TELEGRAM_API_URL": "not a url",
		"SCHEDULE_SOURCE":  "scrape",
		"MIRROR_URL":       "file:///etc/passwd",
	}))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"TELEGRAM_BOT_TOKEN", "POLL_INTERVAL", "LOG_LEVEL", "DTEK_BASE_URL", "TELEGRAM_API_URL", "SCHEDULE_SOURCE", "MIRROR_URL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
	if _, err := FromEnv(env(map[string]string{"TELEGRAM_BOT_TOKEN": "x", "POLL_INTERVAL": "five"})); err == nil {
		t.Error("bad duration accepted")
	}
}
