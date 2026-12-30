// Package eneyida — фільми з eneyida.tv (рушій DLE).
//
// Розмітка, перевірена 2026-12-30:
//   - видача: по 24 картки article.short; блок «рекомендовані» внизу сторінки
//     складається з інших класів;
//   - сторінка: h1 у .full_header-title, .full_header-subtitle (назва мовою оригіналу),
//     поля ul#full_info li. Серіал видно за розділом у «Жанр»;
//   - плеєр: .tabs_box — вкладки .tabs_sel span («Онлайн», «Трейлер») і блоки
//     .video_box; обидва на hdvbua.pro, трейлер — з ?tr=1.
package eneyida

import (
	"net/http"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider/filmsite"
)

var rules = filmsite.Rules{
	ID: "eneyida", Name: "Енеїда", Base: "https://eneyida.tv",
	PagePath:   filmsite.DLEPagePath,
	SearchPath: filmsite.DLESearchPath(24),
	Search:     filmsite.DLESearch("article.short", card),
	Film:       film,
}

func New(httpClient *http.Client) *filmsite.Client { return filmsite.New(httpClient, rules) }

// card:
//
//	<article class="short …"><div class="short_in">
//	  <a class="short_title" href="https://eneyida.tv/1868-shrek.html">Шрек</a>
//	  <div class="short_subtitle"><a href="…/year/2001/">2001</a> &bull; Shrek</div>
func card(row *goquery.Selection) filmsite.Card {
	title, subtitle := row.Find("a.short_title").First(), row.Find(".short_subtitle").First()
	return filmsite.Card{
		Slug:     filmsite.DLESlug(title.AttrOr("href", "")),
		Title:    title.Text(),
		Original: filmsite.AfterBullet(subtitle.Text()),
		Year:     filmsite.Year(subtitle.Find("a").First().Text()),
	}
}

func film(doc *goquery.Document) (filmsite.Page, error) {
	list := doc.Find("ul#full_info")
	genres := filmsite.Field(list, "Жанр:").Find("a")
	if filmsite.HasSection(genres, "series", "cartoon-series", "anime-series") {
		return filmsite.Page{}, errs.ErrSeries
	}
	player, err := filmsite.TabFrame(doc.Find(".tabs_box .tabs_sel span"), doc.Find(".tabs_box .video_box"), "Онлайн")
	if err != nil {
		return filmsite.Page{}, err
	}
	header := doc.Find(".full_header-title").First()
	return filmsite.Page{
		Title:    header.Find("h1").First().Text(),
		Original: header.Find(".full_header-subtitle").First().Text(),
		Year:     filmsite.Year(filmsite.FieldText(list, "Рік:")),
		Rating:   filmsite.Rating(doc.Find(".r_imdb").First().Text()),
		Genres:   filmsite.Texts(genres),
		Poster:   header.Find("img").First().AttrOr("src", ""),
		Sound:    filmsite.FieldText(list, "Звук:"),
		Player:   player,
	}, nil
}
