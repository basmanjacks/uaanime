package kinotron

import (
	"context"
	"net/http"

	"github.com/basmanjacks/uaanime/internal/provider/filmsite"
)

const (
	searchQuery = "Сам удома"
	pagedQuery  = "людина"
	emptyQuery  = "щщщщйцу"

	filmSlug   = "364-sam-udoma-1990a"
	seriesSlug = "9709-gra-prestolv"
)

var fixtures = filmsite.Fixtures{
	Rules: rules,
	Recorded: []filmsite.Fixture{
		{File: "search.html", Path: rules.SearchPath(searchQuery, 1)},
		{File: "search-paged.html", Path: rules.SearchPath(pagedQuery, 1)},
		{File: "search-paged-2.html", Path: rules.SearchPath(pagedQuery, 2)},
		{File: "search-past-end.html", Path: rules.SearchPath(pagedQuery, 99)},
		{File: "search-empty.html", Path: rules.SearchPath(emptyQuery, 1)},
		{File: "film.html", Path: rules.PagePath(filmSlug)},
		{File: "series.html", Path: rules.PagePath(seriesSlug)},
	},
	Empty: "search-empty.html",
}

func FixtureTransport(dir string) http.RoundTripper { return fixtures.Transport(dir) }

// RecordFixtures переписує фікстури з живого сайту (вручну, ніколи в CI).
func RecordFixtures(ctx context.Context, httpClient *http.Client, dir string) error {
	return fixtures.Record(ctx, httpClient, dir)
}
