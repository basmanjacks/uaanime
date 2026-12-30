// Package filmsite — спільна частина сайтів фільмів: запити, перевірка слага,
// рік у назві, класифікація помилок. Пакет окремого сайту описує лише свою
// розмітку (Rules) і нічого більше.
package filmsite

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// Rules — чим один сайт відрізняється від іншого.
type Rules struct {
	ID   string // потрапляє в дані користувача і в title-id команд («kinovezha:<слаг>»)
	Name string
	Base string // https://сайт, без слеша в кінці

	// PagePath — шлях сторінки фільму за слагом. Адреса завжди будується зі слага
	// й ніколи не береться з розмітки чи з диска.
	PagePath func(slug string) string
	// SearchPath — шлях сторінки пошуку; "" — такої сторінки сайт не має.
	SearchPath func(query string, page int) string
	Search     func(doc *goquery.Document) (cards []Card, hasMore bool, err error)
	Film       func(doc *goquery.Document) (Page, error)
}

// Card — картка видачі так, як її написав сайт.
type Card struct {
	Slug, Title, Original string
	Year                  int
	Rating                float64
}

// Page — сторінка фільму так, як її написав сайт.
type Page struct {
	Title, Original string
	Year            int
	Rating          float64
	Genres          []string
	Poster          string
	// Sound — що сайт каже про озвучення; "" — нічого.
	Sound string
	// Player — адреса плеєра з фільмом (не трейлера); "" — фільму ще немає.
	Player string
}

type Client struct {
	rules Rules
	http  *http.Client
}

func New(httpClient *http.Client, rules Rules) *Client {
	return &Client{rules: rules, http: httpClient}
}

func (c *Client) ID() string   { return c.rules.ID }
func (c *Client) Name() string { return c.rules.Name }

func (c *Client) pageURL(slug string) string { return c.rules.Base + c.rules.PagePath(slug) }

// RefFromSlug відновлює TitleRef зі слага: він міг прийти з аргументу команди чи
// library.json, тому перевіряється тут.
func (c *Client) RefFromSlug(slug string) (provider.TitleRef, error) {
	if !provider.ValidSlug(slug) {
		return provider.TitleRef{}, fmt.Errorf("невалідний title-id %q: %w", slug, errs.ErrProvider)
	}
	return provider.TitleRef{Provider: c.rules.ID, Slug: slug, URL: c.pageURL(slug)}, nil
}

func (c *Client) Search(ctx context.Context, query string, page int) (provider.Page, error) {
	path := c.rules.SearchPath(query, page)
	if path == "" {
		return provider.Page{}, nil
	}
	doc, err := c.get(ctx, path)
	if err != nil {
		return provider.Page{}, fmt.Errorf("пошук %s: %w", c.rules.ID, err)
	}
	cards, more, err := c.rules.Search(doc)
	if err != nil {
		return provider.Page{}, fmt.Errorf("пошук %s: %w", c.rules.ID, err)
	}
	found := provider.Page{HasMore: more}
	for _, card := range cards {
		ref, err := c.RefFromSlug(card.Slug)
		ref.Name = withYear(provider.CleanText(card.Title), card.Year)
		if err != nil || ref.Name == "" {
			continue // одна зіпсована картка не ховає решти
		}
		found.Titles = append(found.Titles, provider.TitleCard{
			TitleRef: ref, OriginalName: provider.CleanText(card.Original), Year: card.Year,
			EpAired: 1, EpTotal: 1, Rating: card.Rating,
		})
	}
	return found, nil
}

