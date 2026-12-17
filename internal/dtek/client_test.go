package dtek

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"lightbot/internal/schedule"
)

const fixtureToken = "tok-1&abc==" // csrf-token meta of testdata/shutdowns.html, unescaped

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeDTEK imitates the site: the page sets a session cookie; ajax requires
// that cookie plus the csrf header, otherwise it answers 400 like Yii does.
type fakeDTEK struct {
	t *testing.T

	mu           sync.Mutex
	page         func(hit int) (int, []byte)
	ajax         func(hit int, form url.Values) (int, string)
	pageHits     int
	ajaxHits     int
	session      int  // current session number (cookie value)
	sessionValid bool // set false to simulate expiry
	ajaxMethods  []string
	userAgents   []string
}

func newFake(t *testing.T) (*fakeDTEK, *httptest.Server) {
	f := &fakeDTEK{t: t}
	page := readFixture(t, "shutdowns.html")
	f.page = func(int) (int, []byte) { return 200, page }
	f.ajax = func(int, url.Values) (int, string) { return 200, `{"result":true}` }
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeDTEK) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.userAgents = append(f.userAgents, r.UserAgent())
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/ua/shutdowns":
		f.pageHits++
		f.session++
		f.sessionValid = true
		http.SetCookie(w, &http.Cookie{Name: "sess", Value: fmt.Sprint(f.session), Path: "/"})
		status, body := f.page(f.pageHits)
		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	case r.Method == http.MethodPost && r.URL.Path == "/ua/ajax":
		f.ajaxHits++
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		f.ajaxMethods = append(f.ajaxMethods, r.PostForm.Get("method"))
		c, err := r.Cookie("sess")
		if !f.sessionValid || err != nil || c.Value != fmt.Sprint(f.session) ||
			r.Header.Get("X-CSRF-Token") != fixtureToken ||
			r.Header.Get("X-Requested-With") != "XMLHttpRequest" ||
			!strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			http.Error(w, "Bad Request: unable to verify your data submission", 400)
			return
		}
		status, body := f.ajax(f.ajaxHits, r.PostForm)
		w.Header().Set("Content-Type", "application/json; charset=UTF-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeDTEK) counts() (page, ajax int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pageHits, f.ajaxHits
}

func newTestClient(srv *httptest.Server) *Client {
	c := New(srv.URL+"/", srv.Client(), "lightbot/test (+telegram bot)", nil)
	c.backoff = func(int) time.Duration { return 0 }
	return c
}

func kyiv(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, schedule.Kyiv)
}

func slotsString(s [schedule.SlotsPerDay]schedule.State) string {
	var b strings.Builder
	for _, st := range s {
		b.WriteByte(".?x"[st])
	}
	return b.String()
}

func TestParsePageFixture(t *testing.T) {
	p, err := parsePage(readFixture(t, "shutdowns.html"))
	if err != nil {
		t.Fatal(err)
	}
	if p.csrf != fixtureToken || p.ajaxURL != "/ua/ajax" {
		t.Fatalf("meta: csrf=%q ajax=%q", p.csrf, p.ajaxURL)
	}
	if len(p.streets) != 3 || len(p.streets["с. Пусте"]) != 0 ||
		p.streets["м. Біла Церква"][1] != `вул. "Лесі" Українки` {
		t.Fatalf("streets: %#v", p.streets)
	}
	if p.fact == nil || p.fact.Update != "15.12.2026 16:06" {
		t.Fatalf("fact: %+v", p.fact)
	}
	fact := convertFact(*p.fact)
	g11 := fact["GPV1.1"]
	if len(g11) != 2 || !g11[0].Date.Equal(kyiv(2026, 12, 15, 0, 0)) || !g11[1].Date.Equal(kyiv(2026, 12, 16, 0, 0)) {
		t.Fatalf("GPV1.1 days: %+v", g11)
	}
	want := "............" + "xxxxxxxx" + "x." + "........" + ".x" + "xxxxxxxxxxxx" + ".." + "??"
	if got := slotsString(g11[0].Slots); got != want {
		t.Fatalf("GPV1.1 today\n got %s\nwant %s", got, want)
	}
	if got := slotsString(fact["GPV4.2"][0].Slots); got != "...?"+strings.Repeat(".", 44) {
		t.Fatalf("GPV4.2: %s", got)
	}
	if got := fact["GPV6.2"]; len(got) != 1 || !got[0].AllOn() {
		t.Fatalf("PHP [] group must be an all-on day: %+v", got)
	}
	preset := convertPreset(*p.preset)
	if got := slotsString(preset["GPV1.1"][0]); got != "??"+strings.Repeat(".", 46) {
		t.Fatalf("preset Monday: %s", got)
	}
	if got := slotsString(preset["GPV1.1"][2]); got != "........???."+strings.Repeat(".", 36) {
		t.Fatalf("preset Wednesday: %s", got)
	}
	if _, ok := preset["GPV4.2"]; !ok {
		t.Fatal("preset group with [] must exist")
	}
}

