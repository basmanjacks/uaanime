package kinovezha

import (
	"net/http"
	"testing"

	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/providertest"
)

func TestContract(t *testing.T) {
	ref := provider.TitleRef{Provider: "kinovezha", Slug: filmSlug, Name: "Сам удома (1990)", URL: "https://kinovezha.tv/307-sam-udoma-1990ff.html"}
	providertest.RunFilms(t, providertest.FilmCases{
		New:      func(c *http.Client) provider.FilmSite { return New(c) },
		Fixtures: FixtureTransport,
		Query:    searchQuery, EmptyQuery: emptyQuery,
		PagedQuery: pagedQuery, PageSize: 12,
		Card: provider.TitleCard{TitleRef: ref, OriginalName: "Home Alone", Year: 1990, Rating: 7.6},
		Film: provider.Film{
			Info: provider.TitleInfo{TitleRef: ref, OriginalName: "Home Alone", Year: 1990, Rating: 7.6,
				Poster: "https://kinovezha.tv/posters/307.jpg", Genres: []string{"Комедія", "Сімейний"}},
			Sources: []provider.Source{{Kind: provider.KindMulti, Embed: "https://tortuga.tw/vod/5775", Referer: ref.URL, Episode: 1}},
		},
		SeriesSlug: seriesSlug,
		CardClass:  "movie-item",
	})
}

// Трейлер лежить на тому самому хості — за фільм його видавати не можна.
func TestTrailerIsNotFilm(t *testing.T) {
	site := New(httpx.NewClient(FixtureTransport("testdata")))
	film, err := site.Film(t.Context(), provider.TitleRef{Slug: trailerSlug})
	if err != nil || film.Info.Name == "" || len(film.Sources) != 0 {
		t.Errorf("лише трейлер: %+v, %v", film, err)
	}
}
