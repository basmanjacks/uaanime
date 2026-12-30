package filmsite

import (
	"errors"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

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

// Трейлер не можна видати за фільм, а зламану розмітку — за «фільму ще немає».
func TestTabFrame(t *testing.T) {
	const film, trailer = `<div class="b"><iframe src="film"></iframe></div>`, `<div class="b"><iframe src="trailer"></iframe></div>`
	for _, tc := range []struct {
		name, tabs, blocks, want string
		broken                   bool
	}{
		{name: "обидві вкладки", tabs: "<i>Онлайн</i><i>Трейлер</i>", blocks: film + trailer, want: "film"},
		{name: "трейлер першим", tabs: "<i>Трейлер</i><i>Онлайн</i>", blocks: trailer + film, want: "film"},
		{name: "лише трейлер", tabs: "<i>Трейлер</i>", blocks: trailer},
		{name: "блок фільму зник", tabs: "<i>Онлайн</i><i>Трейлер</i>", blocks: trailer, broken: true},
		{name: "вкладка трейлера зникла", tabs: "<i>Онлайн</i>", blocks: trailer + film, broken: true},
		{name: "вкладку перейменовано", tabs: "<i>Дивитися</i><i>Трейлер</i>", blocks: film + trailer, broken: true},
		{name: "порожній блок", tabs: "<i>Онлайн</i>", blocks: `<div class="b"></div>`, broken: true},
		{name: "вкладок немає", blocks: film, broken: true},
	} {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(tc.tabs + tc.blocks))
		if err != nil {
			t.Fatal(err)
		}
		got, err := TabFrame(doc.Find("i"), doc.Find(".b"), "Онлайн")
		if got != tc.want || errors.Is(err, errs.ErrProvider) != tc.broken {
			t.Errorf("%s: %q, %v", tc.name, got, err)
		}
	}
}