func TestParsePageBlocked(t *testing.T) {
	for name, body := range map[string][]byte{
		"incapsula":   readFixture(t, "incapsula.html"),
		"no schedule": []byte(`<html><head><meta name="csrf-token" content="x"></head><body>maintenance</body></html>`),
	} {
		if _, err := parsePage(body); !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: err = %v, want ErrBlocked", name, err)
		}
	}
	// Schedule present but no csrf: parse error, not blocked.
	if _, err := parsePage([]byte(`<script>DisconSchedule.fact = {"data":{}}</script>`)); err == nil || errors.Is(err, ErrBlocked) {
		t.Errorf("missing csrf: %v", err)
	}
}

func TestExtractAssignment(t *testing.T) {
	tests := []struct {
		name, body, key, want string
		found, wantErr        bool
	}{
		{"simple", `DisconSchedule.fact = {"a":1}`, "fact", `{"a":1}`, true, false},
		{"no spaces", `DisconSchedule.fact={"a":[1,2]}` + "\nDisconSchedule.x = 1", "fact", `{"a":[1,2]}`, true, false},
		{"skips comparison", `if (DisconSchedule.fact == null) {}` + "\n" + `DisconSchedule.fact = {"b":2}`, "fact", `{"b":2}`, true, false},
		{"skips longer ident", `DisconSchedule.factory = {"no":1}` + "\n" + `DisconSchedule.fact = []`, "fact", `[]`, true, false},
		{"skips prefixed", `myDisconSchedule.fact = {"no":1}`, "fact", ``, false, false},
		{"braces in strings", `DisconSchedule.streets = {"a}":["{b"]} trailing`, "streets", `{"a}":["{b"]}`, true, false},
		{"bool", `DisconSchedule.showCurOutage = true`, "showCurOutage", `true`, true, false},
		{"absent", `nothing here`, "fact", ``, false, false},
		{"broken json", `DisconSchedule.fact = {"a":`, "fact", ``, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, found, err := extractAssignment(tt.body, tt.key)
			if found != tt.found || (err != nil) != tt.wantErr || (err == nil && string(raw) != tt.want) {
				t.Fatalf("got %q found=%v err=%v; want %q found=%v err=%v", raw, found, err, tt.want, tt.found, tt.wantErr)
			}
		})
	}
}

func TestPHPEmptyCollections(t *testing.T) {
	var f factJSON
	if ok, err := decodeOptional([]byte(`{"data":[],"update":"15.12.2026 16:06"}`), &f); err != nil || !ok {
		t.Fatalf("fact with [] data: %v %v", ok, err)
	}
	if got := convertFact(f); len(got) != 0 {
		t.Fatalf("expected empty fact, got %v", got)
	}
	// Regression: an empty-string / false / string "today" must not fail the
	// whole fact decode (it used to be a json.Number).
	for _, today := range []string{`""`, `false`, `"1797285600"`, `1797285600`, `null`} {
		var f2 factJSON
		raw := `{"data":{"1797285600":{"GPV1.1":{"1":"no"}}},"update":"15.12.2026 16:06","today":` + today + `}`
		if ok, err := decodeOptional([]byte(raw), &f2); err != nil || !ok || len(convertFact(f2)) != 1 {
			t.Errorf("fact with today=%s: ok=%v err=%v", today, ok, err)
		}
	}
	var p presetJSON
	if ok, err := decodeOptional([]byte(`[]`), &p); err != nil || ok {
		t.Fatalf("[] preset must be 'absent': %v %v", ok, err)
	}
	var h objMap[houseJSON]
	if err := h.UnmarshalJSON([]byte(`[]`)); err != nil || len(h) != 0 {
		t.Fatalf("houses []: %v %v", h, err)
	}
	var l stringList
	for in, want := range map[string]int{`null`: 0, `[]`: 0, `["GPV1.1"]`: 1, `{"0":"GPV1.1","1":"GPV2.1"}`: 2, `"GPV3.1"`: 1, `""`: 0} {
		if err := l.UnmarshalJSON([]byte(in)); err != nil || len(l) != want {
			t.Errorf("stringList(%s) = %v, %v", in, l, err)
		}
	}
}

