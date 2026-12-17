package dtek

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"lightbot/internal/schedule"
)

const (
	updateLayout = "02.01.2006 15:04" // fact.update
	outageLayout = "15:04 02.01.2006" // getHomeNum start_date/end_date
)

// isEmptyJSON reports whether raw is absent, null, "", [] or {}.
func isEmptyJSON(raw []byte) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", "null", "[]", "{}", `""`, "false":
		return true
	}
	return false
}

// objMap is a JSON object that tolerates PHP's habit of encoding empty (or
// sequential) associative arrays as JSON arrays: [] becomes an empty map and
// [a,b] becomes {"0":a,"1":b}.
type objMap[V any] map[string]V

func (m *objMap[V]) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case bytes.Equal(b, []byte("null")):
		*m = nil
		return nil
	case len(b) > 0 && b[0] == '[':
		var arr []V
		if err := json.Unmarshal(b, &arr); err != nil {
			return err
		}
		out := make(objMap[V], len(arr))
		for i, v := range arr {
			out[strconv.Itoa(i)] = v
		}
		*m = out
		return nil
	}
	var raw map[string]V
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*m = raw
	return nil
}

// stringList accepts ["a","b"], {"0":"a","1":"b"}, a single "a", or null.
type stringList []string

func (l *stringList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*l = nil
		return nil
	}
	switch b[0] {
	case '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s == "" {
			*l = nil
		} else {
			*l = stringList{s}
		}
		return nil
	case '{':
		var m map[string]string
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, ea := strconv.Atoi(keys[i])
			c, ec := strconv.Atoi(keys[j])
			if ea == nil && ec == nil {
				return a < c
			}
			return keys[i] < keys[j]
		})
		out := make(stringList, 0, len(keys))
		for _, k := range keys {
			out = append(out, m[k])
		}
		*l = out
		return nil
	}
	var arr []string
	if err := json.Unmarshal(b, &arr); err != nil {
		return err
	}
	*l = arr
	return nil
}

// hourGrid is group -> (day key) -> hour "1".."24" -> state.
type hourGrid = objMap[objMap[objMap[string]]]

type factJSON struct {
	Data   hourGrid        `json:"data"`
	Update string          `json:"update"`
	Today  json.RawMessage `json:"today"` // unused; raw so "", false or a string never fail the decode
}

type presetJSON struct {
	Data       hourGrid       `json:"data"`
	SchNames   objMap[string] `json:"sch_names"`
	UpdateFact string         `json:"updateFact"`
}

type houseJSON struct {
	SubType       string     `json:"sub_type"`
	StartDate     string     `json:"start_date"`
	EndDate       string     `json:"end_date"`
	SubTypeReason stringList `json:"sub_type_reason"`
}

// decodeOptional decodes raw into v unless it is empty-ish (absent, null, []).
// It reports whether anything was decoded.
func decodeOptional(raw json.RawMessage, v any) (bool, error) {
	if isEmptyJSON(raw) {
		return false, nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false, err
	}
	return true, nil
}

// ParseSchedule decodes DTEK's `DisconSchedule.fact` and `.preset` JSON
// payloads (as embedded in the site, also republished verbatim by community
// mirrors) into a snapshot. Empty-ish payloads (absent, null, []) are
// tolerated; UpdatedAt is fact.update (zero when there is no fact).
// FetchedAt is left for the caller.
func ParseSchedule(factRaw, presetRaw json.RawMessage) (schedule.Snapshot, error) {
	var snap schedule.Snapshot
	var f factJSON
	if ok, err := decodeOptional(factRaw, &f); err != nil {
		return schedule.Snapshot{}, fmt.Errorf("dtek: fact: %w", err)
	} else if ok {
		updated, err := parseKyiv(updateLayout, f.Update)
		if err != nil {
			return schedule.Snapshot{}, fmt.Errorf("dtek: fact.update %q: %w", f.Update, err)
		}
		snap.Fact = convertFact(f)
		snap.UpdatedAt = updated
	}
	var p presetJSON
	if ok, err := decodeOptional(presetRaw, &p); err != nil {
		return schedule.Snapshot{}, fmt.Errorf("dtek: preset: %w", err)
	} else if ok {
		snap.Preset = convertPreset(p)
	}
	return snap, nil
}

func parseKyiv(layout, s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	return time.ParseInLocation(layout, s, schedule.Kyiv)
}

// convertFact turns fact.data (unix-midnight -> group -> hours) into
// per-group days sorted by date.
func convertFact(f factJSON) map[schedule.Group][]schedule.Day {
	out := make(map[schedule.Group][]schedule.Day)
	for tsKey, groups := range f.Data {
		ts, err := strconv.ParseInt(strings.TrimSpace(tsKey), 10, 64)
		if err != nil {
			continue
		}
		date := schedule.Midnight(time.Unix(ts, 0))
		for g, hours := range groups {
			out[schedule.Group(g)] = append(out[schedule.Group(g)], schedule.Day{
				Date:  date,
				Slots: schedule.SlotsFromHours(hours),
			})
		}
	}
	for g := range out {
		days := out[g]
		sort.Slice(days, func(i, j int) bool { return days[i].Date.Before(days[j].Date) })
	}
	return out
}

