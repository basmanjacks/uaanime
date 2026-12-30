package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/basmanjacks/uaanime/internal/errs"
)

const (
	// filmsSearchTimeout — скільки пошук чекає на один сайт фільмів: повільний не
	// має затримувати ні решту, ні аніме.
	filmsSearchTimeout = 5 * time.Second
	// spareTimeout і rescueTimeout — скільки шукати той самий фільм на інших
	// сайтах: коли відео вже є, це лише запас, а коли немає — остання надія.
	spareTimeout  = 2 * time.Second
	rescueTimeout = 10 * time.Second

	filmEpisode = 1 // єдина «серія» фільму
)

// FilmSite — один сайт фільмів. Він уміє лише знайти й прочитати сторінку; усе
// спільне (злиття, запасні сайти, «серія» фільму) робить Films.
type FilmSite interface {
	ID() string
	Name() string
	RefFromSlug(slug string) (TitleRef, error)
	Search(ctx context.Context, query string, page int) (Page, error)
	Film(ctx context.Context, ref TitleRef) (Film, error)
}

// Film — сторінка фільму. Порожні Sources — сторінка є, а відео на ній немає.
type Film struct {
	Info    TitleInfo
	Sources []Source
}

// Films — кілька сайтів фільмів як один провайдер; раніший у списку важливіший.
// Той самий фільм у видачі — один рядок, а його відео беруться з усіх сайтів, де
// він є: коли один зламається, відтворення саме перейде на наступний.
type Films []FilmSite

func (f Films) ID() string   { return "films" }
func (f Films) Name() string { return "films" }
func (f Films) Caps() Caps   { return Caps{Search: true} }

// Catalog: добірок фільмів застосунок не показує (Caps().Catalog == false).
func (f Films) Catalog(_ context.Context, kind CatalogKind) ([]TitleCard, error) {
	return nil, fmt.Errorf("каталогу %q немає: %w", kind, errs.ErrProvider)
}

// Site — сайт за ID; ok == false — це не сайт фільмів.
func (f Films) Site(id string) (site FilmSite, ok bool) {
	i := slices.IndexFunc(f, func(s FilmSite) bool { return s.ID() == id })
	if i < 0 {
		return nil, false
	}
	return f[i], true
}

