package providertest

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// FilmCases — канонічні входи сайту фільмів і те, що має прочитатись із його
// фікстур. Порожні PagedQuery й SeriesSlug вимикають свої підтести.
type FilmCases struct {
	New        func(*http.Client) provider.FilmSite
	Fixtures   func(dir string) http.RoundTripper
	Query      string
	Card       provider.TitleCard // картка, що має бути у видачі Query
	PagedQuery string
	PageSize   int
	EmptyQuery string
	Film       provider.Film // сторінка того самого Card
	SeriesSlug string
	// CardClass — клас картки: без нього видача має стати помилкою, а не «нічого».
	CardClass string
}

// RunFilms — contract-тест сайту фільмів.
func RunFilms(t *testing.T, c FilmCases) {
	t.Helper()
	const dir = "testdata"
	site := c.New(httpx.NewClient(c.Fixtures(dir)))

	t.Run("search", func(t *testing.T) {
		page, err := site.Search(t.Context(), c.Query, 1)
		if err != nil {
			t.Fatal(err)
		}
		mustRefs(t, site.ID(), "Search", page.Titles)
		i := slices.IndexFunc(page.Titles, func(o provider.TitleCard) bool { return o.Slug == c.Card.Slug })
		if i < 0 {
			t.Fatalf("%s немає серед %+v", c.Card.Slug, page.Titles)
		}
		got := page.Titles[i]
		if got.TitleRef != c.Card.TitleRef || got.OriginalName != c.Card.OriginalName || got.Year != c.Card.Year ||
			got.Rating != c.Card.Rating || got.EpAired != 1 || got.EpTotal != 1 {
			t.Errorf("картка = %+v\nочікував %+v", got, c.Card)
		}
		for _, card := range page.Titles {
			if card.Year == 0 || !strings.HasSuffix(card.Name, ")") {
				t.Errorf("картка без року: %+v", card)
			}
		}
	})

	t.Run("search-pages", func(t *testing.T) {
		if c.PagedQuery == "" {
			t.Skip("сайт віддає всю видачу однією сторінкою")
		}
		seen := map[string]bool{}
		for _, n := range []int{1, 2} {
			page, err := site.Search(t.Context(), c.PagedQuery, n)
			if err != nil || len(page.Titles) != c.PageSize || !page.HasMore {
				t.Fatalf("сторінка %d: карток %d, HasMore %v, %v", n, len(page.Titles), page.HasMore, err)
			}
			mustRefs(t, site.ID(), "Search", page.Titles)
			for _, card := range page.Titles {
				if seen[card.Slug] {
					t.Errorf("%s є на обох сторінках", card.Slug)
				}
				seen[card.Slug] = true
			}
		}
	})

	// Порожньо — лише коли так каже сам сайт; решта — зламана розмітка.
	t.Run("search-empty", func(t *testing.T) {
		page, err := site.Search(t.Context(), c.EmptyQuery, 1)
		if err != nil || len(page.Titles) != 0 || page.HasMore {
			t.Fatalf("порожній запит: %+v, %v", page, err)
		}
		if c.PagedQuery != "" {
			// Такий файл записано з-поза останньої сторінки: діапазон у ньому вивернутий.
			past := c.New(httpx.NewClient(respond(http.StatusOK, mustRead(t, dir, "search-past-end.html"))))
			if page, err := past.Search(t.Context(), c.PagedQuery, 1); err != nil || len(page.Titles) != 0 || page.HasMore {
				t.Fatalf("поза останньою сторінкою: %+v, %v", page, err)
			}
		}
		found := mustRead(t, dir, "search.html")
		for name, body := range map[string]string{
			"порожнє тіло":  "",
			"інша сторінка": "<html><body><p>Технічні роботи</p></body></html>",
			"інші класи":    strings.ReplaceAll(found, c.CardClass, "zzz"),
		} {
			broken := c.New(httpx.NewClient(respond(http.StatusOK, body)))
			if _, err := broken.Search(t.Context(), c.Query, 1); !errors.Is(err, errs.ErrProvider) {
				t.Errorf("%s: %v, очікував ErrProvider", name, err)
			}
		}
	})

	t.Run("film", func(t *testing.T) {
		film, err := site.Film(t.Context(), c.Card.TitleRef)
		if err != nil {
			t.Fatal(err)
		}
		got, want := film.Info, c.Film.Info
		if got.TitleRef != want.TitleRef || got.OriginalName != want.OriginalName || got.Year != want.Year ||
			got.Rating != want.Rating || got.Poster != want.Poster || !slices.Equal(got.Genres, want.Genres) ||
			got.EpAired != 1 || got.EpTotal != 1 {
			t.Errorf("Info = %+v\nочікував %+v", got, want)
		}
		if !slices.Equal(film.Sources, c.Film.Sources) {
			t.Errorf("Sources = %+v\nочікував %+v", film.Sources, c.Film.Sources)
		}
	})

	t.Run("series", func(t *testing.T) {
		if c.SeriesSlug == "" {
			t.Skip("слаг серіалу на цьому сайті не проходить перевірки")
		}
		if _, err := site.Film(t.Context(), provider.TitleRef{Slug: c.SeriesSlug}); !errors.Is(err, errs.ErrSeries) {
			t.Errorf("серіал: %v, очікував ErrSeries", err)
		}
	})

	t.Run("bad-input", func(t *testing.T) {
		for _, slug := range []string{"", "../../etc", "1-x/../y"} {
			if _, err := site.Film(t.Context(), provider.TitleRef{Slug: slug}); !errors.Is(err, errs.ErrProvider) {
				t.Errorf("слаг %q: %v", slug, err)
			}
		}
		empty := c.New(httpx.NewClient(respond(http.StatusOK, "<html></html>")))
		if _, err := empty.Film(t.Context(), c.Card.TitleRef); !errors.Is(err, errs.ErrProvider) {
			t.Errorf("порожня сторінка фільму: %v", err)
		}
		limited := c.New(httpx.NewClient(respond(http.StatusTooManyRequests, "")))
		_, err := limited.Search(t.Context(), c.Query, 1)
		if reason, _ := errs.ReasonOf(err); reason != errs.ReasonRateLimited {
			t.Errorf("429: причина %q, %v", reason, err)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// respond відповідає одним і тим самим на будь-який запит.
func respond(status int, body string) http.RoundTripper {
	return roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})
}

func mustRead(t *testing.T, dir, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
