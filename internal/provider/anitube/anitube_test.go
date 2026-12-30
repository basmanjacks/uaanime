package anitube

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/providertest"
)

// CanonicalRef повертає TitleRef канонічної фікстури за її ім'ям файлу.
// Живе в тестах: продакшн-код фікстури за іменем файлу не адресує.
// Слаги в canonicalTitles валідні за побудовою, тому помилка тут неможлива.
func CanonicalRef(file string) provider.TitleRef {
	for _, t := range canonicalTitles {
		if t.File == file {
			ref, err := RefFromSlug(t.Slug)
			if err != nil {
				return provider.TitleRef{}
			}
			return ref
		}
	}
	return provider.TitleRef{}
}

func fixtureClient() *Client {
	return New(httpx.NewClient(FixtureTransport("testdata")))
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestFixtureTransportRoutesNewFixtures(t *testing.T) {
	tests := []struct {
		name     string
		request  string
		wantFile string
	}{
		{
			name:     "друга сторінка пошуку",
			request:  searchURL(searchPagedQuery, 2),
			wantFile: "search-grid-paged-2.html",
		},
		{
			name:     "головна — джерело обох добірок",
			request:  baseURL + "/",
			wantFile: "catalog-fresh.html",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, tc.request, nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			res, err := FixtureTransport(t.TempDir()).RoundTrip(req)
			if res != nil {
				_ = res.Body.Close()
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantFile) {
				t.Fatalf("RoundTrip error = %v, очікував назву %q", err, tc.wantFile)
			}
		})
	}
}

func TestSearchPaginationRequest(t *testing.T) {
	fixture, err := os.ReadFile("testdata/search-grid.html")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	const query = "фрірен & друзі"
	for page, want := range map[int]url.Values{
		1: {"do": {"search"}, "subaction": {"search"}, "story": {query}},
		2: {"do": {"search"}, "subaction": {"search"}, "story": {query}, "page": {"2"}},
	} {
		var got *http.Request
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			got = req
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(fixture)),
				Header:     make(http.Header),
			}, nil
		})
		if _, err := New(httpx.NewClient(transport)).Search(t.Context(), query, page); err != nil {
			t.Fatalf("Search: %v", err)
		}
		if got.Method != http.MethodGet || got.URL.Path != "/index.php" || got.URL.Query().Encode() != want.Encode() {
			t.Errorf("сторінка %d: запит %s %s, очікував GET /index.php?%s", page, got.Method, got.URL, want.Encode())
		}
	}
}

// Нова видача (2026-12): сітка div.as-grid. Рейтингу й жанрів у ній немає.
func TestSearchGrid(t *testing.T) {
	page, err := fixtureClient().Search(t.Context(), searchFixtureQuery, 1)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(page.Titles) != 3 || page.HasMore {
		t.Fatalf("карток %d, HasMore %v, очікував 3 і false", len(page.Titles), page.HasMore)
	}
	first := page.Titles[0]
	if first.Slug != "4465-frren-scho-provodzhaye-v-ostannyu-put-1-sezon" ||
		first.Name != "Фрірен, що проводжає в останню путь (1 сезон)" {
		t.Errorf("перша картка = %+v", first.TitleRef)
	}
	if first.Year != 2023 || first.Episodes != "28 з 28" || first.EpAired != 28 || first.EpTotal != 28 {
		t.Errorf("рік і серії = %d, %q (%d/%d)", first.Year, first.Episodes, first.EpAired, first.EpTotal)
	}
	if !first.HasDub || !first.HasSub || !slices.Contains(first.Studios, "Glass Moon") || !slices.Contains(first.Studios, "4UA") {
		t.Errorf("озвучення/саби = %v/%v, студії = %v", first.HasDub, first.HasSub, first.Studios)
	}
}

