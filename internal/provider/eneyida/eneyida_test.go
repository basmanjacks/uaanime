package eneyida

import (
	"net/http"
	"testing"

	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/providertest"
)

func TestContract(t *testing.T) {
	ref := provider.TitleRef{Provider: "eneyida", Slug: filmSlug, Name: "Шрек (2001)", URL: "https://eneyida.tv/1868-shrek.html"}
	providertest.RunFilms(t, providertest.FilmCases{
		New:      func(c *http.Client) provider.FilmSite { return New(c) },
		Fixtures: FixtureTransport,
		Query:    searchQuery, EmptyQuery: emptyQuery,
		PagedQuery: pagedQuery, PageSize: 24,
		Card: provider.TitleCard{TitleRef: ref, OriginalName: "Shrek", Year: 2001},
		Film: provider.Film{
			Info: provider.TitleInfo{TitleRef: ref, OriginalName: "Shrek", Year: 2001, Rating: 7.9,
				Poster: "https://eneyida.tv/uploads/posts/2021-03/1615434263_1.jpg", Genres: []string{"мультфільм", "комедія", "пригоди", "сімейний", "фентезі"}},
			Sources: []provider.Source{{Kind: provider.KindMulti, Embed: "https://hdvbua.pro/vid/9920", Referer: ref.URL, Episode: 1}},
		},
		SeriesSlug: seriesSlug,
		CardClass:  "short_title",
	})
}
