// Package kinovezha — провайдер фільмів kinovezha.tv (DLE-двигун).
//
// Структура сайту, перевірена 2026-12-30:
//   - пошук: GET /index.php?do=search&subaction=search&story=…&search_start=N&result_from=M,
//     по 12 карток div.movie-item у #dle-content. Пагінація — #pagination: <span> —
//     поточна сторінка, <a> — решта. За останньою сторінкою карток і пагінації немає.
//     Рядок .message-info каже, скільки знайдено; без результатів його нема;
//   - сторінка фільму: h1.inner-page__title, .inner-page__subtitle (назва мовою
//     оригіналу), поля ul.inner-page__list li «<span>Рік:</span> …». Перший жанр веде
//     на /films/ або /series/ — лише так і видно, що це серіал (у картці пошуку — ні);
//   - плеєр: вкладки .tabs-block__select--player span («Плеєр», «Трейлер», «Відгуки»)
//     і блоки .tabs-block__content у тому ж порядку. Трейлер лежить на тому самому
//     відеохості й виглядає як фільм, тому embed береться лише з вкладки «Плеєр»;
//   - хто озвучував, сайт не каже ніде: студія порожня, тип — KindMulti.
//
// Фільм — тайтл з однією серією. Рік завжди в назві («Сам удома (1990)»): ремейки й
// однойменні фільми мають різнитися всюди, де видно саму лише назву.
package kinovezha

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// ID — ідентифікатор у даних користувача і в title-id команд («kinovezha:<слаг>»).
const ID = "kinovezha"

const (
	providerName  = "КіноВежа"
	baseURL       = "https://kinovezha.tv"
	searchPerPage = 12
	filmEpisode   = 1 // єдина «серія» фільму
)

type Client struct {
	http *http.Client
}

func New(httpClient *http.Client) *Client {
	return &Client{http: httpClient}
}

func (c *Client) ID() string          { return ID }
func (c *Client) Name() string        { return providerName }
func (c *Client) Caps() provider.Caps { return provider.Caps{Search: true} }

// titleURL будується лише зі слага й ніколи не береться з розмітки чи з диска.
func titleURL(slug string) string { return baseURL + "/" + slug + ".html" }

// RefFromSlug відновлює TitleRef зі слага: він міг прийти з аргументу команди чи
// library.json, тому перевіряється тут.
func RefFromSlug(slug string) (provider.TitleRef, error) {
	if !provider.ValidSlug(slug) {
		return provider.TitleRef{}, fmt.Errorf("невалідний title-id %q: %w", slug, errs.ErrProvider)
	}
	return provider.TitleRef{Provider: ID, Slug: slug, URL: titleURL(slug)}, nil
}

// searchURL — спільна для пошуку й запису фікстур.
func searchURL(story string, page int) string {
	q := url.Values{"do": {"search"}, "subaction": {"search"}, "story": {story}}
	if page > 1 {
		q.Set("search_start", strconv.Itoa(page))
		q.Set("result_from", strconv.Itoa((page-1)*searchPerPage+1))
	}
	return baseURL + "/index.php?" + q.Encode()
}

func (c *Client) Search(ctx context.Context, q string, page int) (provider.Page, error) {
	body, err := c.get(ctx, searchURL(q, page))
	if err != nil {
		return provider.Page{}, fmt.Errorf("пошук фільмів: %w", err)
	}
	return parseSearch(body)
}

// Catalog: добірок фільмів застосунок не показує (Caps().Catalog == false).
func (c *Client) Catalog(_ context.Context, kind provider.CatalogKind) ([]provider.TitleCard, error) {
	return nil, fmt.Errorf("каталогу %q немає: %w", kind, errs.ErrProvider)
}

func (c *Client) Episodes(ctx context.Context, ref provider.TitleRef) ([]provider.Episode, error) {
	sources, err := c.TitleSources(ctx, ref)
	if err != nil {
		return nil, err
	}
	return provider.EpisodesFromSources(sources), nil
}

func (c *Client) Sources(ctx context.Context, ref provider.TitleRef, episode int) ([]provider.Source, error) {
	if episode != filmEpisode {
		return nil, fmt.Errorf("фільм %s не має серії %d: %w", ref.Slug, episode, errs.ErrNoStream)
	}
	return c.TitleSources(ctx, ref)
}

// TitleSources — єдиний варіант перегляду: більше одного плеєра сайт не дає.
func (c *Client) TitleSources(ctx context.Context, ref provider.TitleRef) ([]provider.Source, error) {
	doc, err := c.filmPage(ctx, ref.Slug)
	if err != nil {
		return nil, err
	}
	embed, err := playerEmbed(doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref.Slug, err)
	}
	return []provider.Source{{
		Kind: provider.KindMulti, Embed: embed, Referer: titleURL(ref.Slug), Episode: filmEpisode,
	}}, nil
}

