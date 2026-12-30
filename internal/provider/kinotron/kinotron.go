// Package kinotron — фільми з kinotron.tv (рушій DLE).
//
// Розмітка, перевірена 2026-12-30:
//   - видача: по 12 карток div.th-item;
//   - сторінка: h1 «Шрек дивитись онлайн», .foriginal (назва мовою оригіналу), поля
//     ul.flist li. У «Жанр» сайт дописує й свої добірки («Сам удома всі частини»);
//   - плеєр: вкладки .fctrl .tabs-sel span («Онлайн», «Трейлер») стоять під блоками
//     .fplayer .video-box. Фільм — ashdi.vip/vod/N, серіал — ashdi.vip/serial/N:
//     надійнішої ознаки серіалу на сторінці немає.
package kinotron

import (
	"net/http"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/provider/filmsite"
)

var rules = filmsite.Rules{
	ID: "kinotron", Name: "KinoTron", Base: "https://kinotron.tv",
	PagePath:   filmsite.DLEPagePath,
	SearchPath: filmsite.DLESearchPath(12),
	Search:     filmsite.DLESearch("div.th-item", card),
	Film:       film,
}

func New(httpClient *http.Client) *filmsite.Client { return filmsite.New(httpClient, rules) }

// card:
//
//	<div class="th-item"><a class="th-in" href="https://kinotron.tv/591-shrek.html">
//	  <div class="th-title nowrap">Шрек</div>
//	  <div class="th-subtitle nowrap"><span>2001 • </span><span>Мультфільми, …</span></div>
//	  <div class="th-rating">7.9</div>
func card(row *goquery.Selection) filmsite.Card {
	return filmsite.Card{
		Slug:   filmsite.DLESlug(row.Find("a.th-in").First().AttrOr("href", "")),
		Title:  row.Find(".th-title").First().Text(),
		Year:   filmsite.Year(row.Find(".th-subtitle span").First().Text()),
		Rating: filmsite.Rating(row.Find(".th-rating").First().Text()),
	}
}

func film(doc *goquery.Document) (filmsite.Page, error) {
	list := doc.Find("ul.flist")
	player, err := filmsite.TabFrame(doc.Find(".fctrl .tabs-sel span"), doc.Find(".fplayer .tabs-b.video-box"), "Онлайн")
	if err != nil {
		return filmsite.Page{}, err
	}
	if strings.Contains(player, "/serial/") {
		return filmsite.Page{}, errs.ErrSeries
	}
	title := provider.CleanText(doc.Find(".fright h1").First().Text())
	return filmsite.Page{
		Title:    strings.TrimSuffix(title, " дивитись онлайн"),
		Original: doc.Find(".foriginal").First().Text(),
		Year:     filmsite.Year(filmsite.FieldText(list, "Рік:")),
		Rating:   filmsite.Rating(doc.Find(".fqualityimdb").First().Text()),
		Genres:   filmsite.Texts(filmsite.Field(list, "Жанр:").Find("a")),
		Poster:   doc.Find(".fleft img").First().AttrOr("data-src", ""),
		Sound:    filmsite.FieldText(list, "Озвучення:"),
		Player:   player,
	}, nil
}
