package filmsite

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/basmanjacks/uaanime/internal/httpx"
)

// Fixtures — сторінки сайту, збережені в testdata/. make record-fixtures
// переписує Recorded, а Synthetic (складені вручну) не чіпає.
type Fixtures struct {
	Rules     Rules
	Recorded  []Fixture
	Synthetic []Fixture
	// Empty — файл порожньої видачі: нею відповідає незаписаний запит, бо пошук
	// аніме в офлайн-режимі шукає й фільми.
	Empty string
}

// Fixture — файл і шлях на сайті, з якого його записано.
type Fixture struct{ File, Path string }

// Transport відповідає на запити до сайту вмістом каталогу dir. Чужі домени
// пропускає (httpx.ErrSkip).
func (f Fixtures) Transport(dir string) http.RoundTripper { return transport{f, dir} }

type transport struct {
	Fixtures
	dir string
}

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != strings.TrimPrefix(t.Rules.Base, "https://") {
		return nil, httpx.ErrSkip
	}
	path := req.URL.RequestURI()
	for _, list := range [][]Fixture{t.Recorded, t.Synthetic} {
		for _, f := range list {
			if f.Path == path {
				return httpx.FileResponse(filepath.Join(t.dir, f.File))
			}
		}
	}
	if search, _, _ := strings.Cut(t.Rules.SearchPath("", 1), "?"); req.URL.Path == search {
		return httpx.FileResponse(filepath.Join(t.dir, t.Empty))
	}
	return nil, fmt.Errorf("фікстури %s не містять %s", t.Rules.ID, path)
}

// Record переписує фікстури з живого сайту: вручну, ніколи в CI.
func (f Fixtures) Record(ctx context.Context, httpClient *http.Client, dir string) error {
	c := New(httpClient, f.Rules)
	for _, page := range f.Recorded {
		body, err := c.fetch(ctx, f.Rules.Base+page.Path)
		if err != nil {
			return fmt.Errorf("запис %s: %w", page.File, err)
		}
		if err := os.WriteFile(filepath.Join(dir, page.File), body, 0o644); err != nil {
			return err
		}
	}
	return nil
}