func (c *Client) TitleName(ctx context.Context, ref provider.TitleRef) (string, error) {
	doc, err := c.filmPage(ctx, ref.Slug)
	if err != nil {
		return "", err
	}
	return filmName(doc)
}

func (c *Client) Info(ctx context.Context, ref provider.TitleRef) (provider.TitleInfo, error) {
	doc, err := c.filmPage(ctx, ref.Slug)
	if err != nil {
		return provider.TitleInfo{}, err
	}
	name, err := filmName(doc)
	if err != nil {
		return provider.TitleInfo{}, err
	}
	info := provider.TitleInfo{
		TitleRef:     provider.TitleRef{Provider: ID, Slug: ref.Slug, Name: name, URL: titleURL(ref.Slug)},
		OriginalName: doc.Find(".inner-page__subtitle").First().Text(),
		Year:         filmYear(doc),
		EpAired:      filmEpisode,
		EpTotal:      filmEpisode,
		Rating:       rating(doc.Find(".inner-page__img").First()),
		Poster:       poster(doc),
	}
	// Перший «жанр» — розділ сайту («Фільм»), а не жанр.
	field(doc, "Жанр:").Find("a").Each(func(i int, link *goquery.Selection) {
		if i > 0 {
			info.Genres = append(info.Genres, link.Text())
		}
	})
	return provider.CleanInfo(info), nil
}

// filmPage — сторінка фільму; серіал тут закінчується зрозумілою помилкою.
func (c *Client) filmPage(ctx context.Context, slug string) (*goquery.Document, error) {
	ref, err := RefFromSlug(slug)
	if err != nil {
		return nil, err
	}
	body, err := c.get(ctx, ref.URL)
	if err != nil {
		return nil, fmt.Errorf("сторінка фільму: %w", err)
	}
	doc, err := parseHTML(body)
	if err != nil {
		return nil, err
	}
	section, _ := field(doc, "Жанр:").Find("a[href]").First().Attr("href")
	if strings.HasSuffix(section, "/series/") {
		return nil, fmt.Errorf("%s: %w", slug, errs.ErrSeries)
	}
	return doc, nil
}

// parseSearch — сторінка пошуку цілком. Нуль карток означає «нічого не знайдено»
// лише тоді, коли сайт і сам не обіцяє результатів на цій сторінці; інакше
// змінилась розмітка, і порожній список брехав би.
func parseSearch(body []byte) (provider.Page, error) {
	doc, err := parseHTML(body)
	if err != nil {
		return provider.Page{}, err
	}
	content := doc.Find("#dle-content")
	if cards := filmCards(content.Find("div.movie-item")); len(cards) > 0 {
		more := content.Find("#pagination span").NextAllFiltered("a").Length() > 0
		return provider.Page{Titles: cards, HasMore: more}, nil
	}
	if content.Find("div.search-page").Length() == 0 || promisesResults(content.Find(".message-info").Text()) {
		return provider.Page{}, fmt.Errorf("пошук фільмів: карток не знайдено (сайт змінив розмітку?): %w", errs.ErrProvider)
	}
	return provider.Page{}, nil
}

var reResultRange = regexp.MustCompile(`Результати запиту (\d+) - (\d+)`)

// promisesResults: «знайдено 28 відповідей (Результати запиту 13 - 24)». За
// останньою сторінкою діапазон вивернутий («97 - 96») — там справді порожньо.
func promisesResults(message string) bool {
	m := reResultRange.FindStringSubmatch(provider.CleanText(message))
	if m == nil {
		return false
	}
	from, _ := strconv.Atoi(m[1])
	to, _ := strconv.Atoi(m[2])
	return from <= to
}

var (
	reSlug = regexp.MustCompile(`/(\d+-[A-Za-z0-9_-]+)\.html$`)
	reYear = regexp.MustCompile(`/year/(\d{4})/`)
)

