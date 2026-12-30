package filmsite

import (
	"errors"
	"testing"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider"
)

func TestWithYear(t *testing.T) {
	for _, tc := range []struct {
		name string
		year int
		want string
	}{{"Сам удома", 1990, "Сам удома (1990)"}, {"Дюна (2021)", 2021, "Дюна (2021)"}, {"Без року", 0, "Без року"}, {"", 2021, ""}} {
		if got := withYear(tc.name, tc.year); got != tc.want {
			t.Errorf("withYear(%q, %d) = %q", tc.name, tc.year, got)
		}
	}
}

// Субтитри — лише коли, крім них, нічого немає: вгадане «sub» сховало б озвучення.
func TestKindOf(t *testing.T) {
	for sound, want := range map[string]provider.Kind{
		"":                    provider.KindMulti,
		"Дубльований":         provider.KindMulti,
		"Субтитри | Pantheon": provider.KindSub,
		"Двоголосий закадровий, Субтитри": provider.KindMulti,
		"MVO | субтитри": provider.KindMulti,
	} {
		if got := kindOf(sound); got != want {
			t.Errorf("kindOf(%q) = %q, очікував %q", sound, got, want)
		}
	}
}

func TestEmbedURL(t *testing.T) {
	c := New(nil, Rules{Base: "https://site.test"})
	for raw, want := range map[string]string{
		"https://host.test/vod/1": "https://host.test/vod/1",
		"//host.test/vod/1":       "https://host.test/vod/1",
		"/embed/x":                "https://site.test/embed/x",
		"http://host.test/vod/1":  "",
		"javascript:alert(1)":     "",
		"https://u:p@host.test/1": "",
	} {
		got, err := c.embedURL(raw)
		if got != want || (want == "") != errors.Is(err, errs.ErrProvider) {
			t.Errorf("embedURL(%q) = %q, %v", raw, got, err)
		}
	}
}
