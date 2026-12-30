// Package anitube — провайдер для anitube.in.ua (DLE-двигун).
//
// Структура сайту, перевірена 2026-08-31:
//   - пошук (перевірено 2026-12-21, сайт переробив сторінку): GET
//     /index.php?do=search&subaction=search&story=…[&page=N], по 30 карток
//     div.as-grid div.news_2; наступна сторінка є, коли в nav.as-pager стоїть
//     a[rel=next] (page за межами віддає останню сторінку, а не порожню).
//     Без результатів — p.as-empty. До того був POST із картками
//     <article class="story"> по 10 на сторінку — розбір обох лишається;
//   - пошук, що не виконується (перевірено 2026-12-30): на будь-який запит сайт
//     віддає ту саму збережену копію порожньої видачі, див. searchIgnored;
//   - каталог: окремих URL немає — обидві добірки лежать на головній GET /
//     (сезонний топ у div.box з h2 «Найкраще», новинки — у div.news_2);
//   - сторінка тайтлу містить JS-змінну dle_login_hash; id новини — це числовий
//     префікс слага (JS-змінна news_id є не всюди, data-news_id — fallback);
//   - назва тайтлу (перевірено 2026-12-21) — <h1 class="ft-title" id-mal=""> у
//     правій колонці div.rcol (раніше <h2 id-mal="">); див. parseTitleName;
//   - плейлисти (перевірено 2026-09-01): GET /engine/ajax/playlists.php?news_id=N&xfield=playlist&user_hash=H →
//     JSON {success, response}, response — HTML зі <li>: навігаційні (лише data-id)
//     і серії (data-file + data-id);
//   - ієрархія data-id НЕ фіксована: буває тип→студія→плеєр (Фрірен),
//     студія→тип→плеєр (Судзуме) і плоска плеєр→серії без рівнів студії/типу
//     (OVA «Атаки титанів»). Рівень типу визначається за мітками
//     ДУБЛЯЖ/ОЗВУЧЕННЯ/СУБТИТРИ, а студія плоского плейлиста — з поля «Переклад»;
//   - підписи плеєрів («ПЛЕЄР ASHDI», «ПЛЄЕР MOON») містять одруківки — хост
//     визначається з домену data-file, не з підпису;
//   - фільми підписані «Фільм» без номера серії — трактуємо як серію 1;
//   - поле «Переклад» (перевірено 2026-11-16 на «Королівство (2 сезон)», 3733) буває
//     заповнене службовим словом замість студії: <a href=".../xfsearch/translation/error/">error</a>.
//     Таке значення не є студією — див. isPlaceholderStudio.
package anitube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/provider"
)

const (
	providerID    = "anitube"
	providerName  = "AniTube"
	baseURL       = "https://anitube.in.ua"
	searchPerPage = 10 // повна сторінка старої видачі (article.story)
	catalogLimit  = 20
)

type Client struct {
	http *http.Client
}

func New(httpClient *http.Client) *Client {
	return &Client{http: httpClient}
}

func (c *Client) ID() string   { return providerID }
func (c *Client) Name() string { return providerName }
func (c *Client) Caps() provider.Caps {
	return provider.Caps{Search: true, Catalog: true}
}

// titleURL — єдине місце, де народжується URL сторінки тайтлу. Він завжди
// будується зі слага і ніколи не береться з розмітки сайту чи з диска.
func titleURL(slug string) string { return baseURL + "/" + slug + ".html" }

// RefFromSlug відновлює TitleRef з самого слага (для headless-команд,
// де користувач передає title-id без повного URL). Слаг — недовірений вхід,
// тому валідується тим самим шаблоном, що й слаг зі сторінки.
func RefFromSlug(slug string) (provider.TitleRef, error) {
	if !provider.ValidSlug(slug) {
		return provider.TitleRef{}, fmt.Errorf("невалідний title-id %q: %w", slug, errs.ErrProvider)
	}
	return provider.TitleRef{
		Provider: providerID,
		Slug:     slug,
		URL:      titleURL(slug),
	}, nil
}

// reSlug звужений до реального формату DLE (id-слово): широкий `[^/]+` пропускав
// у слаг будь-що, включно з traversal-послідовностями і не-ascii.
var reSlug = regexp.MustCompile(`/(\d+-[A-Za-z0-9_-]+)\.html`)

