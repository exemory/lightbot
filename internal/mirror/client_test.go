package mirror

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"lightbot/internal/schedule"
)

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/kyiv-region.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// lastUpdated of the fixture.
var fixtureUpdated = time.Date(2026, 12, 15, 14, 36, 2, 850e6, time.UTC)

type fakeMirror struct {
	mu      sync.Mutex
	status  int
	body    []byte
	etag    string
	hits    int
	inm     []string // If-None-Match per request
	uas     []string
	srv     *httptest.Server
	handler func(w http.ResponseWriter, r *http.Request) bool // optional override; true = handled
}

func newFake(t *testing.T) *fakeMirror {
	f := &fakeMirror{status: 200, body: fixture(t), etag: `"v1"`}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits++
		f.inm = append(f.inm, r.Header.Get("If-None-Match"))
		f.uas = append(f.uas, r.UserAgent())
		if f.handler != nil && f.handler(w, r) {
			return
		}
		if f.etag != "" {
			if r.Header.Get("If-None-Match") == f.etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", f.etag)
		}
		w.WriteHeader(f.status)
		_, _ = w.Write(f.body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMirror) set(fn func(f *fakeMirror)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func newClient(f *fakeMirror, now *time.Time) *Client {
	c := New(f.srv.URL+"/data/kyiv-region.json", nil, "lightbot/test (+telegram bot)", nil)
	c.backoff = func(int) time.Duration { return time.Millisecond }
	c.now = func() time.Time { return *now }
	return c
}

func TestSnapshotOKAndNotModified(t *testing.T) {
	f := newFake(t)
	now := fixtureUpdated.Add(10 * time.Minute)
	c := newClient(f, &now)

	s, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantUpd := time.Date(2026, 12, 15, 16, 6, 0, 0, schedule.Kyiv)
	if !s.UpdatedAt.Equal(wantUpd) || !s.FetchedAt.Equal(now) || s.SourceStale {
		t.Fatalf("snapshot meta: upd=%v fetched=%v stale=%v", s.UpdatedAt, s.FetchedAt, s.SourceStale)
	}
	days := s.Fact["GPV1.1"]
	if len(days) != 1 || !days[0].Date.Equal(time.Date(2026, 12, 15, 0, 0, 0, 0, schedule.Kyiv)) {
		t.Fatalf("fact days: %+v", days)
	}
	// hour 3 "first": 02:00-02:30 off; hours 7..10 "no": 06:00-10:00 off.
	sl := days[0].Slots
	if sl[4] != schedule.Off || sl[5] != schedule.On || sl[11] != schedule.On || sl[12] != schedule.Off || sl[19] != schedule.Off || sl[20] != schedule.Off {
		t.Fatalf("slots: %v", sl)
	}
	if len(s.Fact) != 2 || len(s.Preset) != 2 {
		t.Fatalf("groups: fact=%d preset=%d", len(s.Fact), len(s.Preset))
	}
	if s.Notice != fixtureNotice {
		t.Fatalf("notice = %q", s.Notice)
	}
	if f.uas[0] != "lightbot/test (+telegram bot)" || f.inm[0] != "" {
		t.Fatalf("first request headers: ua=%q inm=%q", f.uas[0], f.inm[0])
	}

	// Unchanged: conditional request, 304, last snapshot returned. Time has
	// passed beyond the max age without a mirror refresh -> stale.
	now = fixtureUpdated.Add(time.Hour)
	s2, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if f.inm[1] != `"v1"` {
		t.Fatalf("If-None-Match %q", f.inm[1])
	}
	if !s2.UpdatedAt.Equal(wantUpd) || len(s2.Fact) != 2 || !s2.FetchedAt.Equal(now) || !s2.SourceStale {
		t.Fatalf("304 snapshot: upd=%v groups=%d fetched=%v stale=%v", s2.UpdatedAt, len(s2.Fact), s2.FetchedAt, s2.SourceStale)
	}
	if s2.Notice != fixtureNotice {
		t.Fatalf("304 notice = %q", s2.Notice)
	}

	// New content: fresh lastUpdated clears staleness, new ETag stored.
	f.set(func(f *fakeMirror) {
		f.etag = `"v2"`
		f.body = bytes.Replace(f.body, []byte("2026-12-15T14:36:02.850Z"), []byte("2026-12-15T15:55:00Z"), 1)
	})
	s3, err := c.Snapshot(context.Background())
	if err != nil || s3.SourceStale {
		t.Fatalf("refreshed: err=%v stale=%v", err, s3.SourceStale)
	}
	if _, err := c.Snapshot(context.Background()); err != nil || f.inm[3] != `"v2"` {
		t.Fatalf("etag not updated: %v %q", err, f.inm[3])
	}
}

const fixtureNotice = "За наказом НЕК Укренерго 15.12 діють стабілізаційні відключення електроенергії.\nВ частині Бучанського району застосовуються екстрені відключення."

// attention is decoded leniently: any odd shape yields an empty notice but
// never fails the snapshot.
func TestSnapshotNotice(t *testing.T) {
	orig := []byte(`"attention": {
  "text": "За наказом НЕК Укренерго 15.12 діють стабілізаційні відключення електроенергії.\nВ частині Бучанського району застосовуються екстрені відключення."
 },`)
	cases := []struct {
		name, repl, want string
	}{
		{"text trimmed", `"attention": {"text": "  \n Увага!\nРядок 2 \n"},`, "Увага!\nРядок 2"},
		{"null", `"attention": null,`, ""},
		{"missing", ``, ""},
		{"object without text", `"attention": {"other": 1},`, ""},
		{"text null", `"attention": {"text": null},`, ""},
		{"text wrong type", `"attention": {"text": 42},`, ""},
		{"attention string", `"attention": "Увага",`, ""},
		{"attention array", `"attention": [1, 2],`, ""},
		{"blank text", `"attention": {"text": "  \n "},`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			body := fixture(t)
			if !bytes.Contains(body, orig) {
				t.Fatal("fixture attention block not found")
			}
			f.body = bytes.Replace(body, orig, []byte(tc.repl), 1)
			now := fixtureUpdated.Add(time.Minute)
			s, err := newClient(f, &now).Snapshot(context.Background())
			if err != nil {
				t.Fatalf("snapshot failed: %v", err)
			}
			if s.Notice != tc.want || len(s.Fact) != 2 {
				t.Fatalf("notice = %q (groups %d), want %q", s.Notice, len(s.Fact), tc.want)
			}
		})
	}
}

func TestSnapshotStaleness(t *testing.T) {
	t.Run("old lastUpdated", func(t *testing.T) {
		f := newFake(t)
		now := fixtureUpdated.Add(DefaultMaxAge + time.Minute)
		s, err := newClient(f, &now).Snapshot(context.Background())
		if err != nil || !s.SourceStale || len(s.Fact) == 0 {
			t.Fatalf("err=%v stale=%v", err, s.SourceStale)
		}
	})
	t.Run("status not ok", func(t *testing.T) {
		f := newFake(t)
		f.body = bytes.Replace(f.body, []byte(`"ok": true`), []byte(`"ok": false`), 1)
		now := fixtureUpdated.Add(time.Minute)
		s, err := newClient(f, &now).Snapshot(context.Background())
		if err != nil || !s.SourceStale || len(s.Fact) == 0 {
			t.Fatalf("err=%v stale=%v", err, s.SourceStale)
		}
	})
	t.Run("missing lastUpdated", func(t *testing.T) {
		f := newFake(t)
		f.body = []byte(`{"fact":{"data":{},"update":"15.12.2026 16:06"},"preset":[]}`)
		now := fixtureUpdated
		s, err := newClient(f, &now).Snapshot(context.Background())
		if err != nil || !s.SourceStale {
			t.Fatalf("err=%v stale=%v", err, s.SourceStale)
		}
	})
}

func TestSnapshotErrors(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     []byte
		wantHits int
	}{
		{"not found", 404, []byte("404: Not Found"), 1},
		{"server error retried", 503, []byte("oops"), 1 + maxRetries},
		{"rate limited retried", 429, []byte("slow down"), 1 + maxRetries},
		{"malformed json", 200, []byte(`{"fact": {`), 1},
		{"not json", 200, []byte(`<html>hi</html>`), 1},
		{"no fact", 200, []byte(`{"lastUpdated":"2026-12-15T14:36:02Z","preset":[]}`), 1},
		{"bad fact.update", 200, []byte(`{"fact":{"data":{},"update":"yesterday"}}`), 1},
		{"oversized", 200, bytes.Repeat([]byte(" "), maxBodySize+10), 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			f.status, f.body, f.etag = tc.status, tc.body, ""
			now := fixtureUpdated
			_, err := newClient(f, &now).Snapshot(context.Background())
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("err = %v, want ErrUnavailable", err)
			}
			if f.hits != tc.wantHits {
				t.Fatalf("hits %d, want %d", f.hits, tc.wantHits)
			}
		})
	}
}

