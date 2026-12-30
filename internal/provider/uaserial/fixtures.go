package uaserial

import (
	"context"
	"net/http"

	"github.com/basmanjacks/uaanime/internal/provider/filmsite"
)

const (
	searchQuery = "Сам удома"
	emptyQuery  = "щщщщйцу"

	filmSlug = "movie-sam-udoma-1-odyn-vdoma4"
)

var fixtures = filmsite.Fixtures{
	Rules: rules,
	Recorded: []filmsite.Fixture{
		{File: "search.html", Path: rules.SearchPath(searchQuery, 1)},
		{File: "search-empty.html", Path: rules.SearchPath(emptyQuery, 1)},
		{File: "film.html", Path: rules.PagePath(filmSlug)},
	},
	Empty: "search-empty.html",
}

func FixtureTransport(dir string) http.RoundTripper { return fixtures.Transport(dir) }

// RecordFixtures переписує фікстури з живого сайту (вручну, ніколи в CI).
func RecordFixtures(ctx context.Context, httpClient *http.Client, dir string) error {
	return fixtures.Record(ctx, httpClient, dir)
}
