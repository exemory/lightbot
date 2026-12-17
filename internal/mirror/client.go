// Package mirror is a plain HTTP client for a community GitHub mirror that
// republishes DTEK's Kyiv-region schedule JSON (fact/preset), e.g.
// https://raw.githubusercontent.com/Baskerville42/outage-data-ua/main/data/kyiv-region.json.
//
// It uses conditional requests (ETag / If-None-Match) so unchanged data costs
// a 304, sends an honest User-Agent and performs no bot-protection bypass.
// The mirror only carries per-queue schedules: no address directory.
package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"lightbot/internal/dtek"
	"lightbot/internal/schedule"
)

// ErrUnavailable wraps every failure to get usable data from the mirror
// (network, non-200, oversized or malformed body). Callers keep their last
// good snapshot and back off.
var ErrUnavailable = errors.New("mirror: unavailable")

const (
	// DefaultURL is the Kyiv-region file of the community mirror.
	DefaultURL = "https://raw.githubusercontent.com/Baskerville42/outage-data-ua/main/data/kyiv-region.json"
	// DefaultUserAgent is used when New gets an empty user agent.
	DefaultUserAgent = "lightbot/dev (+telegram bot)"
	// DefaultMaxAge is how old the mirror's lastUpdated may be before its
	// data is flagged stale (it normally refreshes about every 10 minutes).
	DefaultMaxAge = 45 * time.Minute

	maxBodySize    = 2 << 20
	requestTimeout = 20 * time.Second
	maxRetries     = 2 // transient (network/5xx/429) retries per Snapshot
)

// Client fetches the mirror file. It is safe for concurrent use.
type Client struct {
	url    string
	hc     *http.Client
	ua     string
	log    *slog.Logger
	maxAge time.Duration

	// test hooks
	now     func() time.Time
	backoff func(attempt int) time.Duration

	mu          sync.Mutex
	etag        string
	snap        schedule.Snapshot // last good snapshot (without staleness)
	lastUpdated time.Time         // mirror's lastUpdated of snap
	statusOK    bool              // mirror's lastUpdateStatus.ok of snap
	haveSnap    bool
}

