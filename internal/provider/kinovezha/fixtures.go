// Фікстурний режим: сторінки сайту, збережені в testdata/. make record-fixtures
// переписує всі, крім syntheticFilm.
package kinovezha

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/basmanjacks/uaanime/internal/httpx"
)

const (
	searchFixtureQuery = "Один вдома"
	searchPagedQuery   = "людина"
	searchEmptyQuery   = "щщщщйцу"

	filmSlug   = "307-sam-udoma-1990ff"
	seriesSlug = "3123-garri-potter"
	// trailerSlug — складена вручну сторінка анонсу: трейлер уже є, фільму ще немає.
	trailerSlug = "9000001-lyshe-treiler"
)

// recorded — файл фікстури → адреса, з якої вона записана.
var recorded = []struct{ File, URL string }{
	{"search.html", searchURL(searchFixtureQuery, 1)},
	{"search-paged.html", searchURL(searchPagedQuery, 1)},
	{"search-paged-2.html", searchURL(searchPagedQuery, 2)},
	{"search-past-end.html", searchURL(searchPagedQuery, 9)},
	{"search-empty.html", searchURL(searchEmptyQuery, 1)},
	{"film.html", titleURL(filmSlug)},
	{"series.html", titleURL(seriesSlug)},
}

// syntheticFilm FixtureTransport віддає, а запис фікстур не чіпає.
var syntheticFilm = struct{ File, URL string }{"film-synthetic-trailer.html", titleURL(trailerSlug)}

// FixtureTransport відповідає на запити до kinovezha.tv вмістом testdata-каталогу.
// Чужі домени пропускає (httpx.ErrSkip).
func FixtureTransport(dir string) http.RoundTripper {
	return fixtureTransport{dir: dir}
}

type fixtureTransport struct{ dir string }

func (t fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != strings.TrimPrefix(baseURL, "https://") {
		return nil, httpx.ErrSkip
	}
	for _, f := range append(recorded[:len(recorded):len(recorded)], syntheticFilm) {
		if req.URL.String() == f.URL {
			return httpx.FileResponse(filepath.Join(t.dir, f.File))
		}
	}
	// Пошук аніме в офлайн-режимі шукає й фільми: незаписаний запит — «не знайдено».
	if req.URL.Query().Get("do") == "search" {
		return httpx.FileResponse(filepath.Join(t.dir, "search-empty.html"))
	}
	return nil, fmt.Errorf("фікстури не містять %s", req.URL)
}

// RecordFixtures переписує фікстури з живого сайту: вручну через
// make record-fixtures, ніколи в CI.
func RecordFixtures(ctx context.Context, httpClient *http.Client, dir string) error {
	c := New(httpClient)
	for _, f := range recorded {
		body, err := c.get(ctx, f.URL)
		if err != nil {
			return fmt.Errorf("запис %s: %w", f.File, err)
		}
		if err := os.WriteFile(filepath.Join(dir, f.File), body, 0o644); err != nil {
			return err
		}
	}
	return nil
}