// «Далі» є, доки сайт показує посилання rel=next, а не за кількістю карток.
func TestSearchGridPages(t *testing.T) {
	c := fixtureClient()
	for page := 1; page <= 2; page++ {
		got, err := c.Search(t.Context(), searchPagedQuery, page)
		if err != nil {
			t.Fatalf("Search(%d): %v", page, err)
		}
		if len(got.Titles) != 30 || !got.HasMore {
			t.Errorf("сторінка %d: карток %d, HasMore %v, очікував 30 і true", page, len(got.Titles), got.HasMore)
		}
	}
	dubOnly, err := c.Search(t.Context(), searchPagedQuery, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(dubOnly.Titles, func(card provider.TitleCard) bool { return card.HasDub && !card.HasSub }) {
		t.Error("жодної картки з самою позначкою DUB — клас div.dub не читається")
	}
}

// Порожня видача — лише та, яку сайт сам назвав порожньою. Незнайома сторінка
// має бути помилкою джерела, а не «нічого не знайдено».
func TestSearchEmptyVersusUnknownPage(t *testing.T) {
	page, err := fixtureClient().Search(t.Context(), searchEmptyQuery, 1)
	if err != nil || len(page.Titles) != 0 || page.HasMore {
		t.Fatalf("порожній запит: %+v, %v", page, err)
	}
	for _, body := range []string{"", "<html><body><div class=\"new-grid\">картки нового дизайну</div></body></html>"} {
		if _, err := parseSearch([]byte(body), "фрірен", 1); !errors.Is(err, errs.ErrProvider) {
			t.Errorf("parseSearch(%q) = %v, очікував ErrProvider", body, err)
		}
	}
}

// Пошук не працює: сайт віддає збережену порожню видачу, не прочитавши запиту.
// Мовчазне «нічого не знайдено» тут брехало з 2026-12-22 по 2026-12-30.
func TestSearchIgnoredQueryIsSearchDown(t *testing.T) {
	stale, err := os.ReadFile("testdata/search-grid-stale.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"naruto", "Наруто", "86!"} {
		_, err := parseSearch(stale, q, 1)
		if down := errors.Is(err, errs.ErrSearchDown); down != (q != "86!") {
			t.Errorf("parseSearch(заглушка, %q) = %v", q, err)
		}
	}
	// Сайт міг почистити запит перед показом: інший текст — усе одно відповідь.
	empty, err := os.ReadFile("testdata/search-grid-empty.html")
	if err != nil {
		t.Fatal(err)
	}
	if page, err := parseSearch(empty, "«щщщщйцу»  ", 1); err != nil || len(page.Titles) != 0 {
		t.Errorf("справжня порожня видача: %+v, %v", page, err)
	}
}

// Запис фікстур не затирає робочу сторінку заглушкою.
func TestRecordSearchFixtureRefusesStale(t *testing.T) {
	stale := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return httpx.FileResponse("testdata/search-grid-stale.html")
	})
	dir := t.TempDir()
	err := recordSearchFixture(t.Context(), New(&http.Client{Transport: stale}), dir, "search-grid.html", searchFixtureQuery, 1)
	if !errors.Is(err, errs.ErrSearchDown) {
		t.Fatalf("recordSearchFixture = %v, очікував ErrSearchDown", err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("записано %v", files)
	}
}

// За останньою сторінкою сайт віддає її ж ще раз — повторювати ті самі картки не можна.
func TestSearchPastTheEnd(t *testing.T) {
	for _, file := range []string{"testdata/search-grid.html", "testdata/search-grid-paged-2.html"} {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		page, err := parseSearch(body, "фрірен", 3)
		if err != nil || len(page.Titles) != 0 || page.HasMore {
			t.Errorf("%s: сторінка 3 = %d карток, HasMore %v, %v; очікував порожню", file, len(page.Titles), page.HasMore, err)
		}
	}
}

func TestSourcesMissingEpisodeIsNoStream(t *testing.T) {
	_, err := fixtureClient().Sources(t.Context(), CanonicalRef("title-single-release"), 999)
	if !errors.Is(err, errs.ErrNoStream) {
		t.Fatalf("Sources error = %v, очікував ErrNoStream", err)
	}
}

func TestContract(t *testing.T) {
	providertest.Run(t, fixtureClient(), providertest.Cases{
		SearchQuery:   searchFixtureQuery,
		PagedQuery:    searchPagedQuery,
		Catalogs:      []provider.CatalogKind{provider.CatalogTopSeason, provider.CatalogFresh},
		MultiStudio:   CanonicalRef("title-multi-studio"),
		SingleRelease: CanonicalRef("title-single-release"),
		Ongoing:       CanonicalRef("title-ongoing"),
		Episode:       1,
	})
}

