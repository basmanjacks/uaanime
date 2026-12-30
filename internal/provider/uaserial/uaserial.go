// Package uaserial — фільми з uaserial.tv (власний рушій).
//
// Розмітка, перевірена 2026-12-30:
//   - видача /search?query=…: усі збіги однією сторінкою, div.item. Адреса фільму й
//     повнометражного мультфільму — /movie-<назва>[/ab], серіалу — /<назва>/season-N, тож
//     серіали відсіюються вже тут і слага, який пройшов би перевірку, не мають;
//   - сторінка: h1.title, .original, рік — у посиланні /selection/…/year-2001;
//   - плеєр: .player iframe на hdvbua.pro; частина старих фільмів — у власному
//     плеєрі сайту (/embed/…), якого не вміє жоден екстрактор. Трейлер — окремо, у
//     спливному вікні;
//   - ні жанрів, ні озвучення на сторінці немає.
package uaserial

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/provider/filmsite"
)

var rules = filmsite.Rules{
	ID: "uaserial", Name: "UAserial", Base: "https://uaserial.tv",
	PagePath:   pagePath,
	SearchPath: searchPath,
	Search:     search,
	Film:       film,
}

func New(httpClient *http.Client) *filmsite.Client { return filmsite.New(httpClient, rules) }

// Слаг застосунку мусить починатися з числа (provider.ValidSlug), а сайт номерів не
// має: /movie-shrek — це «0-shrek». Однойменні фільми сайт розрізняє хвостом
// (/movie-moana/ab); скісної риски у слазі бути не може, тому там вона «__» —
// підкреслень в адресах сайту немає.
const (
	slugMark = "0-"
	tailMark = "__"
)

func pagePath(slug string) string {
	return "/movie-" + strings.Replace(strings.TrimPrefix(slug, slugMark), tailMark, "/", 1)
}

func searchPath(query string, page int) string {
	if page > 1 {
		return ""
	}
	return "/search?" + url.Values{"query": {query}}.Encode()
}

func search(doc *goquery.Document) ([]filmsite.Card, bool, error) {
	rows := doc.Find("div.item:has(.item__data .name)")
	if rows.Length() == 0 && !strings.Contains(provider.CleanText(doc.Find(".grid__status").Text()), "не дав жодних результатів") {
		return nil, false, filmsite.ErrNoCards()
	}
	films := rows.FilterFunction(func(_ int, row *goquery.Selection) bool { return !reSeries.MatchString(href(row)) })
	cards := filmsite.Cards(films, card)
	if len(cards) == 0 && films.Length() > 0 {
		return nil, false, filmsite.ErrNoCards() // картки є, а адреси вже інакші
	}
	return cards, false, nil
}

var (
	reFilm   = regexp.MustCompile(`^/movie-([A-Za-z0-9-]+)(?:/([a-z]+))?/?$`)
	reSeries = regexp.MustCompile(`/season-\d+`)
)

func href(row *goquery.Selection) string { return row.Find("a").First().AttrOr("href", "") }

// card:
//
//	<div class="item"><a href="/movie-shrek" title="Шрек">…</a>
//	  <div class="item__data …"><a href="/movie-shrek"><div class="name …">Шрек</div></a>
//	    <div class="info flex"><a href="/selection/cartoon-movie/year-2001" …>2001</a>…</div></div>
//	  <div data-mark="7.9" class="mark movie-mark …">7.9</div>
func card(row *goquery.Selection) filmsite.Card {
	c := filmsite.Card{
		Title:  row.Find(".item__data .name").First().Text(),
		Year:   filmsite.Year(row.Find(".info__item--year").First().Text()),
		Rating: filmsite.Rating(row.Find(".movie-mark").First().Text()),
	}
	if m := reFilm.FindStringSubmatch(href(row)); m != nil {
		c.Slug = slugMark + m[1]
		if m[2] != "" {
			c.Slug += tailMark + m[2]
		}
	}
	return c
}

func film(doc *goquery.Document) (filmsite.Page, error) {
	if doc.Find(".player").Length() == 0 {
		return filmsite.Page{}, filmsite.ErrNoPlayer()
	}
	poster := doc.Find(".serial__data .poster").First()
	return filmsite.Page{
		Title:    doc.Find("h1.title").First().Text(),
		Original: doc.Find(".header--title .original").First().Text(),
		Year:     filmsite.Year(doc.Find(".movie-data-item--date").First().Text()),
		Rating:   filmsite.Rating(poster.Find(".poster__rating").First().Text()),
		Poster:   poster.Find("img").First().AttrOr("src", ""),
		Player:   doc.Find(".player .video-holder iframe").First().AttrOr("src", ""),
	}, nil
}