// searchURL — адреса сторінки пошуку. Її ж використовує запис фікстур: адреса
// мусить бути однією, інакше фікстура перестає відповідати реальному запиту.
func searchURL(story string, page int) string {
	q := url.Values{"do": {"search"}, "subaction": {"search"}, "story": {story}}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	return baseURL + "/index.php?" + q.Encode()
}

// playlistsURL — AJAX-ендпоінт зі списком плейлистів тайтлу (спільний із записом фікстур).
func playlistsURL(newsID, loginHash string) string {
	return fmt.Sprintf("%s/engine/ajax/playlists.php?news_id=%s&xfield=playlist&user_hash=%s",
		baseURL, newsID, loginHash)
}

func (c *Client) Search(ctx context.Context, q string, page int) (provider.Page, error) {
	body, err := c.get(ctx, searchURL(q, page), baseURL+"/")
	if err != nil {
		return provider.Page{}, fmt.Errorf("пошук: %w", err)
	}
	return parseSearch(body, q, page)
}

// parseSearch — сторінка пошуку цілком. Нуль карток — це «нічого не знайдено»
// лише тоді, коли так каже сам сайт. Інакше розмітка змінилась, і мовчазний
// порожній список брехав би: так 2026-12 пошук «не знаходив» нічого, а doctor
// показував, що джерело працює.
//
// q — запит, який надсилали: за ним видно, чи сайт узагалі шукав (searchIgnored).
//
// page — сторінка, яку просили. За межами видачі сайт віддає останню сторінку ще
// раз (перевірено 2026-12-30: nav.as-pager b[aria-current="page"] — її справжній
// номер, без пагінатора це 1), а для викликача там порожньо.
func parseSearch(body []byte, q string, page int) (provider.Page, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return provider.Page{}, fmt.Errorf("пошук: розбір HTML: %w: %w", errs.ErrProvider, err)
	}
	if cards := newsCards(doc.Find("div.as-grid div.news_2")); len(cards) > 0 {
		if page > servedPage(doc) {
			return provider.Page{}, nil
		}
		more := doc.Find("nav.as-pager a[rel=next]").Length() > 0
		return provider.Page{Titles: cards, HasMore: more}, nil
	}
	if cards := storyCards(doc); len(cards) > 0 {
		return provider.Page{Titles: cards, HasMore: len(cards) == searchPerPage}, nil
	}
	if doc.Find("p.as-empty").Length() > 0 {
		if searchIgnored(doc, q) {
			return provider.Page{}, fmt.Errorf("пошук: сайт відповів порожньою видачею, не прочитавши запиту: %w", errs.ErrSearchDown)
		}
		return provider.Page{}, nil
	}
	return provider.Page{}, fmt.Errorf("пошук: ні карток, ні p.as-empty (сайт змінив розмітку?): %w", errs.ErrProvider)
}

// minSearchLen — найкоротший запит, який сайт шукає (dle_min_search на сторінці).
const minSearchLen = 3

// searchIgnored — чи порожня видача є відповіддю не на наш запит. Справжня
// повторює його двічі: form.as-form input[name=story] value="щщщщйцу" і
// «За запитом «щщщщйцу» нічого не знайдено». З 2026-12-22 на домашньому сервері
// (перевірено 2026-12-30) обидва місця порожні за будь-якого запиту: сторінка —
// збережена копія без PHP-сесії, з Last-Modified 2026-12-20.
//
// Порівнюється лише «порожньо / не порожньо»: як сайт чистить запит перед
// показом, невідомо. З тієї ж причини не судимо про закороткі запити.
func searchIgnored(doc *goquery.Document, q string) bool {
	letters := 0
	for _, r := range q {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letters++
		}
	}
	echo, ok := doc.Find("form.as-form input[name=story]").First().Attr("value")
	return letters >= minSearchLen && ok && provider.CleanText(echo) == ""
}

// servedPage — номер сторінки, яку сайт віддав насправді.
func servedPage(doc *goquery.Document) int {
	current := doc.Find(`nav.as-pager b[aria-current="page"]`).First().Text()
	if n, err := strconv.Atoi(provider.CleanText(current)); err == nil {
		return n
	}
	return 1
}

