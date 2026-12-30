package uaserial

import (
	"net/http"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/providertest"
)

func TestContract(t *testing.T) {
	ref := provider.TitleRef{Provider: "uaserial", Slug: filmSlug, Name: "Сам удома 1 / Один вдома 1 (1990)", URL: "https://uaserial.tv/movie-sam-udoma-1-odyn-vdoma4"}
	providertest.RunFilms(t, providertest.FilmCases{
		New:      func(c *http.Client) provider.FilmSite { return New(c) },
		Fixtures: FixtureTransport,
		Query:    searchQuery, EmptyQuery: emptyQuery,
		Card: provider.TitleCard{TitleRef: ref, Year: 1990, Rating: 7.8},
		Film: provider.Film{
			Info: provider.TitleInfo{TitleRef: ref, OriginalName: "Home Alone", Year: 1990, Rating: 7.8,
				Poster: "https://uaserial.tv/uploads/post_season_posters/s_20261228_121742_33b0349c.webp"},
			Sources: []provider.Source{{Kind: provider.KindMulti, Embed: "https://hdvbua.pro/embed/1693", Referer: ref.URL, Episode: 1}},
		},
		CardClass: "item__data",
	})
}

// Однойменні фільми різняться хвостом адреси, а серіалів у видачі бути не може.
func TestCardSlug(t *testing.T) {
	for href, want := range map[string]string{
		"/movie-shrek":              "movie-shrek",
		"/movie-moana/ab":           "movie-moana__ab",
		"/squid-game/season-1-aa":   "",
		"https://evil.test/movie-x": "",
		"/movie-x/../../etc":        "",
	} {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<div class="item"><a href="` + href + `"></a></div>`))
		if err != nil {
			t.Fatal(err)
		}
		got := card(doc.Find(".item")).Slug
		if got != want {
			t.Errorf("%s: слаг %q, очікував %q", href, got, want)
		}
		if got != "" && pagePath(got) != href {
			t.Errorf("%s: слаг веде на %s", href, pagePath(got))
		}
	}
}
