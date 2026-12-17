// Package dtek is a plain HTTP client for the DTEK Kyiv-region outage site.
//
// It performs no bot-protection bypass of any kind: it sends an honest
// User-Agent, keeps a cookie jar and the page's CSRF token like any HTTP
// client would, and reports anti-bot challenges as ErrBlocked so callers can
// degrade gracefully.
package dtek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"lightbot/internal/schedule"
)

// Exported errors.
var (
	// ErrBlocked means the site answered with an anti-bot challenge or an
	// unusable response even after re-establishing the session.
	ErrBlocked = errors.New("dtek: blocked or unusable response")
	// ErrNotFound means the requested city/street/houses do not exist.
	ErrNotFound = errors.New("dtek: not found")
)

// Internal session errors: trigger one re-bootstrap + retry.
var (
	errSession     = errors.New("dtek: session rejected")
	errResultFalse = fmt.Errorf("%w: result=false", errSession)
	errBadResponse = fmt.Errorf("%w: unusable response", errSession)
	errTooLarge    = errors.New("dtek: response too large")
)

const (
	// DefaultBaseURL is the production site.
	DefaultBaseURL = "https://www.dtek-krem.com.ua"
	// DefaultUserAgent is used when New gets an empty user agent.
	DefaultUserAgent = "lightbot/dev (+telegram bot)"

	pagePath        = "/ua/shutdowns"
	defaultAjaxPath = "/ua/ajax"
	maxBodySize     = 4 << 20
	requestTimeout  = 20 * time.Second
	streetsTTL      = 24 * time.Hour
	maxRetries      = 2 // transient (network/5xx/429) retries per request
)

// Client talks to the DTEK site. It is safe for concurrent use; requests are
// serialised by a mutex around the session (which also keeps load polite).
type Client struct {
	base string
	hc   *http.Client
	ua   string
	log  *slog.Logger

	// test hooks
	now     func() time.Time
	backoff func(attempt int) time.Duration

	mu        sync.Mutex
	session   bool   // csrf + cookies obtained from the page
	csrf      string // csrf-token meta
	ajaxPath  string
	snap      schedule.Snapshot
	haveSnap  bool
	update    string // raw fact.update, sent back to the site
	streets   map[string][]string
	streetsAt time.Time
}

// New creates a client. baseURL is injectable for tests (default
// DefaultBaseURL when empty). hc may be nil; the client never mutates the
// passed http.Client and adds a cookie jar / timeout to its own copy when
// missing. log may be nil.
func New(baseURL string, hc *http.Client, userAgent string, log *slog.Logger) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	var own http.Client
	if hc != nil {
		own = *hc
	}
	if own.Jar == nil {
		jar, _ := cookiejar.New(nil) // never fails with nil options
		own.Jar = jar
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
		base:     strings.TrimRight(baseURL, "/"),
		hc:       &own,
		ua:       userAgent,
		log:      log.With("component", "dtek"),
		now:      time.Now,
		backoff:  func(attempt int) time.Duration { return time.Duration(attempt+1) * time.Second },
		ajaxPath: defaultAjaxPath,
	}
}

// Snapshot returns the current schedule. The first call (and any call after
// the session was rejected) loads the full page; later calls use the cheap
// checkDisconUpdate poll and keep the last snapshot when nothing is new
// (no fact in the response, or result:false). Session expiry (HTTP 400/403,
// non-JSON body) triggers one page re-bootstrap; a challenge => ErrBlocked.
// The returned maps are shared and must be treated as read-only.
func (c *Client) Snapshot(ctx context.Context) (schedule.Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.haveSnap || !c.session {
		if err := c.bootstrapLocked(ctx); err != nil {
			return schedule.Snapshot{}, err
		}
		return c.snap, nil
	}

	var resp struct {
		Fact   json.RawMessage `json:"fact"`
		Preset json.RawMessage `json:"preset"`
	}
	form := url.Values{"method": {"checkDisconUpdate"}, "update": {c.update}}
	err := c.postAjaxLocked(ctx, form, &resp)
	if errors.Is(err, errResultFalse) {
		// result:false from checkDisconUpdate means "nothing new" (the site's
		// own JS has an empty failure handler for it): keep the snapshot.
		c.snap.FetchedAt = c.now()
		return c.snap, nil
	}
	if errors.Is(err, errSession) {
		// Session expired (HTTP 400/401/403 or non-JSON body): the page itself
		// carries the freshest data, so a re-bootstrap doubles as the retry.
		// A challenge page on re-bootstrap becomes ErrBlocked.
		c.log.Info("session rejected, re-bootstrapping", "err", err)
		c.session = false
		if err := c.bootstrapLocked(ctx); err != nil {
			return schedule.Snapshot{}, err
		}
		return c.snap, nil
	}
	if err != nil {
		return schedule.Snapshot{}, err
	}
	if err := c.applyLocked(resp.Fact, resp.Preset); err != nil {
		return schedule.Snapshot{}, err
	}
	c.snap.FetchedAt = c.now()
	return c.snap, nil
}