// Catalog: обидві добірки живуть на одній сторінці — головній. Окремих URL для
// них сайт не має, тому вгадані фільтри (/f/year=…) прибрано: один GET "/" і два
// різні парсери блоків.
func (c *Client) Catalog(ctx context.Context, kind provider.CatalogKind) ([]provider.TitleCard, error) {
	var parse func([]byte) ([]provider.TitleCard, error)
	switch kind {
	case provider.CatalogTopSeason:
		parse = parseTopSeason
	case provider.CatalogFresh:
		parse = parseFresh
	default:
		return nil, fmt.Errorf("невідомий каталог %q: %w", kind, errs.ErrProvider)
	}

	body, err := c.get(ctx, baseURL+"/", baseURL+"/")
	if err != nil {
		return nil, fmt.Errorf("каталог %q: %w", kind, err)
	}
	cards, err := parse(body)
	if err != nil {
		return nil, fmt.Errorf("каталог %q: %w", kind, err)
	}
	// Порожнього каталогу на робочій головній не буває: нуль карток означає, що
	// розмітка змінилася, і мовчазне «нічого немає» сховало б поломку.
	if len(cards) == 0 {
		return nil, fmt.Errorf("каталог %q: на головній жодної картки: %w", kind, errs.ErrProvider)
	}
	if len(cards) > catalogLimit {
		cards = cards[:catalogLimit]
	}
	return cards, nil
}

// cardFromAnchor — ідентичність картки (назва й слаг) із посилання; решту полів
// дописує newsCards, а карусель сезонного топу інших даних і не має.
//
// З href береться ЛИШЕ слаг, а URL будується наново: ворожа сторінка могла б
// підсунути href на http://127.0.0.1/… — і застосунок сам сходив би туди
// (allSources) та зберіг би це в library.json.
func cardFromAnchor(link *goquery.Selection) (provider.TitleCard, bool) {
	href, _ := link.Attr("href")
	m := reSlug.FindStringSubmatch(href)
	name := provider.CleanText(link.Text())
	if m == nil || name == "" {
		return provider.TitleCard{}, false
	}
	return provider.TitleCard{TitleRef: provider.TitleRef{
		Provider: providerID, Slug: m[1], Name: name, URL: titleURL(m[1]),
	}}, true
}

// Розмітку головної перевірено 2026-08-31. Сезонний топ:
//
//	<div class="box hidden"><h2>Найкраще<span> аніме літнього сезону</span>…</h2>
//	  <div class="example horizontal"><div class="carousel">…
//	    <ul class="portfolio_items"><li>…<div class="text_content"><a href="…">Назва</a>
//
// Заголовок сезону змінюється разом із сезоном, тому прив'язка — до слова
// «Найкраще», а не до повного тексту h2.
func parseTopSeason(body []byte) ([]provider.TitleCard, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("топ сезону: розбір HTML: %w: %w", errs.ErrProvider, err)
	}
	var cards []provider.TitleCard
	doc.Find("div.box").EachWithBreak(func(_ int, box *goquery.Selection) bool {
		if !strings.Contains(box.Find("h2").First().Text(), "Найкраще") {
			return true
		}
		box.Find("ul.portfolio_items li div.text_content a[href]").Each(func(_ int, link *goquery.Selection) {
			if card, ok := cardFromAnchor(link); ok {
				cards = append(cards, card)
			}
		})
		return false
	})
	return cards, nil
}

// Новинки (перевірено 2026-12-21): після <h2>Новинки…</h2> ідуть повторювані
// div.news_2 — та сама картка, що й у пошуку (див. newsCards).
func parseFresh(body []byte) ([]provider.TitleCard, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("новинки: розбір HTML: %w: %w", errs.ErrProvider, err)
	}
	return newsCards(doc.Find("div.news_2")), nil
}

