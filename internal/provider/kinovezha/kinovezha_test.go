package kinovezha

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/providertest"
)

var (
	_ provider.Namer        = (*Client)(nil)
	_ provider.Informer     = (*Client)(nil)
	_ provider.TitleSourcer = (*Client)(nil)
)

func fixtureClient() *Client {
	return New(httpx.NewClient(FixtureTransport("testdata")))
}

func ref(slug string) provider.TitleRef {
	return provider.TitleRef{Provider: ID, Slug: slug, URL: titleURL(slug)}
}

func TestContract(t *testing.T) {
	providertest.Run(t, fixtureClient(), providertest.Cases{
		SearchQuery:   searchFixtureQuery,
		PagedQuery:    searchPagedQuery,
		SingleRelease: ref(filmSlug),
		Episode:       filmEpisode,
		NoStudios:     true,
	})
}

func TestSearch(t *testing.T) {
	page, err := fixtureClient().Search(t.Context(), searchFixtureQuery, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page.HasMore {
		t.Error("HasMore = true, а сторінка одна")
	}
	i := slices.IndexFunc(page.Titles, func(c provider.TitleCard) bool { return c.Slug == filmSlug })
	if i < 0 {
		t.Fatalf("%s немає серед %+v", filmSlug, page.Titles)
	}
	card := page.Titles[i]
	if card.Name != "Сам удома (1990)" || card.Year != 1990 || card.Rating != 7.6 || card.URL != titleURL(filmSlug) {
		t.Errorf("картка = %+v", card)
	}
}

func TestSearchPages(t *testing.T) {
	c := fixtureClient()
	for page, want := range map[int]struct {
		cards int
		more  bool
	}{1: {12, true}, 2: {12, true}, 9: {0, false}} {
		got, err := c.Search(t.Context(), searchPagedQuery, page)
		if err != nil {
			t.Fatalf("сторінка %d: %v", page, err)
		}
		if len(got.Titles) != want.cards || got.HasMore != want.more {
			t.Errorf("сторінка %d: карток %d, HasMore %v, очікував %+v", page, len(got.Titles), got.HasMore, want)
		}
	}
}

// Порожньо — лише коли сайт і сам нічого не обіцяє; решта — зламана розмітка.
func TestSearchEmptyVersusUnknownPage(t *testing.T) {
	page, err := fixtureClient().Search(t.Context(), searchEmptyQuery, 1)
	if err != nil || len(page.Titles) != 0 || page.HasMore {
		t.Fatalf("порожній запит: %+v, %v", page, err)
	}
	found, err := os.ReadFile("testdata/search.html")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"порожнє тіло":       "",
		"інша сторінка":      "<html><body><div id='dle-content'></div></body></html>",
		"змінені класи карт": strings.ReplaceAll(string(found), "movie-item", "film-card"),
	} {
		if _, err := parseSearch([]byte(body)); !errors.Is(err, errs.ErrProvider) {
			t.Errorf("%s: %v, очікував ErrProvider", name, err)
		}
	}
}

func TestCardTakesOnlySlugFromHref(t *testing.T) {
	const card = `<div id="dle-content"><div class="movie-item"><a class="movie-item__link" href="%s"><div class="movie-item__title">Фільм` + "\x1b[2J" + `</div></a></div><div class="search-page"></div></div>`
	page, err := parseSearch(fmt.Appendf(nil, card, "http://127.0.0.1:9200/1-x.html"))
	if err != nil || len(page.Titles) != 1 {
		t.Fatalf("%+v, %v", page, err)
	}
	if got := page.Titles[0]; got.URL != titleURL("1-x") || got.Name != "Фільм" || got.Year != 0 {
		t.Errorf("картка = %+v", got)
	}
	page, err = parseSearch(fmt.Appendf(nil, card, "/../../etc/passwd"))
	if err != nil || len(page.Titles) != 0 {
		t.Errorf("чужий href: %+v, %v", page, err)
	}
}

// Трейлер лежить на тому самому хості — за фільм його видавати не можна.
func TestSourcesTakePlayerNotTrailer(t *testing.T) {
	c := fixtureClient()
	sources, err := c.Sources(t.Context(), ref(filmSlug), filmEpisode)
	if err != nil {
		t.Fatal(err)
	}
	want := provider.Source{
		Kind: provider.KindMulti, Embed: "https://tortuga.tw/vod/5775", Referer: titleURL(filmSlug), Episode: filmEpisode,
	}
	if len(sources) != 1 || sources[0] != want {
		t.Errorf("джерела = %+v, очікував %+v", sources, want)
	}
	if _, err := c.Sources(t.Context(), ref(trailerSlug), filmEpisode); !errors.Is(err, errs.ErrNoStream) {
		t.Errorf("лише трейлер: %v, очікував ErrNoStream", err)
	}
	if _, err := c.Sources(t.Context(), ref(filmSlug), 2); !errors.Is(err, errs.ErrNoStream) {
		t.Errorf("серія 2: %v, очікував ErrNoStream", err)
	}
}

func TestSeriesIsRefused(t *testing.T) {
	c := fixtureClient()
	_, errEpisodes := c.Episodes(t.Context(), ref(seriesSlug))
	_, errName := c.TitleName(t.Context(), ref(seriesSlug))
	_, errInfo := c.Info(t.Context(), ref(seriesSlug))
	for _, err := range []error{errEpisodes, errName, errInfo} {
		if !errors.Is(err, errs.ErrSeries) {
			t.Errorf("серіал: %v, очікував ErrSeries", err)
		}
	}
}

func TestInfo(t *testing.T) {
	info, err := fixtureClient().Info(t.Context(), ref(filmSlug))
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "Сам удома (1990)" || info.OriginalName != "Home Alone" || info.Year != 1990 ||
		info.EpAired != 1 || info.EpTotal != 1 || info.Rating != 7.6 || info.Poster != baseURL+"/posters/307.jpg" ||
		!slices.Equal(info.Genres, []string{"Комедія", "Сімейний"}) {
		t.Errorf("Info = %+v", info)
	}
	name, err := fixtureClient().TitleName(t.Context(), ref(filmSlug))
	if err != nil || name != info.Name {
		t.Errorf("TitleName = %q, %v", name, err)
	}
}

func TestBadSlugAndStatus(t *testing.T) {
	c := New(httpx.NewClient(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusTooManyRequests, Body: http.NoBody, Header: http.Header{}}, nil
	})))
	if _, err := c.TitleName(t.Context(), ref("../../etc")); !errors.Is(err, errs.ErrProvider) {
		t.Errorf("невалідний слаг: %v", err)
	}
	_, err := c.Search(t.Context(), "x", 1)
	if reason, _ := errs.ReasonOf(err); reason != errs.ReasonRateLimited {
		t.Errorf("429: причина %q, %v", reason, err)
	}
}

func TestWithYear(t *testing.T) {
	for _, tc := range []struct {
		name string
		year int
		want string
	}{{"Сам удома", 1990, "Сам удома (1990)"}, {"Дюна (2021)", 2021, "Дюна (2021)"}, {"Без року", 0, "Без року"}} {
		if got := withYear(tc.name, tc.year); got != tc.want {
			t.Errorf("withYear(%q, %d) = %q", tc.name, tc.year, got)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
