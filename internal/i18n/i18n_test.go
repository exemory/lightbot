package i18n

import (
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	cases := map[string]Lang{
		"uk": UK, "uk-UA": UK, "UK": UK, "ua": UK, "UA": UK, " uk_ua ": UK,
		"ru": RU, "ru_RU": RU, "RU-ru": RU,
		"en": EN, "en-GB": EN, "de": EN, "": EN, "garbage!!": EN, "-": EN, "ukr": EN, "be": EN,
	}
	for in, want := range cases {
		if got := Parse(in); got != want {
			t.Errorf("Parse(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeAndValid(t *testing.T) {
	for in, want := range map[string]Lang{"": EN, "en": EN, "uk": UK, "ru": RU, "UK": EN, "de": EN, "uk-UA": EN} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
	for _, l := range All {
		if !Valid(string(l)) {
			t.Errorf("Valid(%q) = false", l)
		}
	}
	for _, s := range []string{"", "ua", "UK", "en-GB", "x"} {
		if Valid(s) {
			t.Errorf("Valid(%q) = true", s)
		}
	}
	if Default != EN || len(All) != 3 || All[0] != EN || All[1] != UK || All[2] != RU {
		t.Fatalf("Default/All: %q %v", Default, All)
	}
	if T("xx") != T(EN) || UK.T() != T(UK) {
		t.Fatal("T fallback")
	}
}

// TestCatalogComplete asserts that no catalog entry is missing in any
// language: every string (and array element) non-empty, every format
// function set and producing non-empty text.
func TestCatalogComplete(t *testing.T) {
	for _, l := range All {
		c := reflect.ValueOf(*T(l))
		typ := c.Type()
		for i := 0; i < c.NumField(); i++ {
			f, name := c.Field(i), string(l)+"."+typ.Field(i).Name
			switch f.Kind() {
			case reflect.String:
				if strings.TrimSpace(f.String()) == "" {
					t.Errorf("%s is empty", name)
				}
			case reflect.Array:
				for j := 0; j < f.Len(); j++ {
					if strings.TrimSpace(f.Index(j).String()) == "" {
						t.Errorf("%s[%d] is empty", name, j)
					}
				}
			case reflect.Func:
				if f.IsNil() {
					t.Errorf("%s is nil", name)
					continue
				}
				args := make([]reflect.Value, f.Type().NumIn())
				for a := range args {
					args[a] = reflect.Zero(f.Type().In(a))
				}
				if out := f.Call(args); strings.TrimSpace(out[0].String()) == "" {
					t.Errorf("%s returns empty text", name)
				}
			default:
				t.Errorf("%s: unsupported field kind %s", name, f.Kind())
			}
		}
	}
}

// Translations must not silently fall back to English text.
func TestCatalogTranslated(t *testing.T) {
	enc := reflect.ValueOf(*T(EN))
	for _, l := range []Lang{UK, RU} {
		c := reflect.ValueOf(*T(l))
		for i := 0; i < c.NumField(); i++ {
			if c.Field(i).Kind() != reflect.String {
				continue
			}
			name := c.Type().Field(i).Name
			if c.Field(i).String() == enc.Field(i).String() {
				t.Errorf("%s.%s equals the English text", l, name)
			}
		}
	}
}

func TestWeekdays(t *testing.T) {
	want := map[Lang]string{
		EN: "Sun Mon Tue Wed Thu Fri Sat",
		UK: "Нд Пн Вт Ср Чт Пт Сб",
		RU: "Вс Пн Вт Ср Чт Пт Сб",
	}
	for l, w := range want {
		if got := strings.Join(T(l).Weekdays[:], " "); got != w {
			t.Errorf("%s weekdays %q, want %q", l, got, w)
		}
	}
}

func TestNativeNames(t *testing.T) {
	if T(EN).Name != "🇬🇧 English" || T(UK).Name != "🇺🇦 Українська" || T(RU).Name != "🇷🇺 Русский" {
		t.Fatal("native names")
	}
}

// Live keyboard labels must fit three in a row on a phone.
func TestButtonLabelsShort(t *testing.T) {
	const maxRunes = 13
	for _, l := range All {
		c := T(l)
		for _, s := range []string{c.BtnRefresh, c.BtnAddress, c.BtnQueue, c.BtnAlertsOn, c.BtnAlertsOff} {
			if n := len([]rune(s)); n > maxRunes {
				t.Errorf("%s button %q is %d runes (max %d)", l, s, n, maxRunes)
			}
		}
		if c.BtnAlertsOn == c.BtnAlertsOff {
			t.Errorf("%s alerts on/off labels are identical", l)
		}
	}
}