// Стара видача (article.story, до 2026-12): розбір лишається на випадок відкату.
func TestSearchStoryLayout(t *testing.T) {
	for file, want := range map[string]int{"search-paged.html": 10, "search-paged-2.html": 10} {
		if page := parseSearchFile(t, file); len(page.Titles) != want || !page.HasMore {
			t.Errorf("%s: карток %d, HasMore %v", file, len(page.Titles), page.HasMore)
		}
	}
	cards := parseSearchFile(t, "search.html").Titles
	if len(cards) != 3 {
		t.Fatalf("len(cards) = %d, очікував 3", len(cards))
	}

	first := cards[0]
	if first.Name != "Фрірен, що проводжає в останню путь (1 сезон)" {
		t.Errorf("Name = %q", first.Name)
	}
	if first.Year != 2023 {
		t.Errorf("Year = %d, очікував 2023", first.Year)
	}
	if first.Episodes != "28 з 28" || first.EpAired != 28 || first.EpTotal != 28 {
		t.Errorf("серії = %q (%d/%d), очікував 28 з 28 (28/28)", first.Episodes, first.EpAired, first.EpTotal)
	}
	if first.Rating != 9.5 || first.Votes != 3340 {
		t.Errorf("рейтинг = %v (%d голосів), очікував 9.5 (3340 голосів)", first.Rating, first.Votes)
	}
	if !first.HasDub || !first.HasSub {
		t.Errorf("HasDub/HasSub = %v/%v, очікував true/true", first.HasDub, first.HasSub)
	}
	if len(first.Studios) < 5 {
		t.Errorf("Studios = %v, очікував щонайменше 5", first.Studios)
	}
	if len(first.Genres) < 3 {
		t.Errorf("Genres = %v, очікував щонайменше 3", first.Genres)
	}
}

func parseSearchFile(t *testing.T, file string) provider.Page {
	t.Helper()
	body, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	page, err := parseSearch(body, "фрірен", 1)
	if err != nil {
		t.Fatalf("parseSearch(%s): %v", file, err)
	}
	return page
}

// Обидві добірки читаються з однієї головної сторінки — фікстура catalog-fresh.html.
func assertCatalogCards(t *testing.T, cards []provider.TitleCard) {
	t.Helper()
	if len(cards) == 0 {
		t.Fatal("каталог порожній")
	}
	if len(cards) > catalogLimit {
		t.Fatalf("len(cards) = %d, ліміт %d", len(cards), catalogLimit)
	}
	for i, card := range cards {
		if card.Provider != providerID {
			t.Errorf("cards[%d].Provider = %q, очікував %q", i, card.Provider, providerID)
		}
		if card.Slug == "" || card.Name == "" || card.URL == "" {
			t.Errorf("cards[%d] неповна: %+v", i, card)
		}
	}
}

func TestCatalogTopSeason(t *testing.T) {
	cards, err := fixtureClient().Catalog(t.Context(), provider.CatalogTopSeason)
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	assertCatalogCards(t, cards)

	const wantFirst = "Реінкарнація безробітного: В інший світ на повному серйозі 3 сезон"
	if cards[0].Name != wantFirst {
		t.Errorf("cards[0].Name = %q, очікував %q", cards[0].Name, wantFirst)
	}
}

func TestCatalogFresh(t *testing.T) {
	cards, err := fixtureClient().Catalog(t.Context(), provider.CatalogFresh)
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	assertCatalogCards(t, cards)

	seen := make(map[string]bool)
	for _, card := range cards {
		if seen[card.Slug] {
			t.Errorf("дубль слага %q", card.Slug)
		}
		seen[card.Slug] = true
	}
	if first := cards[0]; first.Year == 0 || first.EpAired == 0 || len(first.Genres) == 0 || !first.HasDub && !first.HasSub {
		t.Errorf("новинка без метаданих картки: %+v", first)
	}
}