// Cities returns all city names (sorted), cached from the page and
// refreshed via getStreets at most daily.
func (c *Client) Cities(ctx context.Context) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureStreetsLocked(ctx); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(c.streets))
	for city := range c.streets {
		out = append(out, city)
	}
	sort.Strings(out)
	return out, nil
}

// Streets returns the streets of a city (exact name as in Cities), in site
// order. Unknown city -> ErrNotFound.
func (c *Client) Streets(ctx context.Context, city string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureStreetsLocked(ctx); err != nil {
		return nil, err
	}
	streets, ok := c.streets[city]
	if !ok {
		return nil, fmt.Errorf("%w: city %q", ErrNotFound, city)
	}
	return append([]string(nil), streets...), nil
}

// Houses returns house number -> house (groups + current outage) for a street.
// No houses / result=false -> ErrNotFound. If the response carries newer
// fact/preset data, the cached snapshot is updated as a side effect.
func (c *Client) Houses(ctx context.Context, city, street string) (map[string]schedule.House, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	form := func() url.Values {
		return url.Values{
			"method":         {"getHomeNum"},
			"data[0][name]":  {"city"},
			"data[0][value]": {city},
			"data[1][name]":  {"street"},
			"data[1][value]": {street},
			"data[2][name]":  {"updateFact"},
			"data[2][value]": {c.update},
		}
	}
	var resp struct {
		Data   json.RawMessage `json:"data"`
		Fact   json.RawMessage `json:"fact"`
		Preset json.RawMessage `json:"preset"`
	}
	err := c.ajaxLocked(ctx, form, &resp)
	if errors.Is(err, errResultFalse) {
		return nil, fmt.Errorf("%w: %s, %s", ErrNotFound, city, street)
	}
	if err != nil {
		return nil, err
	}
	if err := c.applyLocked(resp.Fact, resp.Preset); err != nil {
		c.log.Warn("ignoring bad fact/preset in getHomeNum", "err", err)
	}
	var data objMap[houseJSON]
	if _, err := decodeOptional(resp.Data, &data); err != nil {
		return nil, fmt.Errorf("dtek: getHomeNum data: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: no houses for %s, %s", ErrNotFound, city, street)
	}
	return convertHouses(data), nil
}

// ensureStreetsLocked makes sure the street directory is loaded and fresh.
func (c *Client) ensureStreetsLocked(ctx context.Context) error {
	if c.streets == nil {
		if err := c.bootstrapLocked(ctx); err != nil {
			return err
		}
		if c.streets != nil {
			return nil
		}
	} else if c.now().Sub(c.streetsAt) < streetsTTL {
		return nil
	}
	var resp struct {
		Streets json.RawMessage `json:"streets"`
	}
	err := c.ajaxLocked(ctx, func() url.Values { return url.Values{"method": {"getStreets"}} }, &resp)
	var st objMap[stringList]
	if err == nil {
		_, err = decodeOptional(resp.Streets, &st)
	}
	if err == nil && len(st) == 0 {
		err = errors.New("dtek: getStreets returned no streets")
	}
	if err != nil {
		if c.streets != nil {
			c.log.Warn("street refresh failed, keeping cached directory", "err", err)
			return nil
		}
		if errors.Is(err, errResultFalse) {
			return fmt.Errorf("%w: %w", ErrBlocked, err)
		}
		return err
	}
	c.streets = toStreets(st)
	c.streetsAt = c.now()
	return nil
}

// bootstrapLocked loads the page: cookies, csrf, snapshot, streets.
func (c *Client) bootstrapLocked(ctx context.Context) error {
	c.session = false
	status, body, err := c.doLocked(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+pagePath, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		req.Header.Set("Accept-Language", "uk,en;q=0.5")
		return req, nil
	})
	if err != nil {
		return err
	}
	if isChallenge(body) {
		return fmt.Errorf("%w: challenge page (HTTP %d)", ErrBlocked, status)
	}
	switch {
	case status == http.StatusForbidden || status == http.StatusUnauthorized:
		return fmt.Errorf("%w: page HTTP %d", ErrBlocked, status)
	case status != http.StatusOK:
		return fmt.Errorf("dtek: page HTTP %d", status)
	}
	p, err := parsePage(body)
	if err != nil {
		return err
	}
	c.csrf = p.csrf
	c.ajaxPath = ajaxPathFrom(p.ajaxURL)
	if err := c.setFactLocked(*p.fact); err != nil {
		return err
	}
	if p.preset != nil {
		c.snap.Preset = convertPreset(*p.preset)
	}
	if p.streets != nil {
		c.streets = p.streets
		c.streetsAt = c.now()
	}
	c.snap.FetchedAt = c.now()
	c.haveSnap = true
	c.session = true
	c.log.Debug("bootstrapped", "update", c.update, "groups", len(c.snap.Fact), "cities", len(c.streets))
	return nil
}

// ajaxPathFrom takes the path of the ajaxUrl meta. Only the path is used, so
// requests always stay on the configured base URL.
func ajaxPathFrom(meta string) string {
	u, err := url.Parse(strings.TrimSpace(meta))
	if err != nil || u.Path == "" || !strings.HasPrefix(u.Path, "/") {
		return defaultAjaxPath
	}
	return u.Path
}

