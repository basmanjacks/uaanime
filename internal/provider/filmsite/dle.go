package filmsite

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// Більшість українських сайтів фільмів стоять на рушії DLE: пошук, його
// повідомлення й адреси сторінок у них однакові, різняться лише класи карток.

// DLEPagePath — /<id>-<назва>.html.
func DLEPagePath(slug string) string { return "/" + slug + ".html" }

// DLESearchPath — стандартний пошук DLE по perPage карток на сторінці.
func DLESearchPath(perPage int) func(query string, page int) string {
	return func(query string, page int) string {
		q := url.Values{"do": {"search"}, "subaction": {"search"}, "story": {query}}
		if page > 1 {
			q.Set("search_start", strconv.Itoa(page))
			q.Set("result_from", strconv.Itoa((page-1)*perPage+1))
		}
		return "/index.php?" + q.Encode()
	}
}

var (
	reDLESlug = regexp.MustCompile(`/(\d+-[A-Za-z0-9_-]+)\.html$`)
	// «знайдено 28 відповідей (Результати запиту 13 - 24)»; за останньою сторінкою
	// діапазон вивернутий («97 - 96»).
	reDLERange   = regexp.MustCompile(`знайдено (\d+) відповідей \(Результати запиту (\d+) - (\d+)\)`)
	reDLENothing = regexp.MustCompile(`не дав (?:жодних|ніяких) результатів`)
	reYear       = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)
)

// DLESlug — слаг із href картки; "", якщо це не сторінка сайту.
func DLESlug(href string) string {
	if m := reDLESlug.FindStringSubmatch(href); m != nil {
		return m[1]
	}
	return ""
}

// DLESearch збирає видачу: rows — селектор картки, card читає одну. Нуль карток —
// «нічого не знайдено» лише тоді, коли так каже сам сайт; інакше змінилась
// розмітка, і порожній список брехав би.
func DLESearch(rows string, card func(row *goquery.Selection) Card) func(*goquery.Document) ([]Card, bool, error) {
	return func(doc *goquery.Document) ([]Card, bool, error) {
		message := provider.CleanText(doc.Find("body").Text())
		total, from, to := 0, 0, 0
		if m := reDLERange.FindStringSubmatch(message); m != nil {
			total, _ = strconv.Atoi(m[1])
			from, _ = strconv.Atoi(m[2])
			to, _ = strconv.Atoi(m[3])
		}
		cards := Cards(doc.Find(rows), card)
		if len(cards) == 0 {
			if past := total > 0 && from > to; past || reDLENothing.MatchString(message) {
				return nil, false, nil
			}
			return nil, false, ErrNoCards()
		}
		return cards, to < total, nil
	}
}

// Cards читає картки, пропускаючи ті, що без слага чи назви.
func Cards(rows *goquery.Selection, card func(row *goquery.Selection) Card) []Card {
	var out []Card
	rows.Each(func(_ int, row *goquery.Selection) {
		if c := card(row); c.Slug != "" && provider.CleanText(c.Title) != "" {
			out = append(out, c)
		}
	})
	return out
}

func ErrNoCards() error {
	return fmt.Errorf("карток не знайдено (сайт змінив розмітку?): %w", errs.ErrProvider)
}

// Field — рядок списку «<li><span>Мітка:</span> значення</li>».
func Field(list *goquery.Selection, label string) *goquery.Selection {
	return list.Find("li").FilterFunction(func(_ int, li *goquery.Selection) bool {
		return provider.CleanText(li.ChildrenFiltered("span").First().Text()) == label
	}).First()
}

// FieldText — значення такого рядка без мітки.
func FieldText(list *goquery.Selection, label string) string {
	return strings.TrimPrefix(provider.CleanText(Field(list, label).Text()), label)
}

// Year — перший рік у тексті; 0, якщо його нема.
func Year(text string) int {
	year, _ := strconv.Atoi(reYear.FindString(text))
	return year
}

// Rating — оцінка IMDb із тексту на кшталт «IMDb 7.9»; 0 — її немає.
func Rating(text string) float64 {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return 0
	}
	value, _ := strconv.ParseFloat(fields[len(fields)-1], 64)
	return value
}

// Texts — тексти кожного з елементів.
func Texts(s *goquery.Selection) []string {
	return s.Map(func(_ int, el *goquery.Selection) string { return el.Text() })
}

// HasSection — чи веде котресь посилання в розділ сайту «/<section>/».
func HasSection(links *goquery.Selection, sections ...string) bool {
	found := false
	links.Each(func(_ int, a *goquery.Selection) {
		href, _ := a.Attr("href")
		for _, s := range sections {
			found = found || strings.HasSuffix(href, "/"+s+"/")
		}
	})
	return found
}

const trailerTab = "Трейлер"

// TabFrame — адреса iframe з вкладки label. Вкладки й блоки стоять в однаковому
// порядку. Трейлер буває на тому самому відеохості, що й фільм, тому брати
// «перший iframe на сторінці» не можна, а коли блоків не рівно стільки, скільки
// вкладок, порядок уже не доводить нічого. "" без помилки — є лише трейлер, а
// фільму ще немає; незнайома вкладка замість label — змінена розмітка.
func TabFrame(tabs, blocks *goquery.Selection, label string) (string, error) {
	labels := Texts(tabs)
	for i := range labels {
		labels[i] = provider.CleanText(labels[i])
	}
	index := slices.Index(labels, label)
	switch {
	case len(labels) == 0 || blocks.Length() != len(labels):
		return "", ErrNoPlayer()
	case index < 0 && slices.ContainsFunc(labels, func(l string) bool { return l != trailerTab }):
		return "", ErrNoPlayer()
	case index < 0:
		return "", nil
	}
	frame := blocks.Eq(index).Find("iframe").First()
	for _, attr := range []string{"data-src", "src"} {
		if src := strings.TrimSpace(frame.AttrOr(attr, "")); src != "" {
			return src, nil
		}
	}
	return "", ErrNoPlayer()
}

func ErrNoPlayer() error {
	return fmt.Errorf("плеєра не знайдено (сайт змінив розмітку?): %w", errs.ErrProvider)
}

// AfterBullet — частина рядка «2001 • Shrek» після крапки.
func AfterBullet(text string) string {
	_, after, _ := strings.Cut(text, "•")
	return after
}
