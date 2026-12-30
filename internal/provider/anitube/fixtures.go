// Фікстурний режим: канонічні сторінки сайту, збережені в testdata/.
// UAANIME_FIXTURES=1 підміняє мережу цими файлами; make record-fixtures їх переписує.
package anitube

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
)

// Канонічні фікстури. Кожен запис — реальний стан сайту на момент запису;
// імена кажуть, яку форму сторінки покриває фікстура, а не дату.
var canonicalTitles = []struct {
	File string // базове ім'я: <File>.html + <File>-playlists.json
	Slug string
}{
	{"title-multi-studio", "4465-frren-scho-provodzhaye-v-ostannyu-put-1-sezon"}, // 7 студій, тип→студія→плеєр
	{"title-ongoing", "5663-frren-scho-provodzhaye-v-ostannyu-put-2-sezon"},      // онгоїнг, часткові релізи
	{"title-single-release", "5808-pokoyivka-scho-lishe-yist"},                   // одна студія, лише субтитри
	{"title-dub-layout", "4304-sudzume-zachinyaye-dver"},                         // фільм, студія→тип→плеєр, ДУБЛЯЖ
	{"title-flat-ova", "1917-na-by-proti-titanv-ova"},                            // OVA, лише плеєр без рівнів студії/типу
	{"title-studio-error", "3733-korolvstvo-2-sezon"},                            // «Королівство (2 сезон)»: студія «error» (етап 4.1)
	{"title-franchise", "3700-ataka-titanv-fnalniy-sezon"},                       // розмітка 2026-12: h1[id-mal], блок франшизи afc-grid
}

// syntheticTitles — фікстури, складені вручну, а не записані з сайту: стан,
// якого на живому сайті не зловиш на замовлення. FixtureTransport їх віддає,
// а make record-fixtures не переписує.
var syntheticTitles = []struct {
	File string
	Slug string
}{
	// серія 1: обидва релізи на ashdi; серія 2: озвучка Glass Moon лише на
	// непідтримуваному хості, субтитри K0wbassa на ashdi; серія 3: усі
	// релізи лише на непідтримуваному хості.
	{"title-synthetic-hosts", "9000001-synthetic-hosts"},
	{"title-synthetic-ongoing", "9000002-synthetic-ongoing"},
}

// fixtureTitles — канонічні й синтетичні тайтли разом, для транспорту.
func fixtureTitles() []struct{ File, Slug string } {
	out := make([]struct{ File, Slug string }, 0, len(canonicalTitles)+len(syntheticTitles))
	for _, ct := range canonicalTitles {
		out = append(out, struct{ File, Slug string }{ct.File, ct.Slug})
	}
	for _, st := range syntheticTitles {
		out = append(out, struct{ File, Slug string }{st.File, st.Slug})
	}
	return out
}

const (
	searchFixtureQuery = "фрірен"
	searchPagedQuery   = "сезон"
	searchEmptyQuery   = "щщщщйцу"
)

// searchFixtures — сторінки пошуку, що віддаються й записуються. search.html
// тут немає навмисно: це стара розмітка (article.story) для регресії storyCards,
// з живого сайту її вже не перезаписати. Так само search-grid-stale.html — відповідь
// сайту 2026-12-30 на story=naruto, коли пошук не працював (searchIgnored).
var searchFixtures = []struct {
	File  string
	Story string
	Page  int
}{
	{"search-grid.html", searchFixtureQuery, 1},
	{"search-grid-paged.html", searchPagedQuery, 1},
	{"search-grid-paged-2.html", searchPagedQuery, 2},
	{"search-grid-empty.html", searchEmptyQuery, 1},
}

// FixtureTransport відповідає на запити до anitube.in.ua вмістом testdata-каталогу.
// Чужі домени пропускає (httpx.ErrSkip).
func FixtureTransport(dir string) http.RoundTripper {
	return fixtureTransport{dir: dir}
}

type fixtureTransport struct{ dir string }

func (t fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != strings.TrimPrefix(baseURL, "https://") {
		return nil, httpx.ErrSkip
	}
	switch {
	case req.URL.Query().Get("do") == "search":
		for _, sf := range searchFixtures {
			if req.URL.String() == searchURL(sf.Story, sf.Page) {
				return t.serve(sf.File)
			}
		}
	case strings.HasSuffix(req.URL.Path, "playlists.php"):
		newsID := req.URL.Query().Get("news_id")
		for _, ct := range fixtureTitles() {
			if strings.HasPrefix(ct.Slug, newsID+"-") {
				return t.serve(ct.File + "-playlists.json")
			}
		}
	case req.URL.Path == "/":
		// Головна — джерело обох добірок каталогу (топ сезону і новинки).
		return t.serve("catalog-fresh.html")
	default:
		for _, ct := range fixtureTitles() {
			if strings.Contains(req.URL.Path, ct.Slug) {
				return t.serve(ct.File + ".html")
			}
		}
	}
	return nil, fmt.Errorf("фікстури не містять %s", req.URL)
}