func TestSnapshotBootstrapThenPoll(t *testing.T) {
	f, srv := newFake(t)
	newFact := `{"data":{"1797285600":{"GPV1.1":{"1":"no"}}},"update":"15.12.2026 17:30","today":1797285600}`
	f.ajax = func(hit int, form url.Values) (int, string) {
		if form.Get("method") != "checkDisconUpdate" {
			t.Errorf("method = %q", form.Get("method"))
		}
		switch hit {
		case 1:
			if form.Get("update") != "15.12.2026 16:06" {
				t.Errorf("update = %q", form.Get("update"))
			}
			return 200, `{"result":true,"showTableSchedule":true}`
		default:
			return 200, `{"result":true,"fact":` + newFact + `,"preset":[]}`
		}
	}
	c := newTestClient(srv)
	ctx := context.Background()

	s1, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !s1.UpdatedAt.Equal(kyiv(2026, 12, 15, 16, 6)) || len(s1.Fact["GPV1.1"]) != 2 || len(s1.Preset) != 2 {
		t.Fatalf("s1: updated=%v fact=%d preset=%d", s1.UpdatedAt, len(s1.Fact["GPV1.1"]), len(s1.Preset))
	}
	days := s1.Days([]schedule.Group{"GPV1.1", "GPV4.2"}, kyiv(2026, 12, 15, 12, 0), 2)
	if !days[0].IsFact() || days[0].Slots[3] != schedule.Maybe || days[0].Slots[12] != schedule.Off {
		t.Fatalf("union day: %s", slotsString(days[0].Slots))
	}

	s2, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !s2.UpdatedAt.Equal(s1.UpdatedAt) || len(s2.Fact["GPV1.1"]) != 2 {
		t.Fatalf("no-update poll must keep snapshot: %+v", s2.UpdatedAt)
	}

	s3, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !s3.UpdatedAt.Equal(kyiv(2026, 12, 15, 17, 30)) || len(s3.Fact["GPV1.1"]) != 1 || s3.Fact["GPV1.1"][0].Slots[0] != schedule.Off {
		t.Fatalf("s3 not updated: %v %+v", s3.UpdatedAt, s3.Fact)
	}
	if len(s3.Preset) != 2 {
		t.Fatal("preset [] in poll must keep previous preset")
	}
	// Next poll sends the new update stamp.
	f.ajax = func(_ int, form url.Values) (int, string) {
		if form.Get("update") != "15.12.2026 17:30" {
			t.Errorf("update = %q", form.Get("update"))
		}
		return 200, `{"result":true}`
	}
	if _, err := c.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if p, a := f.counts(); p != 1 || a != 3 {
		t.Fatalf("hits: page=%d ajax=%d", p, a)
	}
	for _, ua := range f.userAgents {
		if ua != "lightbot/test (+telegram bot)" {
			t.Fatalf("user agent %q", ua)
		}
	}
}

func TestSnapshotSessionExpiry(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(srv)
	ctx := context.Background()
	if _, err := c.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.sessionValid = false // server forgot the session -> ajax 400
	f.mu.Unlock()
	s, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Fact) == 0 {
		t.Fatal("expected page snapshot after re-bootstrap")
	}
	if p, a := f.counts(); p != 2 || a != 1 {
		t.Fatalf("hits: page=%d ajax=%d", p, a)
	}
	// Session works again afterwards.
	if _, err := c.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if p, a := f.counts(); p != 2 || a != 2 {
		t.Fatalf("hits after: page=%d ajax=%d", p, a)
	}
}

const homeNumResp = `{"result":true,"data":{"45А":{"sub_type":"Аварійні ремонтні роботи","start_date":"10:03 15.12.2026","end_date":"20:00 15.12.2026","type":"2","sub_type_reason":["GPV4.2","GPV5.2"],"voluntarily":null,"cek":null},"18":{"sub_type":"Стабілізаційне відключення (Згідно графіку погодинних відключень)","start_date":"15:34 15.12.2026","end_date":"22:00 15.12.2026","type":"2","sub_type_reason":["GPV1.1"],"voluntarily":null,"cek":null},"20":{"sub_type":"","start_date":"","end_date":"","type":"","sub_type_reason":["GPV1.1"],"voluntarily":null,"cek":null}},"showCurOutageParam":true,"showCurSchedule":true,"showTableSchedule":true,"showTablePlan":false,"showTableFact":true,"showUserGroup":true,"updateTimestamp":"16:36 15.12.2026"}`

