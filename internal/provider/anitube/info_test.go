package anitube

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/provider"
)

var _ provider.Informer = (*Client)(nil)

func TestInfo(t *testing.T) {
	const (
		frierenFirst  = "4465-frren-scho-provodzhaye-v-ostannyu-put-1-sezon"
		frierenSecond = "5663-frren-scho-provodzhaye-v-ostannyu-put-2-sezon"
	)
	tests := []struct {
		file, name, original string
		year, aired, total   int
		genres               []string
		rating               float64
		votes                int
		related              []string
		next                 string
		poster               bool
	}{
		{
			file: "title-franchise", name: "Атака титанів: Фінальний сезон",
			original: "Shingeki no Kyojin: The Final Season", year: 2020, aired: 16, total: 16,
			genres: []string{"Бойовик", "Війна", "Детектив", "Драма", "Фентезі", "Шьонен"}, rating: 9.3, votes: 864,
			related: []string{
				"1759-na-by-proti-titanv", "1917-na-by-proti-titanv-ova", "3168-ataka-titanv-vtrachen-dvchata",
				"2117-ataka-titanv-ova-2", "2822-ataka-titanv-2", "3229-ataka-titanv-sezon-3",
				"3386-ataka-titanv-sezon-3-chastina-2",
				"3911-ataka-titanv-fnalniy-sezon-sezon-4-chastina-2", "4239-ataka-titanv-fnalniy-sezon-sezon-4-chastina-3",
			},
			next: "3911-ataka-titanv-fnalniy-sezon-sezon-4-chastina-2", poster: true,
		},
		{
			file: "title-ongoing", name: "Фрірен, що проводжає в останню путь (2 сезон)",
			original: "Sousou no Frieren 2nd Season", year: 2026, aired: 10, total: 10,
			genres: []string{"Драма", "Пригоди", "Фентезі"}, rating: 9.4, votes: 1173,
			related: []string{"4640-zaklinannya-frren", frierenFirst}, poster: true,
		},
		{
			file: "title-multi-studio", name: "Фрірен, що проводжає в останню путь (1 сезон)",
			original: "Sousou no Frieren", year: 2023, aired: 28, total: 28,
			genres: []string{"Драма", "Пригоди", "Фентезі", "Шьонен"}, rating: 9.5, votes: 3340,
			related: []string{"4640-zaklinannya-frren", frierenSecond}, poster: true,
		},
		{
			file: "title-studio-error", name: "Королівство (2 сезон)",
			original: "Kingdom 2nd Season", year: 2013, aired: 39, total: 39,
			genres: []string{"Бойовик", "Війна", "Історія", "Сейнен"}, rating: 8.7, votes: 39,
			related: []string{"2621-korolvstvo", "3807-korolvstvo-sezon-3", "5098-korolvstvo-4", "4631-korolvstvo-5", "5538-korolvstvo-6-sezon"},
			poster:  true,
		},
		{
			file: "title-dub-layout", name: "Судзуме зачиняє двері",
			original: "Suzume no Tojimari", year: 2022, aired: 1, total: 1,
			genres: []string{"Пригоди", "Фентезі"}, rating: 9.3, votes: 655, poster: true,
		},
		{
			file: "title-single-release", name: "Покоївка, що лише їсть",
			original: "Maid-san wa Taberu dake", year: 2026, aired: 12, total: 12,
			genres: []string{"Буденність", "Комедія"}, rating: 7.6, votes: 16, poster: true,
		},
		{
			file: "title-flat-ova", name: "На бій проти титанів (ОВА-1)",
			original: "Shingeki no Kyojin (OVA)", year: 2013, aired: 3, total: 3,
			genres: []string{"Бойовик", "Драма", "Фантастика", "Шьонен"}, rating: 8.9, votes: 364,
			related: []string{
				"1759-na-by-proti-titanv", "2117-ataka-titanv-ova-2", "2822-ataka-titanv-2",
				"3168-ataka-titanv-vtrachen-dvchata", "3229-ataka-titanv-sezon-3",
				"3386-ataka-titanv-sezon-3-chastina-2", "3700-ataka-titanv-fnalniy-sezon",
				"3911-ataka-titanv-fnalniy-sezon-sezon-4-chastina-2", "4239-ataka-titanv-fnalniy-sezon-sezon-4-chastina-3",
			},
			poster: true,
		},
		{
			file: "title-synthetic-ongoing", name: "Синтетичний онгоїнг",
			original: "Synthetic Original", year: 2026, aired: 9,
			genres: []string{"Драма", "Пригоди"}, rating: 8.5, votes: 42,
			related: []string{"9000001-synthetic-hosts"}, poster: true,
		},
		{
			file: "title-synthetic-hosts", name: "Синтетичний тайтл (хости)",
		},
	}
	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			var slug string
			for _, fixture := range fixtureTitles() {
				if fixture.File == tc.file {
					slug = fixture.Slug
					break
				}
			}
			ref, err := RefFromSlug(slug)
			if err != nil {
				t.Fatal(err)
			}
			fixtures := FixtureTransport("testdata")
			requests := 0
			client := New(httpx.NewClient(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.Method != http.MethodGet || req.URL.String() != ref.URL {
					t.Errorf("запит = %s %s, очікував GET %s", req.Method, req.URL, ref.URL)
				}
				return fixtures.RoundTrip(req)
			})))
			info, err := client.Info(t.Context(), provider.TitleRef{Slug: slug})
			if err != nil {
				t.Fatalf("Info: %v", err)
			}
			if requests != 1 {
				t.Errorf("запитів = %d, очікував один", requests)
			}
			ref.Name = tc.name
			if info.TitleRef != ref || info.OriginalName != tc.original {
				t.Errorf("TitleRef = %+v, OriginalName = %q, очікував %+v і %q", info.TitleRef, info.OriginalName, ref, tc.original)
			}
			if info.Year != tc.year || info.EpAired != tc.aired || info.EpTotal != tc.total {
				t.Errorf("рік і серії = %d, %d/%d, очікував %d, %d/%d", info.Year, info.EpAired, info.EpTotal, tc.year, tc.aired, tc.total)
			}
			if !slices.Equal(info.Genres, tc.genres) {
				t.Errorf("Genres = %q, очікував %q", info.Genres, tc.genres)
			}
			if info.Rating != tc.rating || info.Votes != tc.votes {
				t.Errorf("Rating/Votes = %g/%d, очікував %g/%d", info.Rating, info.Votes, tc.rating, tc.votes)
			}
			if tc.poster && !strings.HasPrefix(info.Poster, "https://anitube.in.ua/") || !tc.poster && info.Poster != "" {
				t.Errorf("Poster = %q, очікував постер: %t", info.Poster, tc.poster)
			}
			var related []string
			for _, item := range info.Related {
				related = append(related, item.Slug)
				if item.Provider != ref.Provider || item.URL != titleURL(item.Slug) || item.Name == "" {
					t.Errorf("неповне посилання франшизи: %+v", item)
				}
			}
			next := ""
			if info.Next != nil {
				next = info.Next.Slug
			}
			if next != tc.next {
				t.Errorf("Next = %q, очікував %q", next, tc.next)
			}
			if !slices.Equal(related, tc.related) {
				t.Errorf("Related slugs = %q, очікував %q", related, tc.related)
			}
		})
	}
}

