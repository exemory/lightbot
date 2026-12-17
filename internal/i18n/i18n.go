// Package i18n holds the bot's UI languages and the catalog of every
// user-visible string the bot writes. It is pure (no I/O).
//
// Source data (DTEK banner, city/street/house names, outage kinds) is never
// translated and does not live here.
package i18n

import "strings"

// Lang is a supported UI language (an IETF primary language subtag).
type Lang string

// Supported languages.
const (
	EN Lang = "en"
	UK Lang = "uk"
	RU Lang = "ru"
)

// Default is the language used when nothing better is known.
const Default = EN

// All lists the supported languages in display order.
var All = []Lang{EN, UK, RU}

// QueueLookupURL is the DTEK page where users can look up their queue by
// address (the site itself is Ukrainian in every UI language).
const QueueLookupURL = "https://www.dtek-krem.com.ua/ua/shutdowns"

// Parse maps a Telegram language_code (IETF tag, any case, optional region
// suffix with "-" or "_") to a supported language; "ua" is accepted as an
// alias for Ukrainian. Empty or unsupported codes give EN.
func Parse(code string) Lang {
	code = strings.ToLower(strings.TrimSpace(code))
	if i := strings.IndexAny(code, "-_"); i >= 0 {
		code = code[:i]
	}
	switch code {
	case "uk", "ua":
		return UK
	case "ru":
		return RU
	}
	return EN
}

// Normalize returns the stored language, or EN when it is empty or unknown.
func Normalize(stored string) Lang {
	switch l := Lang(stored); l {
	case EN, UK, RU:
		return l
	}
	return Default
}

// Valid reports whether code is exactly one of the supported language codes.
func Valid(code string) bool {
	switch Lang(code) {
	case EN, UK, RU:
		return true
	}
	return false
}

// T returns the catalog of language l (EN for unknown values).
func T(l Lang) *Catalog {
	switch l {
	case UK:
		return &uk
	case RU:
		return &ru
	}
	return &en
}

// T returns the catalog of the language.
func (l Lang) T() *Catalog { return T(l) }