// Головна без жодної знайомої картки — зміна розмітки, а не порожній сезон:
// саме так мовчки зникав би каталог після редизайну.
func TestCatalogWithoutCardsIsProviderError(t *testing.T) {
	client := New(httpx.NewClient(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader("<html><body><main>новий дизайн</main></body></html>"))}, nil
	})))
	for _, kind := range []provider.CatalogKind{provider.CatalogTopSeason, provider.CatalogFresh} {
		if _, err := client.Catalog(t.Context(), kind); !errors.Is(err, errs.ErrProvider) {
			t.Errorf("Catalog(%s) = %v, очікував ErrProvider", kind, err)
		}
	}
}

func TestCatalogUnknownKindIsProviderError(t *testing.T) {
	_, err := fixtureClient().Catalog(t.Context(), provider.CatalogKind("нема-такого"))
	if !errors.Is(err, errs.ErrProvider) {
		t.Fatalf("Catalog error = %v, очікував ErrProvider", err)
	}
}

// Обрізана відповідь: картка без закритих тегів усе одно читається.
func TestSearchTruncatedCard(t *testing.T) {
	const link = `<a href="https://anitube.in.ua/4465-frren-scho-provodzhaye-v-ostannyu-put-1-sezon.html">Фрірен</a>`
	for _, html := range []string{
		`<article class="story"><h2 itemprop="name">` + link + `</h2><div class="story_infa"><dt>Рік виходу аніме:</dt>`,
		`<div class="as-grid"><div class="box"><div class="news_2"><div class="title2">` + link + `</div><div class="news_2_infa"><dt>Рік виходу аніме:</dt>`,
	} {
		page, err := parseSearch([]byte(html), "фрірен", 1)
		if err != nil || len(page.Titles) != 1 {
			t.Errorf("parseSearch(%q) = %d карток, %v", html, len(page.Titles), err)
		}
	}
}

// Судзуме: ієрархія студія→тип→плеєр і тип ДУБЛЯЖ — layout, який зламав би
// парсер, що вірить у фіксований порядок рівнів.
func TestDubLayout(t *testing.T) {
	c := fixtureClient()
	sources, err := c.Sources(t.Context(), CanonicalRef("title-dub-layout"), 1)
	if err != nil {
		t.Fatalf("Sources: %v", err)
	}
	var hasDub bool
	for _, s := range sources {
		if s.Kind == provider.KindDub {
			hasDub = true
			if s.Studio == "" {
				t.Errorf("дубляж без студії: %+v", s)
			}
		}
		if s.Kind == provider.KindSub && s.Studio == "" {
			t.Errorf("sub без студії: %+v", s)
		}
	}
	if !hasDub {
		t.Error("очікував KindDub у фікстурі з розділом ДУБЛЯЖ")
	}
}

// Субтитри в single-release фікстурі мають розпізнаватися як sub, а не вгадуватись.
func TestSingleReleaseIsSub(t *testing.T) {
	c := fixtureClient()
	sources, err := c.Sources(t.Context(), CanonicalRef("title-single-release"), 1)
	if err != nil {
		t.Fatalf("Sources: %v", err)
	}
	for _, s := range sources {
		if s.Kind != provider.KindSub {
			t.Errorf("очікував sub, отримав %q: %+v", s.Kind, s)
		}
	}
}