func TestInfoOptionalFieldFallbacks(t *testing.T) {
	const page = `<meta property="og:image" content="/poster.jpg">
		<div class="rcol"><h2 id-mal="">Тайтл</h2><div class="story_c_r">
		<strong>Рік виходу аніме:</strong> <a>2026</a>
		<strong>Жанр:</strong> <a>Драма</a>
		</div></div>
		<a class="email-link" href="mailto:?subject=Тайтл / Email%20Original / Subtitle&amp;body=посилання"></a>
		<span class="story_post"><img src="https://example.test/poster.jpg"></span>
		<a href="https://example.test/1-foreign.html"><article class="news fran"><span class="link">Інший сайт</span></article></a>
		<a href="https://anitube.in.ua/invalid.html"><article class="news fran"><span class="link">Невалідний слаг</span></article></a>
		<a href="https://anitube.in.ua/1-related.html"><article class="news fran"><img alt="Інший тайтл"></article></a>
		<a href="https://anitube.in.ua/1-related.html"><article class="news fran"><span class="link">Дублікат</span></article></a>`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "title-synthetic-hosts.html"), []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	client := New(httpx.NewClient(FixtureTransport(dir)))
	info, err := client.Info(t.Context(), provider.TitleRef{Slug: "9000001-synthetic-hosts"})
	if err != nil {
		t.Fatal(err)
	}
	if info.OriginalName != "Email Original / Subtitle" || info.Poster != "https://anitube.in.ua/poster.jpg" {
		t.Errorf("OriginalName = %q, Poster = %q", info.OriginalName, info.Poster)
	}
	if info.Year != 2026 || !slices.Equal(info.Genres, []string{"Драма"}) {
		t.Errorf("Year = %d, Genres = %q", info.Year, info.Genres)
	}
	want, err := RefFromSlug("1-related")
	if err != nil {
		t.Fatal(err)
	}
	want.Name = "Інший тайтл"
	if !slices.Equal(info.Related, []provider.TitleRef{want}) {
		t.Errorf("Related = %+v, очікував %+v", info.Related, want)
	}
}