// filmCards — картки видачі (перевірено 2026-12-30):
//
//	<div class="movie-item"><div class="movie-item__inner">
//	  <a class="movie-item__link" href="https://kinovezha.tv/307-sam-udoma-1990ff.html">
//	    … <div class="movie-item__label" data-value="7.6">7.6</div> …
//	    <div class="movie-item__title">Сам удома</div></a>
//	  <div class="movie-item__meta"><span><a href="…/year/1990/">1990</a></span>
//	    <span>Home Alone</span></div>
//
// З href береться лише слаг: адреса будується наново.
func filmCards(rows *goquery.Selection) []provider.TitleCard {
	var cards []provider.TitleCard
	rows.Each(func(_ int, row *goquery.Selection) {
		href, _ := row.Find("a.movie-item__link[href]").First().Attr("href")
		slug := reSlug.FindStringSubmatch(href)
		name := provider.CleanText(row.Find(".movie-item__title").First().Text())
		if slug == nil || name == "" {
			return
		}
		year := linkedYear(row.Find(".movie-item__meta"))
		cards = append(cards, provider.TitleCard{
			TitleRef: provider.TitleRef{
				Provider: ID, Slug: slug[1], Name: withYear(name, year), URL: titleURL(slug[1]),
			},
			Year:    year,
			EpAired: filmEpisode,
			EpTotal: filmEpisode,
			Rating:  rating(row),
		})
	})
	return cards
}

// playerEmbed — адреса плеєра з вкладки «Плеєр». Номер блока дорівнює номеру вкладки.
func playerEmbed(doc *goquery.Document) (string, error) {
	tabs := doc.Find(".tabs-block__select--player span").FilterFunction(func(_ int, tab *goquery.Selection) bool {
		return !tab.HasClass("comm-tab")
	})
	index := -1
	tabs.EachWithBreak(func(i int, tab *goquery.Selection) bool {
		if provider.CleanText(tab.Text()) == "Плеєр" {
			index = i
		}
		return index < 0
	})
	if index < 0 {
		return "", fmt.Errorf("вкладки «Плеєр» немає: %w", errs.ErrNoStream)
	}
	src, _ := doc.Find(".inner-page__player .tabs-block__content").Eq(index).Find("iframe[src]").First().Attr("src")
	if src = strings.TrimSpace(src); !strings.HasPrefix(src, "https://") {
		return "", fmt.Errorf("у вкладці «Плеєр» немає адреси відео (сайт змінив розмітку?): %w", errs.ErrProvider)
	}
	return src, nil
}

func filmName(doc *goquery.Document) (string, error) {
	name := provider.CleanText(doc.Find("h1.inner-page__title").First().Text())
	if name == "" {
		return "", fmt.Errorf("назва фільму: не знайдено h1.inner-page__title (сайт змінив розмітку?): %w", errs.ErrProvider)
	}
	return withYear(name, filmYear(doc)), nil
}

func filmYear(doc *goquery.Document) int { return linkedYear(field(doc, "Рік:")) }

// field — рядок списку «<li><span>Мітка:</span> значення</li>» сторінки фільму.
func field(doc *goquery.Document, label string) *goquery.Selection {
	return doc.Find("ul.inner-page__list li").FilterFunction(func(_ int, li *goquery.Selection) bool {
		return provider.CleanText(li.ChildrenFiltered("span").First().Text()) == label
	}).First()
}

// linkedYear — рік із посилання /year/1990/; 0, якщо його нема.
func linkedYear(s *goquery.Selection) int {
	href, _ := s.Find(`a[href*="/year/"]`).First().Attr("href")
	m := reYear.FindStringSubmatch(href)
	if m == nil {
		return 0
	}
	year, _ := strconv.Atoi(m[1])
	return year
}

func withYear(name string, year int) string {
	if year == 0 {
		return name
	}
	suffix := fmt.Sprintf(" (%d)", year)
	return strings.TrimSuffix(name, suffix) + suffix
}

// rating — оцінка IMDb на постері; «0.0» означає, що її немає.
func rating(s *goquery.Selection) float64 {
	raw, _ := s.Find(".movie-item__label").First().Attr("data-value")
	value, _ := strconv.ParseFloat(raw, 64)
	return value
}

func poster(doc *goquery.Document) string {
	src, _ := doc.Find(".inner-page__img img[src]").First().Attr("src")
	base, _ := url.Parse(baseURL)
	if link := provider.SameHostURL(base, src); link != nil && link.Scheme == "https" {
		return link.String()
	}
	return ""
}

func parseHTML(body []byte) (*goquery.Document, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("розбір HTML: %w: %w", errs.ErrProvider, err)
	}
	return doc, nil
}

func (c *Client) get(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("створення запиту %s: %w: %w", rawURL, errs.ErrProvider, err)
	}
	req.Header.Set("User-Agent", httpx.UserAgent)
	req.Header.Set("Referer", baseURL+"/")
	req.Header.Set("Accept-Language", "uk-UA,uk;q=0.9,en;q=0.5")
	body, err := httpx.Do(c.http, req)
	return body, httpx.SiteErr(err)
}
