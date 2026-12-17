package bot

import (
	"sort"
	"strings"
	"unicode"
)

// MaxCandidates is the maximum number of choice buttons offered at once.
const MaxCandidates = 8

// namePrefixes are settlement/street type abbreviations ignored for matching.
var namePrefixes = map[string]bool{
	"м": true, "місто": true, "с": true, "село": true, "смт": true, "с-ще": true, "селище": true,
	"сел": true, "с-щ": true, "хутір": true, "х": true,
	"вул": true, "вулиця": true, "пров": true, "провулок": true, "просп": true, "проспект": true,
	"пр": true, "пр-т": true, "бул": true, "бульв": true, "бульвар": true, "пл": true, "площа": true,
	"туп": true, "тупик": true, "узв": true, "узвіз": true, "шосе": true, "наб": true, "набережна": true,
	"мкр": true, "мікрорайон": true, "проїзд": true, "в'їзд": true, "алея": true, "лінія": true,
}

var charFold = strings.NewReplacer(
	"ʼ", "'", "’", "'", "‘", "'", "`", "'", "´", "'", "ʻ", "'",
	"ґ", "г", "ё", "е", "ъ", "'",
	"«", " ", "»", " ", "\"", " ", "„", " ", "“", " ", "”", " ",
	"–", "-", "—", "-",
)

// NormalizeName folds a city/street name for matching: lowercase, unified
// apostrophes, ґ→г, ё→е, punctuation to spaces, and settlement/street type
// prefixes (м., с., смт, вул., пров. …) removed.
func NormalizeName(s string) string {
	s = charFold.Replace(strings.ToLower(s))
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '.' || r == ',' || r == '(' || r == ')' || r == ';' || r == ':':
			return ' '
		case unicode.IsSpace(r):
			return ' '
		}
		return r
	}, s)
	fields := strings.Fields(s)
	out := fields[:0]
	for _, f := range fields {
		if namePrefixes[f] {
			continue
		}
		out = append(out, f)
	}
	return strings.Join(out, " ")
}

// latinLookalikes maps lowercase Latin letters to the Cyrillic letters that
// look like them (in either case), for house numbers like "45A" vs "45А".
var latinLookalikes = strings.NewReplacer(
	"a", "а", "b", "в", "c", "с", "e", "е", "h", "н", "i", "і", "k", "к",
	"m", "м", "o", "о", "p", "р", "t", "т", "x", "х", "y", "у",
)

// NormalizeHouse folds a house number: lowercase, no spaces, Latin
// lookalikes to Cyrillic, "буд."/"б." prefix removed.
func NormalizeHouse(s string) string {
	s = charFold.Replace(strings.ToLower(strings.TrimSpace(s)))
	for _, p := range []string{"будинок", "буд.", "буд", "б."} {
		if strings.HasPrefix(s, p) {
			s = s[len(p):]
			break
		}
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	return latinLookalikes.Replace(s)
}

// Match ranks options against a free-text query: exact > prefix > word
// prefix > substring (on normalised names), shorter names first within a
// rank. It returns all matches in rank order; exact is the number of exact
// matches at the front.
func Match(query string, options []string, norm func(string) string) (matches []string, exact int) {
	q := norm(query)
	if q == "" {
		return nil, 0
	}
	type scored struct {
		s     string
		n     string
		score int
	}
	var res []scored
	for _, o := range options {
		n := norm(o)
		score := 0
		switch {
		case n == q:
			score = 4
		case strings.HasPrefix(n, q):
			score = 3
		case strings.Contains(" "+n, " "+q):
			score = 2
		case strings.Contains(n, q):
			score = 1
		}
		if score > 0 {
			res = append(res, scored{o, n, score})
		}
	}
	sort.SliceStable(res, func(i, j int) bool {
		a, b := res[i], res[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if len(a.n) != len(b.n) {
			return len(a.n) < len(b.n)
		}
		return a.s < b.s
	})
	matches = make([]string, len(res))
	for i, r := range res {
		matches[i] = r.s
		if r.score == 4 {
			exact++
		}
	}
	return matches, exact
}

// MatchHouse matches a house number: exact (normalised) first, then prefix
// matches ordered naturally ("1", "1А", "10", "100").
func MatchHouse(query string, houses []string) (matches []string, exact int) {
	q := NormalizeHouse(query)
	if q == "" {
		return nil, 0
	}
	var ex, pre []string
	for _, h := range houses {
		n := NormalizeHouse(h)
		switch {
		case n == q:
			ex = append(ex, h)
		case strings.HasPrefix(n, q):
			pre = append(pre, h)
		}
	}
	sort.Strings(ex)
	sort.SliceStable(pre, func(i, j int) bool { return houseLess(pre[i], pre[j]) })
	return append(ex, pre...), len(ex)
}

// houseLess orders house numbers by leading number, then lexically.
func houseLess(a, b string) bool {
	na, ra := leadingNumber(a)
	nb, rb := leadingNumber(b)
	if na != nb {
		return na < nb
	}
	return ra < rb
}

func leadingNumber(s string) (int, string) {
	n, i := 0, 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' && n < 1e6 {
		n = n*10 + int(s[i]-'0')
		i++
	}
	return n, s[i:]
}