// applyLocked applies optional fact/preset payloads from an ajax response.
func (c *Client) applyLocked(factRaw, presetRaw json.RawMessage) error {
	var f factJSON
	if ok, err := decodeOptional(factRaw, &f); err != nil {
		return fmt.Errorf("dtek: fact: %w", err)
	} else if ok {
		if err := c.setFactLocked(f); err != nil {
			return err
		}
	}
	var p presetJSON
	if ok, err := decodeOptional(presetRaw, &p); err != nil {
		return fmt.Errorf("dtek: preset: %w", err)
	} else if ok {
		c.snap.Preset = convertPreset(p)
	}
	return nil
}

func (c *Client) setFactLocked(f factJSON) error {
	updated, err := parseKyiv(updateLayout, f.Update)
	if err != nil {
		return fmt.Errorf("dtek: fact.update %q: %w", f.Update, err)
	}
	c.snap.Fact = convertFact(f)
	c.snap.UpdatedAt = updated
	c.update = strings.TrimSpace(f.Update)
	return nil
}

// ajaxLocked posts to the ajax endpoint, bootstrapping first if needed, and
// on a session error re-bootstraps once and retries once. A second
// unusable response becomes ErrBlocked; a second result=false is returned
// as errResultFalse for the caller to interpret.
func (c *Client) ajaxLocked(ctx context.Context, form func() url.Values, out any) error {
	if !c.session {
		if err := c.bootstrapLocked(ctx); err != nil {
			return err
		}
	}
	err := c.postAjaxLocked(ctx, form(), out)
	if !errors.Is(err, errSession) {
		return err
	}
	c.log.Info("session rejected, re-bootstrapping", "method", form().Get("method"), "err", err)
	if err := c.bootstrapLocked(ctx); err != nil {
		return err
	}
	err = c.postAjaxLocked(ctx, form(), out)
	if errors.Is(err, errBadResponse) {
		c.session = false
		return fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	return err
}

// postAjaxLocked performs one ajax call (with transient retries) and decodes
// the JSON response into out. Session problems are reported as errSession.
func (c *Client) postAjaxLocked(ctx context.Context, form url.Values, out any) error {
	body := form.Encode()
	status, resp, err := c.doLocked(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+c.ajaxPath, strings.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
		req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("X-CSRF-Token", c.csrf)
		req.Header.Set("Referer", c.base+pagePath)
		return req, nil
	})
	if err != nil {
		return err
	}
	switch {
	case status == http.StatusBadRequest || status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("%w: HTTP %d", errBadResponse, status)
	case status != http.StatusOK:
		return fmt.Errorf("dtek: ajax HTTP %d", status)
	case isChallenge(resp):
		return fmt.Errorf("%w: challenge", errBadResponse)
	}
	var head struct {
		Result *bool `json:"result"`
	}
	if err := json.Unmarshal(resp, &head); err != nil {
		return fmt.Errorf("%w: non-JSON: %v", errBadResponse, err)
	}
	if head.Result == nil || !*head.Result {
		return errResultFalse
	}
	if err := json.Unmarshal(resp, out); err != nil {
		return fmt.Errorf("%w: decode: %v", errBadResponse, err)
	}
	return nil
}

// doLocked executes a request with a per-attempt timeout, a body size limit
// and up to maxRetries retries with backoff on transient failures
// (network errors, 5xx, 429). Persistent 429 is reported as ErrBlocked.
func (c *Client) doLocked(ctx context.Context, build func(context.Context) (*http.Request, error)) (int, []byte, error) {
	for attempt := 0; ; attempt++ {
		status, body, err := c.once(ctx, build)
		transient := (err != nil && !errors.Is(err, errTooLarge)) ||
			status >= 500 || status == http.StatusTooManyRequests
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		if !transient || attempt >= maxRetries {
			if err != nil {
				return 0, nil, err
			}
			if status == http.StatusTooManyRequests {
				return status, body, fmt.Errorf("%w: HTTP 429", ErrBlocked)
			}
			return status, body, nil
		}
		wait := c.backoff(attempt)
		c.log.Debug("transient failure, retrying", "attempt", attempt+1, "status", status, "err", err, "wait", wait)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return 0, nil, ctx.Err()
		case <-t.C:
		}
	}
}

func (c *Client) once(ctx context.Context, build func(context.Context) (*http.Request, error)) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := build(ctx)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", c.ua)
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("dtek: %s %s: %w", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize+1))
	if err != nil {
		return 0, nil, fmt.Errorf("dtek: read %s: %w", req.URL.Path, err)
	}
	if len(body) > maxBodySize {
		return 0, nil, fmt.Errorf("%w: > %d bytes from %s", errTooLarge, maxBodySize, req.URL.Path)
	}
	c.log.Debug("http", "method", req.Method, "path", req.URL.Path, "status", resp.StatusCode, "bytes", len(body))
	return resp.StatusCode, bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")), nil
}