func TestHouses(t *testing.T) {
	f, srv := newFake(t)
	f.ajax = func(_ int, form url.Values) (int, string) {
		want := map[string]string{
			"method": "getHomeNum", "data[0][name]": "city", "data[0][value]": "м. Біла Церква",
			"data[1][name]": "street", "data[1][value]": "вул. Чорних Запорожців",
			"data[2][name]": "updateFact", "data[2][value]": "15.12.2026 16:06",
		}
		for k, v := range want {
			if form.Get(k) != v {
				t.Errorf("form[%s] = %q, want %q", k, form.Get(k), v)
			}
		}
		return 200, homeNumResp
	}
	c := newTestClient(srv)
	houses, err := c.Houses(context.Background(), "м. Біла Церква", "вул. Чорних Запорожців")
	if err != nil {
		t.Fatal(err)
	}
	if len(houses) != 3 {
		t.Fatalf("houses: %+v", houses)
	}
	h := houses["45А"]
	if len(h.Groups) != 2 || h.Groups[0] != "GPV4.2" || h.Groups[1] != "GPV5.2" {
		t.Errorf("groups: %v", h.Groups)
	}
	if h.Current.Kind != "Аварійні ремонтні роботи" || !h.Current.From.Equal(kyiv(2026, 12, 15, 10, 3)) ||
		!h.Current.To.Equal(kyiv(2026, 12, 15, 20, 0)) || !h.Current.Emergency() {
		t.Errorf("outage: %+v", h.Current)
	}
	if !houses["18"].Current.Scheduled() || houses["18"].Current.Emergency() {
		t.Errorf("18: %+v", houses["18"].Current)
	}
	if !houses["20"].Current.IsZero() {
		t.Errorf("20 should have no outage: %+v", houses["20"].Current)
	}
}

func TestHousesUpdatesSnapshotFromStaleFact(t *testing.T) {
	f, srv := newFake(t)
	f.ajax = func(int, url.Values) (int, string) {
		return 200, strings.Replace(homeNumResp, `"updateTimestamp"`,
			`"fact":{"data":{"1797285600":{"GPV4.2":{"5":"no"}}},"update":"15.12.2026 18:00"},"updateTimestamp"`, 1)
	}
	c := newTestClient(srv)
	if _, err := c.Houses(context.Background(), "м. Біла Церква", "вул. Чорних Запорожців"); err != nil {
		t.Fatal(err)
	}
	f.ajax = func(int, url.Values) (int, string) { return 200, `{"result":true}` }
	s, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !s.UpdatedAt.Equal(kyiv(2026, 12, 15, 18, 0)) {
		t.Fatalf("snapshot not updated from getHomeNum: %v", s.UpdatedAt)
	}
}

func TestHousesNotFound(t *testing.T) {
	f, srv := newFake(t)
	f.ajax = func(int, url.Values) (int, string) { return 200, `{"result":true,"data":[]}` }
	c := newTestClient(srv)
	if _, err := c.Houses(context.Background(), "x", "y"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty data: %v", err)
	}
	f.ajax = func(int, url.Values) (int, string) { return 200, `{"result":false}` }
	if _, err := c.Houses(context.Background(), "x", "y"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("result false: %v", err)
	}
	// result:false triggers exactly one re-bootstrap + one retry.
	if p, a := f.counts(); p != 2 || a != 3 {
		t.Fatalf("hits: page=%d ajax=%d", p, a)
	}
}

func TestHousesRebootstrapOnExpiredSession(t *testing.T) {
	f, srv := newFake(t)
	f.ajax = func(int, url.Values) (int, string) { return 200, homeNumResp }
	c := newTestClient(srv)
	ctx := context.Background()
	if _, err := c.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.sessionValid = false
	f.mu.Unlock()
	houses, err := c.Houses(ctx, "м. Біла Церква", "вул. Чорних Запорожців")
	if err != nil || len(houses) != 3 {
		t.Fatalf("houses=%v err=%v", houses, err)
	}
	if p, a := f.counts(); p != 2 || a != 2 {
		t.Fatalf("hits: page=%d ajax=%d", p, a)
	}
}