// newsCards — картка div.news_2, спільна для новинок головної та пошуку
// (перевірено 2026-12-21):
//
//	<div class="news_2"><div class="title2" title="…"><a href="…">Назва</a></div>
//	  … <span class="news_link"><a>Додано 28 СУБ 28 ОЗВ (Glass Moon) / …</a></span>
//	  … <div class="news_2_infa"><dt>Рік виходу аніме:</dt> 2023 <hr>
//	      <dt>Серій:</dt> 28 з 28 (24 хв.) <hr> <dt>Категорія:</dt><dd>…</dd>
//	  … <div class="dubsub">D+S</div>  або  <div class="dub">DUB</div>
//
// Рейтингу тут немає, а жанри є лише на головній. Той самий тайтл трапляється
// двічі, тому дедуплікуємо за слагом зі збереженням порядку.
func newsCards(rows *goquery.Selection) []provider.TitleCard {
	seen := make(map[string]bool)
	var cards []provider.TitleCard
	rows.Each(func(_ int, row *goquery.Selection) {
		card, ok := cardFromAnchor(row.Find("div.title2 a[href]").First())
		if !ok || seen[card.Slug] {
			return
		}
		seen[card.Slug] = true
		info := row.Find("div.news_2_infa").First()
		card.Year, _ = strconv.Atoi(fieldAfterLabel(info, "Рік виходу аніме:"))
		card.Episodes, card.EpAired, card.EpTotal = parseEpisodes(fieldAfterLabel(info, "Серій:"))
		card.Genres = splitTrimmed(fieldAfterLabel(info, "Категорія:"))
		card.HasDub, card.HasSub = dubSub(row)
		card.Studios = parseStudios(row.Find("span.news_link").First().Text())
		cards = append(cards, card)
	})
	return cards
}

// dubSub — позначка картки: «D+S», «DUB» або «SUB» (клас вузла такий самий).
func dubSub(card *goquery.Selection) (dub, sub bool) {
	mark := card.Find("div.dubsub, div.dub, div.sub").First().Text()
	return strings.Contains(mark, "D"), strings.Contains(mark, "S")
}

var (
	reEpisodes = regexp.MustCompile(`(\d+)(?:\s*з\s*(\d+))?`)
	reRating   = regexp.MustCompile(`(\d+[.,]?\d*)\s*/\s*10\D*?(\d+)`)
	reStudio   = regexp.MustCompile(`\(([^)]+)\)`)
)

// storyCards — стара видача пошуку (2026-08-31 … 2026-12): кожна картка — окремий
// article.story з обов'язковим h2[itemprop="name"] a[href]; метадані лежать у
// сусідніх story_infa, story_c_rate, dubsub і story_link усередині тієї ж картки.
func storyCards(doc *goquery.Document) []provider.TitleCard {
	var cards []provider.TitleCard
	doc.Find(`article.story`).Each(func(_ int, article *goquery.Selection) {
		card, ok := cardFromAnchor(article.Find(`h2[itemprop="name"] a[href]`).First())
		if !ok {
			return
		}
		info := article.Find(`div.story_infa`).First()
		card.Year, _ = strconv.Atoi(fieldAfterLabel(info, "Рік виходу аніме:"))
		card.Episodes, card.EpAired, card.EpTotal = parseEpisodes(fieldAfterLabel(info, "Серій:"))
		card.Genres = splitTrimmed(fieldAfterLabel(info, "Категорія:"))

		rateText := strings.ReplaceAll(article.Find(`div.story_c_rate`).First().Text(), "\u00a0", " ")
		if rating := reRating.FindStringSubmatch(rateText); rating != nil {
			card.Rating, _ = strconv.ParseFloat(strings.ReplaceAll(rating[1], ",", "."), 64)
			card.Votes, _ = strconv.Atoi(rating[2])
		}
		card.HasDub, card.HasSub = dubSub(article)
		card.Studios = parseStudios(article.Find(`span.story_link`).First().Text())
		cards = append(cards, card)
	})
	return cards
}

// У story_infa, перевіреному 2026-08-31, значення є сусідніми вузлами після
// dt і закінчуються перед hr; обхід вузлів зберігає також текст поза тегами.
func fieldAfterLabel(info *goquery.Selection, label string) string {
	var value string
	info.Find("dt").EachWithBreak(func(_ int, dt *goquery.Selection) bool {
		if provider.CleanText(dt.Text()) != label || len(dt.Nodes) == 0 {
			return true
		}
		// empty — порожня вибірка того ж документа: AddNodes на ній дає текст
		// одного вузла без NewDocumentFromNode, який будував цілий документ
		// на КОЖНОГО сусіда (а їх у картці десятки).
		empty := dt.Slice(0, 0)
		var parts []string
		for node := dt.Nodes[0].NextSibling; node != nil && node.Data != "hr" && node.Data != "dt"; node = node.NextSibling {
			text := provider.CleanText(empty.AddNodes(node).Text())
			if text != "" {
				parts = append(parts, text)
			}
		}
		value = strings.Join(parts, " ")
		return false
	})
	return value
}