func (c *Client) Film(ctx context.Context, ref provider.TitleRef) (provider.Film, error) {
	ref, err := c.RefFromSlug(ref.Slug)
	if err != nil {
		return provider.Film{}, err
	}
	doc, err := c.get(ctx, c.rules.PagePath(ref.Slug))
	if err != nil {
		return provider.Film{}, fmt.Errorf("сторінка фільму %s: %w", ref.Slug, err)
	}
	page, err := c.rules.Film(doc)
	if err != nil {
		return provider.Film{}, fmt.Errorf("%s: %w", ref.Slug, err)
	}
	title := provider.CleanText(page.Title)
	if title == "" {
		return provider.Film{}, fmt.Errorf("%s: назви не знайдено (сайт змінив розмітку?): %w", ref.Slug, errs.ErrProvider)
	}
	ref.Name = withYear(title, page.Year)
	film := provider.Film{Info: provider.CleanInfo(provider.TitleInfo{
		TitleRef: ref, OriginalName: page.Original, Year: page.Year, EpAired: 1, EpTotal: 1,
		Genres: page.Genres, Rating: page.Rating, Poster: c.sameHost(page.Poster),
	})}
	if page.Player == "" {
		return film, nil
	}
	embed, err := c.embedURL(page.Player)
	if err != nil {
		return provider.Film{}, fmt.Errorf("%s: %w", ref.Slug, err)
	}
	film.Sources = []provider.Source{{Kind: kindOf(page.Sound), Embed: embed, Referer: ref.URL, Episode: 1}}
	return film, nil
}

// kindOf: сайти пишуть озвучення вільним текстом, тому впевнено видно лише одне —
// що крім субтитрів нічого немає. Решта — KindMulti: вигадувати тип не можна, а
// варіанти того самого фільму з різних сайтів мають лишатися взаємозамінними.
func kindOf(sound string) provider.Kind {
	sound = strings.ToLower(provider.CleanText(sound))
	if !strings.Contains(sound, "субтитр") {
		return provider.KindMulti
	}
	for _, voiced := range []string{"закадров", "дубл", "голосий", "озвуч", "dub", "mvo", "dvo", "avo"} {
		if strings.Contains(sound, voiced) {
			return provider.KindMulti
		}
	}
	return provider.KindSub
}

// embedURL — абсолютна https-адреса плеєра. Власний плеєр сайту (відносний шлях)
// теж проходить: чи вміє його хтось, вирішують екстрактори.
func (c *Client) embedURL(raw string) (string, error) {
	base, err := url.Parse(c.rules.Base)
	if err != nil {
		return "", fmt.Errorf("адреса сайту: %w: %w", errs.ErrProvider, err)
	}
	link, err := base.Parse(strings.TrimSpace(raw))
	if err != nil || link.Scheme != "https" || link.User != nil {
		return "", fmt.Errorf("адреса плеєра %q (сайт змінив розмітку?): %w", raw, errs.ErrProvider)
	}
	return link.String(), nil
}

func (c *Client) sameHost(raw string) string {
	base, _ := url.Parse(c.rules.Base)
	if link := provider.SameHostURL(base, raw); link != nil && link.Scheme == "https" {
		return link.String()
	}
	return ""
}

func (c *Client) get(ctx context.Context, path string) (*goquery.Document, error) {
	body, err := c.fetch(ctx, c.rules.Base+path)
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("розбір HTML: %w: %w", errs.ErrProvider, err)
	}
	return doc, nil
}

func (c *Client) fetch(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("створення запиту %s: %w: %w", rawURL, errs.ErrProvider, err)
	}
	req.Header.Set("User-Agent", httpx.UserAgent)
	req.Header.Set("Referer", c.rules.Base+"/")
	req.Header.Set("Accept-Language", "uk-UA,uk;q=0.9,en;q=0.5")
	body, err := httpx.Do(c.http, req)
	return body, httpx.SiteErr(err)
}

// withYear: рік завжди в назві («Сам удома (1990)»), бо ремейки й однойменні
// фільми мають різнитися всюди, де видно саму лише назву.
func withYear(name string, year int) string {
	if name == "" || year == 0 {
		return name
	}
	suffix := " (" + strconv.Itoa(year) + ")"
	return strings.TrimSuffix(name, suffix) + suffix
}