// «Королівство (2 сезон)» (записано 2026-11-16): плейлист «СУБТИТРИ → ПЛЕЄР
// ASHDI» без рівня студії, а поле «Переклад» сторінки — службове «error».
// Студії немає ніде: усі 39 серій — субтитри з порожньою студією, а не
// студія «error» і не підпис плеєра. Причина — дані сайту, не розбір.
func TestStudioPlaceholderFromSite(t *testing.T) {
	page, err := os.ReadFile("testdata/title-studio-error.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `/xfsearch/translation/error/">error</a>`) {
		t.Fatal("фікстура більше не несе «Переклад: error» — перезапиши тест під новий стан сайту")
	}
	episodes, err := fixtureClient().Episodes(t.Context(), CanonicalRef("title-studio-error"))
	if err != nil {
		t.Fatalf("Episodes: %v", err)
	}
	if len(episodes) != 39 {
		t.Fatalf("серій %d, очікував 39", len(episodes))
	}
	want := []provider.Release{{Studio: "", Kind: provider.KindSub}}
	for _, ep := range episodes {
		if !reflect.DeepEqual(ep.Releases, want) {
			t.Fatalf("серія %d: релізи %+v, очікував %+v", ep.Number, ep.Releases, want)
		}
	}
	// Справжня мітка-студія в плейлисті лишається студією, а службове слово
	// в мітці поступається резервній студії.
	const playlist = `<li data-id="0_0">error</li><li data-id="0_0_0">ПЛЕЄР ASHDI</li>` +
		`<li data-file="https://ashdi.vip/vod/1" data-id="0_0_0">1 серія</li>`
	sources, err := parsePlaylists(playlist, "https://example.invalid", "Glass Moon")
	if err != nil || len(sources) != 1 || sources[0].Studio != "Glass Moon" {
		t.Fatalf("мітка error + резервна студія: %+v, %v", sources, err)
	}
	sources, err = parsePlaylists(playlist, "https://example.invalid", "")
	if err != nil || len(sources) != 1 || sources[0].Studio != "" {
		t.Fatalf("мітка error без резервної студії: %+v, %v", sources, err)
	}
}

func TestFlatPlaylist(t *testing.T) {
	c := fixtureClient()
	ref := CanonicalRef("title-flat-ova")
	episodes, err := c.Episodes(t.Context(), ref)
	if err != nil {
		t.Fatalf("Episodes: %v", err)
	}
	if len(episodes) != 3 {
		t.Fatalf("len(episodes) = %d, очікував 3", len(episodes))
	}
	for i, episode := range episodes {
		if episode.Number != i+1 {
			t.Errorf("episodes[%d].Number = %d, очікував %d", i, episode.Number, i+1)
		}
		want := provider.Release{Studio: "MetalFreak", Kind: provider.KindMulti}
		if len(episode.Releases) != 1 || episode.Releases[0] != want {
			t.Errorf("episodes[%d].Releases = %+v, очікував [%+v]", i, episode.Releases, want)
		}
	}

	sources, err := c.Sources(t.Context(), ref, 1)
	if err != nil {
		t.Fatalf("Sources: %v", err)
	}
	if len(sources) != 1 {
		t.Fatalf("len(sources) = %d, очікував 1", len(sources))
	}
	if sources[0].Embed != "https://tortuga.tw/vod/44420" {
		t.Errorf("Embed = %q", sources[0].Embed)
	}
	if sources[0].Referer != ref.URL {
		t.Errorf("Referer = %q, очікував %q", sources[0].Referer, ref.URL)
	}
}

func TestStudioAndKind(t *testing.T) {
	cases := []struct {
		l1, l2 string
		studio string
		kind   provider.Kind
	}{
		{"ОЗВУЧЕННЯ", "FANVOXUA", "FANVOXUA", provider.KindVoiceover}, // тип→студія
		{"СУБТИТРИ", "Glass Moon", "Glass Moon", provider.KindSub},
		{"Unimay", "ДУБЛЯЖ", "Unimay", provider.KindDub}, // студія→тип
		{"Робота Голосом", "ОЗВУЧЕННЯ", "Робота Голосом", provider.KindVoiceover},
		{"Студія X", "", "Студія X", provider.KindMulti}, // тип невідомий — не вгадуємо sub
		{"", "", "", provider.KindMulti},
	}
	for _, tc := range cases {
		studio, kind := studioAndKind(tc.l1, tc.l2)
		if studio != tc.studio || kind != tc.kind {
			t.Errorf("studioAndKind(%q, %q) = (%q, %q), очікував (%q, %q)",
				tc.l1, tc.l2, studio, kind, tc.studio, tc.kind)
		}
	}
}

func TestEpisodeNumber(t *testing.T) {
	cases := []struct {
		in string
		n  int
		ok bool
	}{
		{"1 серія", 1, true},
		{"25 серія", 25, true},
		{"Фільм", 1, true}, // фільм без номера — серія 1
		{"", 0, false},
	}
	for _, tc := range cases {
		n, ok := episodeNumber(tc.in)
		if n != tc.n || ok != tc.ok {
			t.Errorf("episodeNumber(%q) = (%d, %v), очікував (%d, %v)", tc.in, n, ok, tc.n, tc.ok)
		}
	}
}

// Помилковий HTML не має викликати паніку; неповні гілки пропускаються,
// а плоска гілка може скористатися резервною студією. Плоска гілка без жодної
// студії — реліз із порожньою студією, а не втрачена серія (етап 4.1).
func TestMalformedInputNoPanic(t *testing.T) {
	tests := []struct {
		name           string
		html           string
		fallbackStudio string
		wantStudio     string
		// noStudio — очікується рівно одне джерело з порожньою студією.
		noStudio bool
	}{
		{name: "порожній HTML"},
		{name: "обрізаний HTML", html: "<li"},
		{name: "порожній data-file", html: `<li data-file="">x</li>`},
		{name: "не HTML", html: "не html взагалі"},
		{
			name: "замала глибина",
			html: `<li data-file="https://example.invalid/1" data-id="0">1 серія</li>`,
		},
		{
			name:     "плоский без студії",
			html:     `<li data-file="https://example.invalid/1" data-id="0_0">1 серія</li>`,
			noStudio: true,
		},
		{
			name:           "плоский із службовим словом замість студії",
			html:           `<li data-file="https://example.invalid/1" data-id="0_0">1 серія</li>`,
			fallbackStudio: "error",
			noStudio:       true,
		},
		{
			name:           "плоский із резервною студією",
			html:           `<li data-file="https://example.invalid/1" data-id="0_0">1 серія</li>`,
			fallbackStudio: "X",
			wantStudio:     "X",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sources, err := parsePlaylists(tc.html, "https://example.invalid", tc.fallbackStudio)
			if tc.noStudio {
				if err != nil || len(sources) != 1 || sources[0].Studio != "" {
					t.Fatalf("sources = %+v, err = %v, очікував одне джерело без студії", sources, err)
				}
				return
			}
			if tc.wantStudio == "" {
				if err == nil {
					t.Errorf("parsePlaylists(%q): очікував помилку", tc.html)
				}
				return
			}
			if err != nil {
				t.Fatalf("parsePlaylists: %v", err)
			}
			if len(sources) != 1 || sources[0].Studio != tc.wantStudio {
				t.Errorf("sources = %+v, очікував студію %q", sources, tc.wantStudio)
			}
		})
	}
}

// gridCard — сторінка пошуку з однією карткою.
func gridCard(href, name string) string {
	return `<div class="as-grid"><div class="news_2"><div class="title2"><a href="` + href + `">` + name + `</a></div></div></div>`
}

// URL картки будується зі слага, а не з href: ворожа сторінка не має змоги
// скерувати застосунок на loopback (звідти й фетч, і запис у library.json).
func TestCardURLIgnoresHref(t *testing.T) {
	page, err := parseSearch([]byte(gridCard("http://127.0.0.1:9200/1-x.html", "Тайтл")), "фрірен", 1)
	if err != nil {
		t.Fatalf("parseSearch: %v", err)
	}
	cards := page.Titles
	if len(cards) != 1 {
		t.Fatalf("len(cards) = %d, очікував 1", len(cards))
	}
	if want := baseURL + "/1-x.html"; cards[0].URL != want {
		t.Errorf("URL = %q, очікував %q", cards[0].URL, want)
	}
	if cards[0].Slug != "1-x" {
		t.Errorf("Slug = %q, очікував %q", cards[0].Slug, "1-x")
	}
}

// Слаг із traversal чи не-ascii не має ставати карткою: він потрапив би
// в library.json та в імена файлів кешу.
func TestCardFromAnchorRejectsBadSlug(t *testing.T) {
	for _, href := range []string{
		"https://anitube.in.ua/../../etc/passwd.html",
		"https://anitube.in.ua/4465-фрірен.html",
		"https://anitube.in.ua/frren.html",
	} {
		page, _ := parseSearch([]byte(gridCard(href, "Назва")), "фрірен", 1)
		if len(page.Titles) != 0 {
			t.Errorf("parseSearch(%q) = %+v, очікував порожньо", href, page.Titles)
		}
	}
}

// Назва зі сторінки — недовірений текст: ESC-послідовність у ній перемалювала б термінал.
func TestCardNameIsCleaned(t *testing.T) {
	page, err := parseSearch([]byte(gridCard("https://anitube.in.ua/1-x.html", "Тайтл\x1b[2J")), "фрірен", 1)
	if err != nil {
		t.Fatalf("parseSearch: %v", err)
	}
	cards := page.Titles
	if len(cards) != 1 || cards[0].Name != "Тайтл" {
		t.Fatalf("cards = %+v, очікував назву %q", cards, "Тайтл")
	}
}

func TestRefFromSlug(t *testing.T) {
	ref, err := RefFromSlug("4465-frren-scho-provodzhaye-v-ostannyu-put-1-sezon")
	if err != nil {
		t.Fatalf("RefFromSlug: %v", err)
	}
	if ref.URL != baseURL+"/4465-frren-scho-provodzhaye-v-ostannyu-put-1-sezon.html" {
		t.Errorf("URL = %q", ref.URL)
	}
	for _, slug := range []string{"", "../x", "4465-a/b", "abc"} {
		if _, err := RefFromSlug(slug); !errors.Is(err, errs.ErrProvider) {
			t.Errorf("RefFromSlug(%q) error = %v, очікував ErrProvider", slug, err)
		}
	}
}

// Джерела фетчаться за слагом: URL із library.json/кешу може бути чужим або порожнім.
func TestSourcesIgnoresRefURL(t *testing.T) {
	ref := CanonicalRef("title-flat-ova")
	hostile := provider.TitleRef{Provider: ref.Provider, Slug: ref.Slug, URL: "http://127.0.0.1:9200/evil.html"}
	sources, err := fixtureClient().Sources(t.Context(), hostile, 1)
	if err != nil {
		t.Fatalf("Sources: %v", err)
	}
	if sources[0].Referer != ref.URL {
		t.Errorf("Referer = %q, очікував %q", sources[0].Referer, ref.URL)
	}
}

func TestSourcesInvalidSlugIsProviderError(t *testing.T) {
	_, err := fixtureClient().Sources(t.Context(), provider.TitleRef{Provider: providerID, Slug: "../x"}, 1)
	if !errors.Is(err, errs.ErrProvider) {
		t.Fatalf("Sources error = %v, очікував ErrProvider", err)
	}
}

// Назва читається з КОЖНОЇ форми сторінки тайтлу, а не лише з канонічної:
// саме вона потрапляє в ім'я папки на диску й у бібліотеку.
func TestTitleName(t *testing.T) {
	tests := []struct {
		file string
		want string
	}{
		{"title-multi-studio", "Фрірен, що проводжає в останню путь (1 сезон)"},
		{"title-ongoing", "Фрірен, що проводжає в останню путь (2 сезон)"},
		{"title-single-release", "Покоївка, що лише їсть"},
		{"title-dub-layout", "Судзуме зачиняє двері"},
		{"title-flat-ova", "На бій проти титанів (ОВА-1)"},
		{"title-studio-error", "Королівство (2 сезон)"},
		{"title-franchise", "Атака титанів: Фінальний сезон"},
	}
	if len(tests) != len(canonicalTitles) {
		t.Fatalf("покрито %d фікстур із %d — нова фікстура без випадку в таблиці", len(tests), len(canonicalTitles))
	}
	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			name, err := fixtureClient().TitleName(t.Context(), CanonicalRef(tc.file))
			if err != nil {
				t.Fatalf("TitleName: %v", err)
			}
			if name != tc.want {
				t.Errorf("TitleName = %q, очікував %q", name, tc.want)
			}
		})
	}
}

// Клас помилки називання — той самий, що й у решти запитів: обрив мережі це
// «немає з'єднання», а 503 — «джерело зламалось». UI показує на них різні тексти.
func TestTitleNameErrorClasses(t *testing.T) {
	tests := []struct {
		name      string
		transport http.RoundTripper
		ref       provider.TitleRef
		want      error
	}{
		{
			name: "офлайн",
			transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("мережі немає")}
			}),
			ref:  CanonicalRef("title-multi-studio"),
			want: errs.ErrOffline,
		},
		{
			name: "503",
			transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(bytes.NewReader(nil)), Header: make(http.Header)}, nil
			}),
			ref:  CanonicalRef("title-multi-studio"),
			want: errs.ErrProvider,
		},
		{
			name: "сторінка без заголовка",
			transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("<html><body>сміття</body></html>")), Header: make(http.Header)}, nil
			}),
			ref:  CanonicalRef("title-multi-studio"),
			want: errs.ErrProvider,
		},
		{
			name:      "невалідний слаг",
			transport: FixtureTransport("testdata"),
			ref:       provider.TitleRef{Provider: providerID, Slug: "../x"},
			want:      errs.ErrProvider,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(httpx.NewClient(tc.transport)).TitleName(t.Context(), tc.ref)
			if !errors.Is(err, tc.want) {
				t.Fatalf("TitleName error = %v, очікував %v", err, tc.want)
			}
		})
	}
}

func TestTitleNameStatusReasons(t *testing.T) {
	tests := []struct {
		name       string
		code       int
		retryAfter string
		want       errs.Reason
		delay      time.Duration
	}{
		{"429", 429, "60", errs.ReasonRateLimited, time.Minute},
		{"503", 503, "", errs.ReasonSiteDown, 0},
		{"520", 520, "", errs.ReasonSiteDown, 0},
		{"403", 403, "", errs.ReasonBlocked, 0},
		{"404", 404, "", errs.ReasonUnknown, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := New(httpx.NewClient(roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: tt.code,
					Header:     http.Header{"Retry-After": {tt.retryAfter}},
					Body:       http.NoBody,
				}, nil
			})))
			_, err := client.TitleName(t.Context(), CanonicalRef("title-multi-studio"))
			if !errors.Is(err, errs.ErrProvider) {
				t.Fatalf("TitleName error = %v, очікував ErrProvider", err)
			}
			if got, delay := errs.ReasonOf(err); got != tt.want || delay != tt.delay {
				t.Fatalf("ReasonOf(%v) = (%q, %v), очікував (%q, %v)", err, got, delay, tt.want, tt.delay)
			}
		})
	}
}

func TestTitleNameTransportReasons(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want errs.Reason
	}{
		{"тайм-аут", &net.DNSError{IsTimeout: true}, errs.ReasonTimeout},
		{"вичерпано час контексту", context.DeadlineExceeded, errs.ReasonTimeout},
		{"помилка DNS", &net.DNSError{IsNotFound: true}, errs.ReasonUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := New(httpx.NewClient(roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, tt.err
			})))
			_, err := client.TitleName(t.Context(), CanonicalRef("title-multi-studio"))
			if !errs.Offline(err) {
				t.Fatalf("TitleName error = %v, очікував помилку з'єднання", err)
			}
			if got, delay := errs.ReasonOf(err); got != tt.want || delay != 0 {
				t.Fatalf("ReasonOf(%v) = (%q, %v), очікував (%q, 0)", err, got, delay, tt.want)
			}
		})
	}
}

func TestSearchStatusReason(t *testing.T) {
	client := New(httpx.NewClient(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
	})))
	_, err := client.Search(t.Context(), "фрірен", 1)
	if got, delay := errs.ReasonOf(err); got != errs.ReasonSiteDown || delay != 0 {
		t.Fatalf("ReasonOf(%v) = (%q, %v), очікував site_down без затримки", err, got, delay)
	}
}

// Назва зі сторінки — недовірений текст (те саме правило, що й для карток).
func TestParseTitleNameIsCleaned(t *testing.T) {
	_, name, err := parseNamedTitlePage([]byte("<h2 id-mal=\"\">Тайтл\x1b[2J<ul class=\"reset moder\"><li>ред.</li></ul></h2>"), baseURL)
	if err != nil {
		t.Fatalf("parseTitleName: %v", err)
	}
	if name != "Тайтл" {
		t.Fatalf("parseTitleName = %q, очікував %q", name, "Тайтл")
	}
}