func parseEpisodes(text string) (string, int, int) {
	match := reEpisodes.FindStringSubmatch(text)
	if match == nil {
		return "", 0, 0
	}
	aired, _ := strconv.Atoi(match[1])
	if match[2] == "" {
		return match[1], aired, aired
	}
	total, _ := strconv.Atoi(match[2])
	return match[1] + " з " + match[2], aired, total
}

func splitTrimmed(text string) []string {
	var values []string
	for _, value := range strings.Split(text, ",") {
		if value = provider.CleanText(value); value != "" {
			values = append(values, value)
		}
	}
	return values
}

func parseStudios(text string) []string {
	seen := make(map[string]bool)
	var studios []string
	for _, match := range reStudio.FindAllStringSubmatch(text, -1) {
		studio := provider.CleanText(match[1])
		if studio != "" && !seen[studio] {
			seen[studio] = true
			studios = append(studios, studio)
		}
	}
	return studios
}

func (c *Client) Episodes(ctx context.Context, ref provider.TitleRef) ([]provider.Episode, error) {
	sources, err := c.allSources(ctx, ref)
	if err != nil {
		return nil, err
	}
	return provider.EpisodesFromSources(sources), nil
}

// TitleSources — реалізація provider.TitleSourcer: сайт і так віддає
// плейлисти всіх серій одним запитом, Sources лише фільтрує їх.
func (c *Client) TitleSources(ctx context.Context, ref provider.TitleRef) ([]provider.Source, error) {
	return c.allSources(ctx, ref)
}

func (c *Client) Sources(ctx context.Context, ref provider.TitleRef, episode int) ([]provider.Source, error) {
	all, err := c.allSources(ctx, ref)
	if err != nil {
		return nil, err
	}
	var out []provider.Source
	for _, s := range all {
		if s.Episode == episode {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("серія %d: не знайдено жодного джерела: %w", episode, errs.ErrNoStream)
	}
	return out, nil
}

var (
	reLoginHash  = regexp.MustCompile(`dle_login_hash\s*=\s*'([0-9a-f]+)'`)
	reDataNewsID = regexp.MustCompile(`data-news_id="(\d+)"`)
	reSlugID     = regexp.MustCompile(`^(\d+)-`)
)

// newsID: у DLE слаг завжди починається з id новини («5808-pokoyivka…»);
// JS-змінної news_id на деяких сторінках немає, тому вона не використовується.
// Fallback — атрибут data-news_id блока плейлистів.
func newsID(slug string, page []byte) (string, bool) {
	if m := reSlugID.FindStringSubmatch(slug); m != nil {
		return m[1], true
	}
	if m := reDataNewsID.FindSubmatch(page); m != nil {
		return string(m[1]), true
	}
	return "", false
}

// titlePage завантажує сторінку тайтлу. ref.URL свідомо ігнорується всіма, хто
// сюди приходить: він походить із library.json або з кешу, тобто з диска, і може
// бути порожнім чи вказувати на чужий хост. Єдине надійне поле ідентичності —
// слаг, тому адреса будується з нього.
func (c *Client) titlePage(ctx context.Context, slug string) (page []byte, pageURL string, err error) {
	if !provider.ValidSlug(slug) {
		return nil, "", fmt.Errorf("невалідний слаг %q: %w", slug, errs.ErrProvider)
	}
	pageURL = titleURL(slug)
	page, err = c.get(ctx, pageURL, pageURL)
	if err != nil {
		return nil, "", fmt.Errorf("сторінка тайтлу: %w", err)
	}
	return page, pageURL, nil
}

// TitleName — реалізація provider.Namer поверх тієї самої сторінки тайтлу, яку
// читають Episodes/Sources: іншого джерела назви для ref зі слага немає.
func (c *Client) TitleName(ctx context.Context, ref provider.TitleRef) (string, error) {
	page, pageURL, err := c.titlePage(ctx, ref.Slug)
	if err != nil {
		return "", err
	}
	_, name, err := parseNamedTitlePage(page, pageURL)
	return name, err
}

func parseNamedTitlePage(page []byte, pageURL string) (*goquery.Document, string, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(page))
	if err != nil {
		return nil, "", fmt.Errorf("%s: назва тайтлу: розбір HTML: %w: %w", pageURL, errs.ErrProvider, err)
	}
	name, err := parseTitleName(doc)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", pageURL, err)
	}
	return doc, name, nil
}