// Search питає всі сайти одночасно. Помилка — лише коли не відповів жоден; збій
// частини позначає Page.Partial.
func (f Films) Search(ctx context.Context, query string, page int) (Page, error) {
	pages, failures := make([]Page, len(f)), make([]error, len(f))
	f.each(func(i int, site FilmSite) {
		ctx, cancel := context.WithTimeout(ctx, filmsSearchTimeout)
		defer cancel()
		pages[i], failures[i] = site.Search(ctx, query, page)
	})

	var (
		found  Page
		hits   []TitleCard // картки з query в назві
		failed int
	)
	for i := range f {
		if failures[i] != nil {
			failed++
			continue
		}
		found.Titles = MergeFilms(found.Titles, pages[i].Titles)
		found.HasMore = found.HasMore || pages[i].HasMore
		for _, c := range pages[i].Titles {
			if strings.Contains(filmKey(c.Name+c.OriginalName), filmKey(query)) {
				hits = append(hits, c)
			}
		}
	}
	if failed > 0 && failed == len(f) {
		return Page{}, failures[0]
	}
	found.Partial = failed > 0
	// Сайти шукають і в описах, тому збіг у назві піднімається над рештою. Назва на
	// будь-якому з сайтів рахується: «Сам удома» — це й «Один вдома» на іншому.
	named := func(c TitleCard) int {
		if slices.ContainsFunc(hits, func(hit TitleCard) bool {
			return hit.TitleRef == c.TitleRef || sameCard(hit, c)
		}) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(found.Titles, func(a, b TitleCard) int { return cmp.Compare(named(a), named(b)) })
	return found, nil
}

// MergeFilms дописує до cards ті фільми з more, яких там ще немає. Картки одного
// сайту між собою не порівнюються: він свої фільми розрізняє сам.
func MergeFilms(cards, more []TitleCard) []TitleCard {
	for _, c := range more {
		if !slices.ContainsFunc(cards, func(o TitleCard) bool { return sameCard(o, c) }) {
			cards = append(cards, c)
		}
	}
	return cards
}

func sameCard(a, b TitleCard) bool {
	return a.Provider != b.Provider && identityOf(a).same(identityOf(b))
}

func (f Films) Episodes(ctx context.Context, ref TitleRef) ([]Episode, error) {
	film, err := f.film(ctx, ref)
	if err != nil || len(film.Sources) == 0 {
		// Сторінка не відкрилась чи порожня — питаємо решту сайтів.
		sources, err := f.TitleSources(ctx, ref)
		if err != nil {
			return nil, err
		}
		film.Sources = sources
	}
	return EpisodesFromSources(film.Sources), nil
}

func (f Films) Sources(ctx context.Context, ref TitleRef, episode int) ([]Source, error) {
	if episode != filmEpisode {
		return nil, fmt.Errorf("фільм %s не має серії %d: %w", ref.Slug, episode, errs.ErrNoStream)
	}
	return f.TitleSources(ctx, ref)
}

// TitleSources — відео зі свого сайту, далі з решти за порядком сайтів.
func (f Films) TitleSources(ctx context.Context, ref TitleRef) ([]Source, error) {
	return f.sources(ctx, ref, spareTimeout)
}

// Rescue — ті самі джерела, але й із повільних сайтів.
func (f Films) Rescue(ctx context.Context, ref TitleRef) ([]Source, error) {
	return f.sources(ctx, ref, rescueTimeout)
}

func (f Films) sources(ctx context.Context, ref TitleRef, timeout time.Duration) ([]Source, error) {
	film, err := f.film(ctx, ref)
	if errors.Is(err, errs.ErrSeries) {
		return nil, err
	}
	wanted := identityOf(TitleCard{TitleRef: ref})
	if err == nil {
		wanted = identityOfInfo(film.Info)
	}
	if len(film.Sources) == 0 {
		timeout = rescueTimeout
	}
	sources := slices.Concat(film.Sources, f.elsewhere(ctx, ref, wanted, timeout))
	if len(sources) > 0 {
		return sources, nil
	}
	if err == nil {
		err = fmt.Errorf("на сторінці %s відео немає: %w", ref.Slug, errs.ErrNoStream)
	}
	return nil, err
}

func (f Films) TitleName(ctx context.Context, ref TitleRef) (string, error) {
	film, err := f.film(ctx, ref)
	return film.Info.Name, err
}

func (f Films) Info(ctx context.Context, ref TitleRef) (TitleInfo, error) {
	film, err := f.film(ctx, ref)
	return film.Info, err
}

func (f Films) film(ctx context.Context, ref TitleRef) (Film, error) {
	site, ok := f.Site(ref.Provider)
	if !ok {
		return Film{}, fmt.Errorf("невідомий сайт фільмів %q: %w", ref.Provider, errs.ErrProvider)
	}
	return site.Film(ctx, ref)
}

// elsewhere шукає wanted на решті сайтів. Збіг перевіряє сторінка фільму, а не
// лише картка; невдача одного сайту — не помилка: це запасні варіанти.
func (f Films) elsewhere(ctx context.Context, ref TitleRef, wanted identity, timeout time.Duration) []Source {
	if wanted.year == 0 {
		return nil // без року не відрізнити від ремейка
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	found := make([][]Source, len(f))
	f.each(func(i int, site FilmSite) {
		if site.ID() != ref.Provider {
			found[i] = sameFilm(ctx, site, wanted)
		}
	})
	return slices.Concat(found...)
}

// sameFilm пробує назви по черзі: сайти перекладають їх по-різному.
func sameFilm(ctx context.Context, site FilmSite, wanted identity) []Source {
	for _, name := range wanted.names {
		page, err := site.Search(ctx, name, 1)
		if err != nil {
			return nil
		}
		i := slices.IndexFunc(page.Titles, func(c TitleCard) bool { return identityOf(c).same(wanted) })
		if i < 0 {
			continue
		}
		film, err := site.Film(ctx, page.Titles[i].TitleRef)
		if err != nil || !identityOfInfo(film.Info).same(wanted) {
			return nil
		}
		return film.Sources
	}
	return nil
}

func (f Films) each(do func(i int, site FilmSite)) {
	var wg sync.WaitGroup
	for i, site := range f {
		wg.Go(func() { do(i, site) })
	}
	wg.Wait()
}

// identity — за чим упізнати той самий фільм на різних сайтах: рік і хоча б одна
// спільна назва, українська чи оригінальна.
type identity struct {
	names []string
	year  int
}

func identityOf(c TitleCard) identity { return newIdentity(c.Name, c.OriginalName, c.Year) }

func identityOfInfo(i TitleInfo) identity { return newIdentity(i.Name, i.OriginalName, i.Year) }

var (
	reNameYear = regexp.MustCompile(`\s*\((\d{4})\)$`)
	// Сайти пишуть кілька назв разом: «Сам удома / Один вдома», «Сам удома (Один вдома)».
	reNameSplit = regexp.MustCompile(`\s+/\s+|[()]`)
	// «Сам удома 2: Загублений у Нью-Йорку» — підзаголовок пишуть не всюди. Без номера
	// частини відкидати його не можна: «Піноккіо» і «Піноккіо: …» — різні фільми.
	reNamePart = regexp.MustCompile(`^(.+ \d{1,2})[:.] `)
)

// newIdentity бере рік із «Назва (1990)», якщо окремо його не дали: ref із
// бібліотеки має саму лише назву.
func newIdentity(name, original string, year int) identity {
	if m := reNameYear.FindStringSubmatch(name); m != nil {
		name = strings.TrimSuffix(name, m[0])
		if year == 0 {
			year, _ = strconv.Atoi(m[1])
		}
	}
	id := identity{year: year}
	for _, n := range append(reNameSplit.Split(name, -1), original) {
		if n = CleanText(n); n != "" {
			id.names = append(id.names, n)
		}
		if m := reNamePart.FindStringSubmatch(n); m != nil {
			id.names = append(id.names, m[1])
		}
	}
	return id
}

func (a identity) same(b identity) bool {
	return a.year != 0 && a.year == b.year && slices.ContainsFunc(a.names, func(n string) bool {
		return filmKey(n) != "" && slices.ContainsFunc(b.names, func(o string) bool { return filmKey(n) == filmKey(o) })
	})
}

// filmKey — назва без регістру, пробілів і розділових знаків. Перша частина на
// одних сайтах «Шрек», на інших «Шрек 1» — рік усе одно їх розрізняє.
func filmKey(name string) string {
	name = strings.TrimSuffix(name, " 1")
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
}