func TestBlockedChallenge(t *testing.T) {
	f, srv := newFake(t)
	challenge := readFixture(t, "incapsula.html")
	f.page = func(int) (int, []byte) { return 200, challenge }
	c := newTestClient(srv)
	ctx := context.Background()
	if _, err := c.Snapshot(ctx); !errors.Is(err, ErrBlocked) {
		t.Errorf("Snapshot: %v", err)
	}
	if _, err := c.Cities(ctx); !errors.Is(err, ErrBlocked) {
		t.Errorf("Cities: %v", err)
	}
	if _, err := c.Houses(ctx, "a", "b"); !errors.Is(err, ErrBlocked) {
		t.Errorf("Houses: %v", err)
	}
	// Challenge served with 403 as well.
	f.page = func(int) (int, []byte) { return 403, challenge }
	if _, err := c.Snapshot(ctx); !errors.Is(err, ErrBlocked) {
		t.Errorf("Snapshot 403: %v", err)
	}
	// No retries/hammering on a challenge: one page GET per call.
	if p, _ := f.counts(); p != 4 {
		t.Errorf("page hits = %d, want 4", p)
	}
}

func TestBlockedAjaxNonJSON(t *testing.T) {
	f, srv := newFake(t)
	f.ajax = func(int, url.Values) (int, string) {
		return 200, `<html><script src="/_Incapsula_Resource?x=1"></script></html>`
	}
	c := newTestClient(srv)
	if _, err := c.Houses(context.Background(), "a", "b"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("challenge ajax: %v", err)
	}
	f.ajax = func(int, url.Values) (int, string) { return 200, `<!doctype html><p>oops</p>` }
	if _, err := c.Houses(context.Background(), "a", "b"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("html ajax: %v", err)
	}
}

func TestStreetsAndCities(t *testing.T) {
	f, srv := newFake(t)
	f.ajax = func(_ int, form url.Values) (int, string) {
		if form.Get("method") != "getStreets" {
			t.Errorf("method %q", form.Get("method"))
		}
		return 200, `{"result":true,"streets":{"с. Нове":["вул. Перша"],"м. Біла Церква":["вул. Чорних Запорожців"]}}`
	}
	c := newTestClient(srv)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	cities, err := c.Cities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cities, "|") != "м. Біла Церква|с. Гореничі|с. Пусте" {
		t.Fatalf("cities: %v", cities)
	}
	streets, err := c.Streets(ctx, "с. Гореничі")
	if err != nil || len(streets) != 3 || streets[0] != "Без вулиці" {
		t.Fatalf("streets: %v %v", streets, err)
	}
	streets[0] = "mutated"
	if again, _ := c.Streets(ctx, "с. Гореничі"); again[0] != "Без вулиці" {
		t.Fatal("Streets must return a copy")
	}
	if _, err := c.Streets(ctx, "м. Атлантида"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown city: %v", err)
	}
	if _, a := f.counts(); a != 0 {
		t.Fatalf("streets should come from the page, ajax hits = %d", a)
	}

	// After a day, getStreets refreshes the directory.
	now = now.Add(25 * time.Hour)
	cities, err = c.Cities(ctx)
	if err != nil || strings.Join(cities, "|") != "м. Біла Церква|с. Нове" {
		t.Fatalf("refreshed cities: %v %v", cities, err)
	}
	// A failed refresh keeps the cached directory.
	now = now.Add(25 * time.Hour)
	f.ajax = func(int, url.Values) (int, string) { return 500, `oops` }
	if cities, err = c.Cities(ctx); err != nil || len(cities) != 2 {
		t.Fatalf("cached cities on failure: %v %v", cities, err)
	}
}

func TestTransientRetries(t *testing.T) {
	f, srv := newFake(t)
	page := readFixture(t, "shutdowns.html")
	f.page = func(hit int) (int, []byte) {
		if hit <= 2 {
			return 503, []byte("busy")
		}
		return 200, page
	}
	c := newTestClient(srv)
	if _, err := c.Snapshot(context.Background()); err != nil {
		t.Fatalf("should succeed on 3rd attempt: %v", err)
	}
	f.page = func(int) (int, []byte) { return 502, []byte("bad gateway") }
	c2 := newTestClient(srv)
	before, _ := f.counts()
	_, err := c2.Snapshot(context.Background())
	if err == nil || errors.Is(err, ErrBlocked) {
		t.Fatalf("persistent 502: %v", err)
	}
	if after, _ := f.counts(); after-before != 1+maxRetries {
		t.Fatalf("attempts = %d, want %d", after-before, 1+maxRetries)
	}
	f.page = func(int) (int, []byte) { return 429, []byte("slow down") }
	if _, err := newTestClient(srv).Snapshot(context.Background()); !errors.Is(err, ErrBlocked) {
		t.Fatalf("persistent 429 should be ErrBlocked: %v", err)
	}
}