func (t fixtureTransport) serve(name string) (*http.Response, error) {
	return httpx.FileResponse(filepath.Join(t.dir, name))
}

// RecordFixtures переписує канонічні фікстури з живого сайту. Запускається
// вручну через make record-fixtures, ніколи в CI.
func RecordFixtures(ctx context.Context, httpClient *http.Client, dir string) error {
	c := New(httpClient)

	for _, ct := range canonicalTitles {
		if err := recordTitle(ctx, c, dir, ct.File, ct.Slug); err != nil {
			return err
		}
	}
	return recordNewFixtures(ctx, c, dir)
}

// RecordTitleFixture переписує з живого сайту одну канонічну фікстуру тайтлу
// (<file>.html + <file>-playlists.json), не чіпаючи решти: нова регресійна
// фікстура не має тягнути за собою перезапис старих, на яких стоять тести.
func RecordTitleFixture(ctx context.Context, httpClient *http.Client, dir, file string) error {
	for _, ct := range canonicalTitles {
		if ct.File == file {
			return recordTitle(ctx, New(httpClient), dir, ct.File, ct.Slug)
		}
	}
	return fmt.Errorf("невідома канонічна фікстура %q", file)
}

func recordTitle(ctx context.Context, c *Client, dir, file, slug string) error {
	pageURL := titleURL(slug)
	page, err := c.get(ctx, pageURL, pageURL)
	if err != nil {
		return fmt.Errorf("запис %s: %w", file, err)
	}
	if err := os.WriteFile(filepath.Join(dir, file+".html"), page, 0o644); err != nil {
		return err
	}
	hashMatch := reLoginHash.FindSubmatch(page)
	id, okID := newsID(slug, page)
	if hashMatch == nil || !okID {
		return fmt.Errorf("запис %s: не знайдено hash/news_id", file)
	}
	pl, err := c.get(ctx, playlistsURL(id, string(hashMatch[1])), pageURL)
	if err != nil {
		return fmt.Errorf("запис %s-playlists: %w", file, err)
	}
	return os.WriteFile(filepath.Join(dir, file+"-playlists.json"), pl, 0o644)
}

// RecordNewFixtures записує лише фікстури пагінації пошуку та каталогів.
func RecordNewFixtures(ctx context.Context, httpClient *http.Client, dir string) error {
	return recordNewFixtures(ctx, New(httpClient), dir)
}

func recordNewFixtures(ctx context.Context, c *Client, dir string) error {
	for _, sf := range searchFixtures {
		if err := recordSearchFixture(ctx, c, dir, sf.File, sf.Story, sf.Page); err != nil {
			return err
		}
	}
	return recordCatalogFixture(ctx, c, dir, "catalog-fresh.html", baseURL+"/")
}

func recordSearchFixture(
	ctx context.Context,
	c *Client,
	dir, file, story string,
	page int,
) error {
	body, err := c.get(ctx, searchURL(story, page), baseURL+"/")
	if err != nil {
		return fmt.Errorf("запис %s: %w", file, err)
	}
	// Поки пошук не працює, запис затер би робочі фікстури його заглушкою.
	if _, err := parseSearch(body, story, page); err != nil {
		return fmt.Errorf("запис %s: %w", file, err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), body, 0o644); err != nil {
		return fmt.Errorf("запис %s: %w", file, err)
	}
	return nil
}

func recordCatalogFixture(ctx context.Context, c *Client, dir, file, catalogURL string) error {
	body, err := c.get(ctx, catalogURL, baseURL+"/")
	if err != nil {
		return fmt.Errorf("запис %s з %s: %w", file, catalogURL, err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), body, 0o644); err != nil {
		return fmt.Errorf("запис %s з %s: %w", file, catalogURL, err)
	}
	// Головна має нести обидва блоки; порожній — сигнал, що розмітка змінилася.
	top, err := parseTopSeason(body)
	if err != nil {
		return fmt.Errorf("перевірка %s з %s: %w", file, catalogURL, err)
	}
	fresh, err := parseFresh(body)
	if err != nil {
		return fmt.Errorf("перевірка %s з %s: %w", file, catalogURL, err)
	}
	if len(top) == 0 || len(fresh) == 0 {
		return fmt.Errorf("перевірка %s з %s: топ сезону %d, новинки %d — сайт змінив розмітку головної: %w",
			file, catalogURL, len(top), len(fresh), errs.ErrProvider)
	}
	return nil
}