// convertPreset turns preset.data (group -> weekday "1".."7" -> hours) into
// weekly half-hour grids (index 0 = Monday).
func convertPreset(p presetJSON) map[schedule.Group][7][schedule.SlotsPerDay]schedule.State {
	out := make(map[schedule.Group][7][schedule.SlotsPerDay]schedule.State)
	for g, days := range p.Data {
		var week [7][schedule.SlotsPerDay]schedule.State
		for wdKey, hours := range days {
			wd, err := strconv.Atoi(strings.TrimSpace(wdKey))
			if err != nil || wd < 1 || wd > 7 {
				continue
			}
			week[wd-1] = schedule.SlotsFromHours(hours)
		}
		out[schedule.Group(g)] = week
	}
	return out
}

func convertHouses(data objMap[houseJSON]) map[string]schedule.House {
	out := make(map[string]schedule.House, len(data))
	for num, h := range data {
		house := schedule.House{Number: num}
		for _, g := range h.SubTypeReason {
			if g = strings.TrimSpace(g); g != "" {
				house.Groups = append(house.Groups, schedule.Group(g))
			}
		}
		house.Current.Kind = strings.TrimSpace(h.SubType)
		house.Current.From, _ = parseKyiv(outageLayout, h.StartDate)
		house.Current.To, _ = parseKyiv(outageLayout, h.EndDate)
		out[num] = house
	}
	return out
}

// page is the data extracted from GET /ua/shutdowns.
type page struct {
	csrf    string
	ajaxURL string
	streets map[string][]string // nil when absent
	fact    *factJSON
	preset  *presetJSON // nil when absent
}

var (
	errNoSchedule = errors.New("dtek: page has no DisconSchedule data")
	metaTagRe     = regexp.MustCompile(`(?is)<meta\s[^>]*>`)
	attrRe        = regexp.MustCompile(`(?is)([a-z_:\-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
)

// isChallenge reports whether body looks like an anti-bot challenge page.
func isChallenge(body []byte) bool {
	return bytes.Contains(body, []byte("_Incapsula_Resource"))
}

// metaContents returns name -> content for all <meta name=... content=...>.
func metaContents(body string) map[string]string {
	out := make(map[string]string)
	for _, tag := range metaTagRe.FindAllString(body, -1) {
		var name, content string
		var hasContent bool
		for _, m := range attrRe.FindAllStringSubmatch(tag, -1) {
			val := m[2] + m[3] + m[4]
			switch strings.ToLower(m[1]) {
			case "name":
				name = val
			case "content":
				content, hasContent = val, true
			}
		}
		if name != "" && hasContent {
			out[strings.ToLower(name)] = html.UnescapeString(content)
		}
	}
	return out
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// extractAssignment finds `DisconSchedule.<name> = <json>` in body and
// decodes exactly one JSON value at that offset. found is false when no such
// assignment exists.
func extractAssignment(body, name string) (raw json.RawMessage, found bool, err error) {
	needle := "DisconSchedule." + name
	for off := 0; off < len(body); {
		i := strings.Index(body[off:], needle)
		if i < 0 {
			return nil, false, nil
		}
		i += off
		j := i + len(needle)
		off = j
		if i > 0 && isIdentByte(body[i-1]) {
			continue
		}
		if j < len(body) && isIdentByte(body[j]) {
			continue // e.g. DisconSchedule.streetsX
		}
		k := j
		for k < len(body) && (body[k] == ' ' || body[k] == '\t') {
			k++
		}
		if k >= len(body) || body[k] != '=' || (k+1 < len(body) && body[k+1] == '=') {
			continue // comparison, not assignment
		}
		k++
		dec := json.NewDecoder(strings.NewReader(body[k:]))
		if err := dec.Decode(&raw); err != nil {
			return nil, true, fmt.Errorf("dtek: decode DisconSchedule.%s: %w", name, err)
		}
		return raw, true, nil
	}
	return nil, false, nil
}

// parsePage extracts session metadata and schedule data from the HTML page.
// It returns ErrBlocked for challenge pages and pages without schedule data.
func parsePage(body []byte) (page, error) {
	if isChallenge(body) || !bytes.Contains(body, []byte("DisconSchedule.")) {
		return page{}, fmt.Errorf("%w: %w", ErrBlocked, errNoSchedule)
	}
	s := string(body)
	meta := metaContents(s)
	p := page{csrf: meta["csrf-token"], ajaxURL: meta["ajaxurl"]}
	if p.csrf == "" {
		return page{}, errors.New("dtek: page has no csrf-token meta")
	}

	raw, found, err := extractAssignment(s, "fact")
	if err != nil {
		return page{}, err
	}
	if !found {
		return page{}, fmt.Errorf("dtek: %w (fact)", errNoSchedule)
	}
	var f factJSON
	if _, err := decodeOptional(raw, &f); err != nil {
		return page{}, fmt.Errorf("dtek: fact: %w", err)
	}
	p.fact = &f

	if raw, found, err = extractAssignment(s, "preset"); err != nil {
		return page{}, err
	} else if found {
		var pr presetJSON
		if ok, err := decodeOptional(raw, &pr); err != nil {
			return page{}, fmt.Errorf("dtek: preset: %w", err)
		} else if ok {
			p.preset = &pr
		}
	}

	if raw, found, err = extractAssignment(s, "streets"); err != nil {
		return page{}, err
	} else if found {
		var st objMap[stringList]
		if _, err := decodeOptional(raw, &st); err != nil {
			return page{}, fmt.Errorf("dtek: streets: %w", err)
		}
		p.streets = toStreets(st)
	}
	return p, nil
}

func toStreets(st objMap[stringList]) map[string][]string {
	out := make(map[string][]string, len(st))
	for city, streets := range st {
		out[city] = []string(streets)
	}
	return out
}
