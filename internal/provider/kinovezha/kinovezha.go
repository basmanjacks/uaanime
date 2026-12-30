// Package kinovezha — фільми з kinovezha.tv (рушій DLE).
//
// Розмітка, перевірена 2026-12-30:
//   - видача: по 12 карток div.movie-item;
//   - сторінка: h1.inner-page__title, .inner-page__subtitle (назва мовою оригіналу),
//     поля ul.inner-page__list li. Перший «жанр» веде на /films/ або /series/ — лише
//     так і видно, що це серіал (у картці пошуку — ні);
//   - плеєр: вкладки .tabs-block__select--player span («Плеєр», «Трейлер», «Відгуки»)
//     і блоки .tabs-block__content. Трейлер лежить на тому самому відеохості;
//   - хто озвучував, сайт не каже ніде.
package kinovezha

import (
	"net/http"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider/filmsite"
)

var rules = filmsite.Rules{
	ID: "kinovezha", Name: "КіноВежа", Base: "https://kinovezha.tv",
	PagePath:   filmsite.DLEPagePath,
	SearchPath: filmsite.DLESearchPath(12),
	Search:     filmsite.DLESearch("div.movie-item", card),
	Film:       film,
}

func New(httpClient *http.Client) *filmsite.Client { return filmsite.New(httpClient, rules) }

// card:
//
//	<div class="movie-item"><div class="movie-item__inner">
//	  <a class="movie-item__link" href="https://kinovezha.tv/307-sam-udoma-1990ff.html">
//	    … <div class="movie-item__label" data-value="7.6">7.6</div> …
//	    <div class="movie-item__title">Сам удома</div></a>
//	  <div class="movie-item__meta"><span><a href="…/year/1990/">1990</a></span>
//	    <span>Home Alone</span></div>
func card(row *goquery.Selection) filmsite.Card {
	meta := row.Find(".movie-item__meta > span")
	return filmsite.Card{
		Slug:     filmsite.DLESlug(row.Find("a.movie-item__link").AttrOr("href", "")),
		Title:    row.Find(".movie-item__title").First().Text(),
		Original: meta.Eq(1).Text(),
		Year:     filmsite.Year(meta.First().Text()),
		Rating:   filmsite.Rating(row.Find(".movie-item__label").First().AttrOr("data-value", "")),
	}
}

func film(doc *goquery.Document) (filmsite.Page, error) {
	list := doc.Find("ul.inner-page__list")
	genres := filmsite.Field(list, "Жанр:").Find("a")
	if filmsite.HasSection(genres.First(), "series") {
		return filmsite.Page{}, errs.ErrSeries
	}
	player, err := filmsite.TabFrame(doc.Find(".tabs-block__select--player span:not(.comm-tab)"),
		doc.Find(".inner-page__player .tabs-block__content.video-inside"), "Плеєр")
	if err != nil {
		return filmsite.Page{}, err
	}
	poster := doc.Find(".inner-page__img").First()
	return filmsite.Page{
		Title:    doc.Find("h1.inner-page__title").First().Text(),
		Original: doc.Find(".inner-page__subtitle").First().Text(),
		Year:     filmsite.Year(filmsite.FieldText(list, "Рік:")),
		Rating:   filmsite.Rating(poster.Find(".movie-item__label").First().AttrOr("data-value", "")),
		Genres:   filmsite.Texts(genres.Slice(min(1, genres.Length()), genres.Length())), // перший — розділ сайту
		Poster:   poster.Find("img").First().AttrOr("src", ""),
		Player:   player,
	}, nil
}