// New creates a client. url is injectable for tests (DefaultURL when empty).
// hc may be nil; the passed client is never mutated. log may be nil.
func New(url string, hc *http.Client, userAgent string, log *slog.Logger) *Client {
	if strings.TrimSpace(url) == "" {
		url = DefaultURL
	}
	var own http.Client
	if hc != nil {
		own = *hc
	}
	if own.Timeout == 0 {
		own.Timeout = requestTimeout
	}
	if strings.TrimSpace(userAgent) == "" {
		userAgent = DefaultUserAgent
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Client{
		url:     url,
		hc:      &own,
		ua:      userAgent,
		log:     log.With("component", "mirror"),
		maxAge:  DefaultMaxAge,
		now:     time.Now,
		backoff: func(attempt int) time.Duration { return time.Duration(attempt+1) * time.Second },
	}
}

// file is the mirror's JSON document (only the fields used).
type file struct {
	LastUpdated      string          `json:"lastUpdated"`
	Fact             json.RawMessage `json:"fact"`
	Preset           json.RawMessage `json:"preset"`
	Attention        json.RawMessage `json:"attention"` // {"text": "..."} or null; decoded leniently
	LastUpdateStatus *struct {
		OK bool `json:"ok"`
	} `json:"lastUpdateStatus"`
}

// Snapshot returns the current schedule. A 304 answer returns the last
// snapshot. SourceStale is set when the mirror's lastUpdated is older than
// the max age (or missing) or its lastUpdateStatus.ok is false. Errors wrap
// ErrUnavailable (or are the context's error). The returned maps are shared
// and must be treated as read-only.
func (c *Client) Snapshot(ctx context.Context) (schedule.Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	status, body, etag, err := c.fetchLocked(ctx)
	if err != nil {
		return schedule.Snapshot{}, err
	}
	switch {
	case status == http.StatusNotModified && c.haveSnap:
		c.snap.FetchedAt = c.now()
		return c.withStalenessLocked(), nil
	case status != http.StatusOK:
		return schedule.Snapshot{}, fmt.Errorf("%w: HTTP %d", ErrUnavailable, status)
	}

	var f file
	if err := json.Unmarshal(body, &f); err != nil {
		return schedule.Snapshot{}, fmt.Errorf("%w: decode: %v", ErrUnavailable, err)
	}
	if len(bytes.TrimSpace(f.Fact)) == 0 || bytes.Equal(bytes.TrimSpace(f.Fact), []byte("null")) {
		return schedule.Snapshot{}, fmt.Errorf("%w: no fact in document", ErrUnavailable)
	}
	snap, err := dtek.ParseSchedule(f.Fact, f.Preset)
	if err != nil {
		return schedule.Snapshot{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var lastUpdated time.Time
	if s := strings.TrimSpace(f.LastUpdated); s != "" {
		if lastUpdated, err = time.Parse(time.RFC3339, s); err != nil {
			c.log.Warn("unparseable lastUpdated", "value", s, "err", err)
			lastUpdated = time.Time{}
		}
	}
	snap.Notice = c.notice(f.Attention)
	snap.FetchedAt = c.now()
	c.snap = snap
	c.lastUpdated = lastUpdated
	c.statusOK = f.LastUpdateStatus == nil || f.LastUpdateStatus.OK
	c.haveSnap = true
	c.etag = etag
	out := c.withStalenessLocked()
	c.log.Debug("mirror snapshot", "update", snap.UpdatedAt, "last_updated", lastUpdated,
		"status_ok", c.statusOK, "stale", out.SourceStale, "groups", len(snap.Fact))
	return out, nil
}

// notice extracts attention.text (trimmed). A null/missing attention, an
// object without a string text, or any unexpected shape yields "" and never
// fails the snapshot: the banner is display-only.
func (c *Client) notice(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var a struct {
		Text json.RawMessage `json:"text"`
	}
	var text string
	if err := json.Unmarshal(raw, &a); err != nil {
		c.log.Warn("unexpected attention shape", "err", err)
		return ""
	}
	if t := bytes.TrimSpace(a.Text); len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return ""
	}
	if err := json.Unmarshal(a.Text, &text); err != nil {
		c.log.Warn("unexpected attention.text type", "err", err)
		return ""
	}
	return strings.TrimSpace(text)
}

func (c *Client) withStalenessLocked() schedule.Snapshot {
	s := c.snap
	s.SourceStale = !c.statusOK || c.lastUpdated.IsZero() || c.now().Sub(c.lastUpdated) > c.maxAge
	return s
}

// fetchLocked performs the GET with up to maxRetries retries and backoff on
// transient failures (network errors, 5xx, 429).
func (c *Client) fetchLocked(ctx context.Context) (status int, body []byte, etag string, err error) {
	for attempt := 0; ; attempt++ {
		status, body, etag, err = c.once(ctx)
		if ctx.Err() != nil {
			return 0, nil, "", ctx.Err()
		}
		transient := (err != nil && !errors.Is(err, errTooLarge)) ||
			status >= 500 || status == http.StatusTooManyRequests
		if !transient || attempt >= maxRetries {
			if err != nil {
				return 0, nil, "", fmt.Errorf("%w: %w", ErrUnavailable, err)
			}
			return status, body, etag, nil
		}
		wait := c.backoff(attempt)
		c.log.Debug("transient failure, retrying", "attempt", attempt+1, "status", status, "err", err, "wait", wait)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return 0, nil, "", ctx.Err()
		case <-t.C:
		}
	}
}

var errTooLarge = errors.New("response too large")

func (c *Client) once(ctx context.Context) (int, []byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return 0, nil, "", err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "application/json")
	if c.haveSnap && c.etag != "" {
		req.Header.Set("If-None-Match", c.etag)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, "", fmt.Errorf("GET: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize+1))
	if err != nil {
		return 0, nil, "", fmt.Errorf("read: %w", err)
	}
	if len(body) > maxBodySize {
		return 0, nil, "", fmt.Errorf("%w: > %d bytes", errTooLarge, maxBodySize)
	}
	c.log.Debug("http", "status", resp.StatusCode, "bytes", len(body))
	return resp.StatusCode, bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")), resp.Header.Get("ETag"), nil
}