func TestSnapshotNetworkError(t *testing.T) {
	f := newFake(t)
	now := fixtureUpdated
	c := newClient(f, &now)
	if _, err := c.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.srv.Close()
	_, err := c.Snapshot(context.Background())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("closed server: %v", err)
	}
}

func TestTransientThenOK(t *testing.T) {
	f := newFake(t)
	n := 0
	f.handler = func(w http.ResponseWriter, _ *http.Request) bool {
		n++
		if n == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return true
		}
		return false
	}
	now := fixtureUpdated
	if _, err := newClient(f, &now).Snapshot(context.Background()); err != nil || f.hits != 2 {
		t.Fatalf("err=%v hits=%d", err, f.hits)
	}
}

func TestContextCancel(t *testing.T) {
	f := newFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	now := fixtureUpdated
	_, err := newClient(f, &now).Snapshot(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

func TestDefaults(t *testing.T) {
	hc := &http.Client{}
	c := New("", hc, " ", nil)
	if c.url != DefaultURL || c.ua != DefaultUserAgent || hc.Timeout != 0 || c.hc.Timeout != requestTimeout {
		t.Fatalf("defaults: url=%q ua=%q", c.url, c.ua)
	}
	if !strings.HasPrefix(DefaultURL, "https://raw.githubusercontent.com/") {
		t.Fatal("unexpected default URL")
	}
}