// Заголовок сторінки тайтлу (перевірено 2026-12-21; до того вузол був h2):
//
//	<div class="rcol" …><h1 class="ft-title" id-mal="">Фрірен, що проводжає в останню путь (1 сезон)
//	   <ul class="reset moder">…</ul></h1>
//
// Якір — атрибут id-mal, а не тег: у розмітці він рівно один, тоді як решта
// заголовків сторінки несе службовий текст («Дивитися … онлайн», «КОМЕНТАРІ»). og:title і <title>
// дали б ту саму назву з хвостом «українською онлайн», який довелося б різати
// рядковими правилами, — зайва здогадка там, де є чистий вузол. Вкладений
// <ul class="reset moder"> — кнопки модератора, у назву вони не входять.
func parseTitleName(doc *goquery.Document) (string, error) {
	heading := doc.Find("[id-mal]").First()
	heading.Find("ul").Remove()
	name := provider.CleanText(heading.Text())
	if name == "" {
		return "", fmt.Errorf("назва тайтлу: не знайдено [id-mal] (сайт змінив розмітку?): %w", errs.ErrProvider)
	}
	return name, nil
}

func (c *Client) allSources(ctx context.Context, ref provider.TitleRef) ([]provider.Source, error) {
	page, pageURL, err := c.titlePage(ctx, ref.Slug)
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(page))
	if err != nil {
		return nil, fmt.Errorf("сторінка тайтлу: розбір HTML: %w: %w", errs.ErrProvider, err)
	}
	fallbackStudio := provider.CleanText(doc.Find(`a[href*="/xfsearch/translation/"]`).First().Text())
	hashMatch := reLoginHash.FindSubmatch(page)
	id, okID := newsID(ref.Slug, page)
	if hashMatch == nil || !okID {
		return nil, fmt.Errorf("сторінка тайтлу %s: не знайдено dle_login_hash/news_id (сайт змінив розмітку?): %w", pageURL, errs.ErrProvider)
	}

	body, err := c.get(ctx, playlistsURL(id, string(hashMatch[1])), pageURL)
	if err != nil {
		return nil, fmt.Errorf("плейлисти: %w", err)
	}

	var resp struct {
		Success  bool   `json:"success"`
		Response string `json:"response"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("плейлисти: не JSON: %w: %w", errs.ErrProvider, err)
	}
	if !resp.Success {
		return nil, fmt.Errorf("плейлисти: сайт відповів success=false: %w", errs.ErrProvider)
	}
	return parsePlaylists(resp.Response, pageURL, fallbackStudio)
}

func parsePlaylists(playlistHTML, titleURL, fallbackStudio string) ([]provider.Source, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(playlistHTML))
	if err != nil {
		return nil, fmt.Errorf("плейлисти: розбір HTML: %w: %w", errs.ErrProvider, err)
	}

	// Назва студії з будь-якої гілки йде просто в список вибору озвучки, тому
	// чистяться обидва її джерела — мітки плейлиста і резервна студія зі сторінки.
	fallbackStudio = realStudio(provider.CleanText(fallbackStudio))
	labels := map[string]string{}
	doc.Find("li[data-id]").Each(func(_ int, s *goquery.Selection) {
		if _, hasFile := s.Attr("data-file"); hasFile {
			return
		}
		id, _ := s.Attr("data-id")
		labels[id] = provider.CleanText(s.Text())
	})

	var sources []provider.Source
	doc.Find("li[data-file]").Each(func(_ int, s *goquery.Selection) {
		file, _ := s.Attr("data-file")
		branch, _ := s.Attr("data-id")
		if file == "" {
			return
		}
		epNum, ok := episodeNumber(s.Text())
		if !ok {
			return
		}
		parts := strings.Split(branch, "_")
		if len(parts) < 2 {
			return
		}

		var navLabels []string
		for depth := 2; depth < len(parts); depth++ {
			navLabels = append(navLabels, labels[strings.Join(parts[:depth], "_")])
		}

		studio := ""
		kind := provider.KindMulti
		switch len(navLabels) {
		case 0:
			studio = fallbackStudio
		case 1:
			if labelKind, isType := kindFromLabel(navLabels[0]); isType {
				studio, kind = fallbackStudio, labelKind
			} else {
				studio = navLabels[0]
			}
		default:
			studio, kind = studioAndKind(navLabels[0], navLabels[1])
		}
		// Мітка плейлиста, що не є студією, поступається резервній студії
		// зі сторінки тайтлу.
		if studio = realStudio(studio); studio == "" {
			studio = fallbackStudio
		}
		// Останній шанс — мітка самої гілки з серіями (одноповерховий
		// плейлист «студія → серії»). Підпис плеєра чи типу студією не є.
		if studio == "" {
			if label := labels[branch]; !isPlayerLabel(label) {
				if _, isType := kindFromLabel(label); !isType {
					studio = realStudio(label)
				}
			}
		}
		// Студії немає зовсім — реліз однаково існує: порожня студія, а не
		// втрачена серія (ім'я файла тоді без частини «студія»).
		sources = append(sources, provider.Source{
			Studio:  studio,
			Kind:    kind,
			Embed:   file,
			Referer: titleURL,
			Episode: epNum,
		})
	})
	if len(sources) == 0 {
		return nil, fmt.Errorf("плейлисти: не знайдено жодної серії: %w", errs.ErrProvider)
	}
	return sources, nil
}

// studioAndKind розкладає два рівні ієрархії на (студія, тип). Рівень типу
// впізнається за мітками ДУБЛЯЖ/ОЗВУЧЕННЯ/СУБТИТРИ; порядок рівнів на сайті плаває.
func studioAndKind(l1, l2 string) (string, provider.Kind) {
	k1, isType1 := kindFromLabel(l1)
	k2, isType2 := kindFromLabel(l2)
	switch {
	case isType1 && !isType2 && l2 != "":
		return l2, k1
	case isType2 && !isType1 && l1 != "":
		return l1, k2
	case !isType1 && l1 != "" && l2 == "":
		// студія без явного типу — доказів немає, sub не вгадуємо
		return l1, provider.KindMulti
	default:
		return "", provider.KindMulti
	}
}

// placeholderStudios — службові слова, які сайт ставить у поле «Переклад» чи
// мітку плейлиста замість назви студії (порівняння без регістру). Перевірено
// 2026-11-16: «error» у «Королівство (2 сезон)» (3733) — і в полі «Переклад»,
// і як єдина резервна студія для всіх 39 серій.
var placeholderStudios = map[string]bool{"error": true}

// isPlaceholderStudio — це службове слово сайту, а не студія.
func isPlaceholderStudio(s string) bool { return placeholderStudios[strings.ToLower(s)] }

// realStudio — студія як є або "", якщо це службове слово сайту.
func realStudio(s string) string {
	if isPlaceholderStudio(s) {
		return ""
	}
	return s
}

// isPlayerLabel — підпис рівня плеєра («ПЛЕЄР ASHDI», «ПЛЄЕР MOON» — з
// одруківками сайту, перевірено 2026-09-01 і 2026-11-16).
func isPlayerLabel(label string) bool {
	up := strings.ToUpper(label)
	return strings.Contains(up, "ПЛЕЄР") || strings.Contains(up, "ПЛЄЕР") || strings.Contains(up, "PLAYER")
}

func kindFromLabel(label string) (provider.Kind, bool) {
	up := strings.ToUpper(label)
	switch {
	case strings.Contains(up, "ДУБЛЯЖ"):
		return provider.KindDub, true
	case strings.Contains(up, "ОЗВУЧ"):
		return provider.KindVoiceover, true
	case strings.Contains(up, "СУБ"):
		return provider.KindSub, true
	}
	return provider.KindMulti, false
}

var reEpisode = regexp.MustCompile(`(\d+)\s*серія`)

// episodeNumber: «N серія» → N; підпис без номера («Фільм») → серія 1.
func episodeNumber(text string) (int, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, false
	}
	m := reEpisode.FindStringSubmatch(text)
	if m == nil {
		return 1, true
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

func setCommonHeaders(req *http.Request, referer string) {
	req.Header.Set("User-Agent", httpx.UserAgent)
	req.Header.Set("Referer", referer)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept-Language", "uk-UA,uk;q=0.9,en;q=0.5")
}

func (c *Client) get(ctx context.Context, rawURL, referer string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("створення запиту %s: %w: %w", rawURL, errs.ErrProvider, err)
	}
	setCommonHeaders(req, referer)
	body, err := httpx.Do(c.http, req)
	return body, httpx.SiteErr(err)
}