func TestInfoRequiresTitleName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "title-synthetic-hosts.html"), []byte("<h2>Інший заголовок</h2>"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := New(httpx.NewClient(FixtureTransport(dir)))
	ref := provider.TitleRef{Slug: "9000001-synthetic-hosts"}
	_, err := client.Info(t.Context(), ref)
	_, nameErr := client.TitleName(t.Context(), ref)
	if !errors.Is(err, errs.ErrProvider) || nameErr == nil || err.Error() != nameErr.Error() {
		t.Errorf("помилка Info = %v, помилка TitleName = %v", err, nameErr)
	}
}

func TestParseTitleEpisodes(t *testing.T) {
	for _, tc := range []struct {
		text         string
		aired, total int
	}{
		{"9 з ХХ", 9, 0},
		{"9 з XX", 9, 0},
		{"9 з невідомо", 9, 0},
		{"8 з 12 (24 хв.)", 8, 12},
		{"26 з 26 + ОВА", 26, 26},
		{"12", 12, 12},
		{"", 0, 0},
	} {
		t.Run(tc.text, func(t *testing.T) {
			aired, total := parseTitleEpisodes(tc.text)
			if aired != tc.aired || total != tc.total {
				t.Errorf("parseTitleEpisodes(%q) = %d/%d, очікував %d/%d", tc.text, aired, total, tc.aired, tc.total)
			}
		})
	}
}

// Порядок перегляду: доповнення (afc--ext) не стає «наступним», а після
// останнього тайтлу основної лінії наступного немає.
func TestRelatedTitlesNext(t *testing.T) {
	card := func(class, slug string) string {
		if slug == "" {
			return `<div class="afc ` + class + `"><div class="afc-a"><span class="afc-title">Поточний</span></div></div>`
		}
		return `<div class="afc ` + class + `"><a class="afc-a" href="https://anitube.in.ua/` + slug + `.html"><span class="afc-title">Т` + slug + `</span></a></div>`
	}
	const cur = "afc--main afc--cur"
	for _, tc := range []struct{ name, cards, want string }{
		{"доповнення пропускається", card("afc--main", "1-a") + card(cur, "") + card("afc--ext", "2-b") + card("afc--main", "3-c"), "3-c"},
		{"останній сезон", card("afc--main", "1-a") + card(cur, "") + card("afc--ext", "2-b"), ""},
		{"поточного у блоці немає", card("afc--main", "1-a"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<div class="afc-grid">` + tc.cards + `</div>`))
			if err != nil {
				t.Fatal(err)
			}
			base, err := url.Parse(baseURL)
			if err != nil {
				t.Fatal(err)
			}
			_, next := relatedTitles(doc, base, "9-current")
			got := ""
			if next != nil {
				got = next.Slug
			}
			if got != tc.want {
				t.Errorf("next = %q, очікував %q", got, tc.want)
			}
		})
	}
}
