package kinotron

import (
	"net/http"
	"testing"

	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/providertest"
)

func TestContract(t *testing.T) {
	ref := provider.TitleRef{Provider: "kinotron", Slug: filmSlug, Name: "Сам удома / Один вдома (1990)", URL: "https://kinotron.tv/364-sam-udoma-1990a.html"}
	providertest.RunFilms(t, providertest.FilmCases{
		New:      func(c *http.Client) provider.FilmSite { return New(c) },
		Fixtures: FixtureTransport,
		Query:    searchQuery, EmptyQuery: emptyQuery,
		PagedQuery: pagedQuery, PageSize: 12,
		Card: provider.TitleCard{TitleRef: ref, Year: 1990, Rating: 7.8},
		Film: provider.Film{
			Info: provider.TitleInfo{TitleRef: ref, OriginalName: "Home Alone", Year: 1990, Rating: 7.8,
				Poster: "https://kinotron.tv/uploads/posts/2021-12/1640459816_samudoma.jpg", Genres: []string{"Комедія", "Сімейний", "Найкращі фільми усіх часів", "Казковий світ Різдва", "Сам удома всі частини"}},
			Sources: []provider.Source{{Kind: provider.KindMulti, Embed: "https://ashdi.vip/vod/114206", Referer: ref.URL, Episode: 1}},
		},
		SeriesSlug: seriesSlug,
		CardClass:  "th-item",
	})
}