func TestBodySizeLimit(t *testing.T) {
	f, srv := newFake(t)
	huge := []byte(strings.Repeat("a", maxBodySize+10))
	f.page = func(int) (int, []byte) { return 200, huge }
	c := newTestClient(srv)
	if _, err := c.Snapshot(context.Background()); !errors.Is(err, errTooLarge) {
		t.Fatalf("err = %v", err)
	}
	if p, _ := f.counts(); p != 1 {
		t.Fatalf("too-large response must not be retried, hits = %d", p)
	}
}

func TestContextCancel(t *testing.T) {
	f, srv := newFake(t)
	f.page = func(int) (int, []byte) { return 503, nil }
	c := newTestClient(srv)
	c.backoff = func(int) time.Duration { return time.Hour }
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Snapshot(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestConcurrentUse(t *testing.T) {
	f, srv := newFake(t)
	f.ajax = func(_ int, form url.Values) (int, string) {
		if form.Get("method") == "getHomeNum" {
			return 200, homeNumResp
		}
		return 200, `{"result":true}`
	}
	c := newTestClient(srv)
	var wg sync.WaitGroup
	errs := make(chan error, 30)
	for i := 0; i < 10; i++ {
		wg.Add(3)
		go func() { defer wg.Done(); _, err := c.Snapshot(context.Background()); errs <- err }()
		go func() { defer wg.Done(); _, err := c.Houses(context.Background(), "a", "b"); errs <- err }()
		go func() { defer wg.Done(); _, err := c.Cities(context.Background()); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if p, _ := f.counts(); p != 1 {
		t.Fatalf("page hits = %d, want 1", p)
	}
}

func TestNewDoesNotMutateClient(t *testing.T) {
	hc := &http.Client{}
	c := New("", hc, "", nil)
	if hc.Jar != nil || hc.Timeout != 0 {
		t.Fatal("caller's http.Client was mutated")
	}
	if c.hc.Jar == nil || c.hc.Timeout != requestTimeout || c.ua != DefaultUserAgent || c.base != DefaultBaseURL {
		t.Fatalf("defaults not applied: %+v", c)
	}
	if ajaxPathFrom("https://evil.example/x/ajax") != "/x/ajax" || ajaxPathFrom("") != defaultAjaxPath {
		t.Fatal("ajaxPathFrom")
	}
}

func TestSnapshotResultFalseMeansNothingNew(t *testing.T) {
	f, srv := newFake(t)
	f.ajax = func(int, url.Values) (int, string) { return 200, `{"result":false}` }
	c := newTestClient(srv)
	ctx := context.Background()
	s1, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		s, err := c.Snapshot(ctx)
		if err != nil {
			t.Fatalf("poll %d: %v", i, err)
		}
		if !s.UpdatedAt.Equal(s1.UpdatedAt) || len(s.Fact) != len(s1.Fact) {
			t.Fatalf("poll %d must keep the last snapshot", i)
		}
	}
	// result:false must not be treated as session expiry: no page re-fetch.
	if p, a := f.counts(); p != 1 || a != 2 {
		t.Fatalf("hits: page=%d ajax=%d, want 1/2", p, a)
	}
}

func TestSnapshotNonJSONRebootstrapsAndChallengeBlocks(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(srv)
	ctx := context.Background()
	if _, err := c.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	// Non-JSON body => session expiry => one page re-bootstrap.
	f.ajax = func(int, url.Values) (int, string) { return 200, `<!doctype html><p>oops</p>` }
	if _, err := c.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if p, a := f.counts(); p != 2 || a != 1 {
		t.Fatalf("hits: page=%d ajax=%d, want 2/1", p, a)
	}
	// Challenge on ajax and on the page => ErrBlocked.
	challenge := readFixture(t, "incapsula.html")
	f.ajax = func(int, url.Values) (int, string) { return 200, string(challenge) }
	f.mu.Lock()
	f.page = func(int) (int, []byte) { return 200, challenge }
	f.mu.Unlock()
	if _, err := c.Snapshot(ctx); !errors.Is(err, ErrBlocked) {
		t.Fatalf("want ErrBlocked, got %v", err)
	}
}
