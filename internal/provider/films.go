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
	// ownTimeout — скільки чекати на сторінку самого фільму: завислий сайт має
	// лишити час на решту.
	ownTimeout = 10 * time.Second
	// spareTimeout і rescueTimeout — скільки шукати той самий фільм на інших
	// сайтах: коли відео вже є, це лише запас, а коли немає — остання надія.
	spareTimeout  = 2 * time.Second
	rescueTimeout = 10 * time.Second
	// sparePages — скільки сторінок видачі гортати, шукаючи той самий фільм.
	sparePages = 3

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
type Films struct {
	sites []FilmSite

	mu sync.Mutex
	// seen — картки з усіх пошуків цього запуску. Рядок видачі — один із сайтів, а
	// тут лишаються решта: за ними запасне відео відкривається без нового пошуку й
	// тоді, коли сам сайт рядка вже мовчить.
	seen []TitleCard
}

func NewFilms(sites ...FilmSite) *Films { return &Films{sites: sites} }

func (f *Films) ID() string        { return "films" }
func (f *Films) Name() string      { return "films" }
func (f *Films) Caps() Caps        { return Caps{Search: true} }
func (f *Films) Sites() []FilmSite { return f.sites }

// Catalog: добірок фільмів застосунок не показує (Caps().Catalog == false).
func (f *Films) Catalog(_ context.Context, kind CatalogKind) ([]TitleCard, error) {
	return nil, fmt.Errorf("каталогу %q немає: %w", kind, errs.ErrProvider)
}

// Site — сайт за ID; ok == false — це не сайт фільмів.
func (f *Films) Site(id string) (site FilmSite, ok bool) {
	i := slices.IndexFunc(f.sites, func(s FilmSite) bool { return s.ID() == id })
	if i < 0 {
		return nil, false
	}
	return f.sites[i], true
}

// Search питає всі сайти одночасно. Помилка — лише коли не відповів жоден; збій
// частини позначає Page.Partial.
func (f *Films) Search(ctx context.Context, query string, page int) (Page, error) {
	pages, failures := make([]Page, len(f.sites)), make([]error, len(f.sites))
	f.each(func(i int, site FilmSite) {
		ctx, cancel := context.WithTimeout(ctx, filmsSearchTimeout)
		defer cancel()
		pages[i], failures[i] = site.Search(ctx, query, page)
	})

	var (
		found  Page
		cards  []TitleCard
		failed int
	)
	for i := range f.sites {
		if failures[i] != nil {
			failed++
			continue
		}
		cards = append(cards, pages[i].Titles...)
		found.HasMore = found.HasMore || pages[i].HasMore
	}
	if failed > 0 && failed == len(f.sites) {
		return Page{}, failures[0]
	}
	found.Partial = failed > 0
	f.remember(cards)

	groups := groupFilms(cards)
	// Сайти шукають і в описах, тому збіг у назві піднімається над рештою. Назва на
	// будь-якому з сайтів рахується: «Сам удома» — це й «Один вдома» на іншому.
	unnamed := func(group []TitleCard) int {
		if slices.ContainsFunc(group, func(c TitleCard) bool {
			return strings.Contains(filmKey(c.Name+c.OriginalName), filmKey(query))
		}) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(groups, func(a, b []TitleCard) int { return cmp.Compare(unnamed(a), unnamed(b)) })
	for _, group := range groups {
		found.Titles = append(found.Titles, group[0])
	}
	return found, nil
}

// UnseenFilms — ті з more, яких серед shown ще немає (зокрема з іншого сайту).
func UnseenFilms(shown, more []TitleCard) []TitleCard {
	var out []TitleCard
	for _, group := range groupFilms(slices.Concat(shown, more)) {
		if !slices.ContainsFunc(shown, func(c TitleCard) bool { return sameRef(c.TitleRef, group[0].TitleRef) }) {
			out = append(out, group[0])
		}
	}
	return out
}

// groupFilms складає картки того самого фільму разом. Картки одного сайту в одну
// групу не йдуть: він свої фільми розрізняє сам.
func groupFilms(cards []TitleCard) [][]TitleCard {
	var groups [][]TitleCard
	for _, c := range cards {
		id := identityOf(c)
		i := slices.IndexFunc(groups, func(group []TitleCard) bool {
			return !slices.ContainsFunc(group, func(o TitleCard) bool { return o.Provider == c.Provider || identityOf(o).conflicts(id) }) &&
				slices.ContainsFunc(group, func(o TitleCard) bool { return identityOf(o).same(id) })
		})
		if i < 0 {
			groups = append(groups, []TitleCard{c})
			continue
		}
		groups[i] = append(groups[i], c)
	}
	return groups
}

func (f *Films) Episodes(ctx context.Context, ref TitleRef) ([]Episode, error) {
	film, err := f.page(ctx, ref)
	if err != nil || len(film.Sources) == 0 {
		// Сторінка не відкрилась чи порожня — питаємо решту сайтів.
		film.Sources, err = f.withSpares(ctx, ref, film, err, rescueTimeout)
	}
	if err != nil {
		return nil, err
	}
	return EpisodesFromSources(film.Sources), nil
}

func (f *Films) Sources(ctx context.Context, ref TitleRef, episode int) ([]Source, error) {
	if episode != filmEpisode {
		return nil, fmt.Errorf("фільм %s не має серії %d: %w", ref.Slug, episode, errs.ErrNoStream)
	}
	return f.TitleSources(ctx, ref)
}

// TitleSources — відео зі свого сайту, далі з решти за порядком сайтів.
func (f *Films) TitleSources(ctx context.Context, ref TitleRef) ([]Source, error) {
	film, err := f.page(ctx, ref)
	return f.withSpares(ctx, ref, film, err, spareTimeout)
}

// Rescue — ті самі джерела, але й із повільних сайтів.
func (f *Films) Rescue(ctx context.Context, ref TitleRef) ([]Source, error) {
	film, err := f.page(ctx, ref)
	return f.withSpares(ctx, ref, film, err, rescueTimeout)
}

// withSpares доповнює те, що дала сторінка фільму (own і її помилка), відео з
// решти сайтів.
func (f *Films) withSpares(ctx context.Context, ref TitleRef, own Film, err error, timeout time.Duration) ([]Source, error) {
	if errors.Is(err, errs.ErrSeries) {
		return nil, err
	}
	if !slices.ContainsFunc(own.Sources, func(s Source) bool { return s.Kind != KindSub }) {
		timeout = rescueTimeout // самі субтитри — не привід не дочекатись озвучення
	}
	sources := slices.Clone(own.Sources)
	for _, film := range f.elsewhere(ctx, ref, own.Info, timeout) {
		sources = append(sources, film.Sources...)
	}
	if len(sources) > 0 {
		return sources, nil
	}
	if err == nil {
		err = fmt.Errorf("на сторінці %s відео немає: %w", ref.Slug, errs.ErrNoStream)
	}
	return nil, err
}

func (f *Films) TitleName(ctx context.Context, ref TitleRef) (string, error) {
	info, err := f.Info(ctx, ref)
	return info.Name, err
}

// Info: коли свій сайт мовчить, подробиці — з іншого, але ref і назва лишаються
// ті, за якими фільм відкрито.
func (f *Films) Info(ctx context.Context, ref TitleRef) (TitleInfo, error) {
	film, err := f.page(ctx, ref)
	if err == nil || errors.Is(err, errs.ErrSeries) {
		return film.Info, err
	}
	for _, spare := range f.elsewhere(ctx, ref, TitleInfo{}, rescueTimeout) {
		info := spare.Info
		info.TitleRef = ref
		return info, nil
	}
	return TitleInfo{}, err
}

// page — сторінка фільму на його власному сайті.
func (f *Films) page(ctx context.Context, ref TitleRef) (Film, error) {
	site, ok := f.Site(ref.Provider)
	if !ok {
		return Film{}, fmt.Errorf("невідомий сайт фільмів %q: %w", ref.Provider, errs.ErrProvider)
	}
	ctx, cancel := context.WithTimeout(ctx, ownTimeout)
	defer cancel()
	return site.Film(ctx, ref)
}

// elsewhere — той самий фільм на решті сайтів, за їхнім порядком. Невдача одного
// сайту — не помилка: це запасні варіанти. info — що сказала власна сторінка;
// порожнє — вона не відкрилась.
func (f *Films) elsewhere(ctx context.Context, ref TitleRef, info TitleInfo, timeout time.Duration) []Film {
	wanted := identityOf(TitleCard{TitleRef: ref})
	seen := f.remembered()
	if i := slices.IndexFunc(seen, func(c TitleCard) bool { return sameRef(c.TitleRef, ref) }); i >= 0 {
		wanted = wanted.or(identityOf(seen[i]))
	}
	wanted = pageIdentity(info).or(wanted)
	if wanted.year == 0 {
		return nil // без року не відрізнити від ремейка
	}
	wanted = wanted.widen(slices.DeleteFunc(slices.Clone(seen), func(c TitleCard) bool { return c.Provider == ref.Provider }))
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	found := make([]Film, len(f.sites))
	f.each(func(i int, site FilmSite) {
		if site.ID() != ref.Provider {
			found[i] = f.find(ctx, site, wanted)
		}
	})
	return slices.DeleteFunc(found, func(film Film) bool { return film.Info.Name == "" })
}

// find — wanted на сайті site: спершу за вже баченими картками, далі пошуком за
// кожною з назв, бо сайти перекладають їх по-різному. Збіг підтверджує сторінка
// фільму, а не лише картка. Порожній Film — не знайдено.
func (f *Films) find(ctx context.Context, site FilmSite, wanted identity) Film {
	var noVideo Film
	tried := map[string]bool{}
	open := func(cards []TitleCard) (Film, bool) {
		for _, c := range cards {
			if c.Provider != site.ID() || tried[c.Slug] || !identityOf(c).same(wanted) {
				continue
			}
			tried[c.Slug] = true
			film, err := site.Film(ctx, c.TitleRef)
			if err != nil {
				continue
			}
			// Спершу сторінка сама доводить, що вона про фільм із картки, і лише
			// тоді картка доповнює те, чого на сторінці немає.
			card, page := identityOf(c), pageIdentity(film.Info)
			if page.year == 0 {
				page.year = card.year
			}
			if !page.same(card) || !page.or(card).same(wanted) {
				continue
			}
			if len(film.Sources) > 0 {
				return film, true
			}
			noVideo = film
		}
		return Film{}, false
	}
	if film, ok := open(f.remembered()); ok {
		return film
	}
	for _, name := range slices.Concat(wanted.names, wanted.originals) {
		for n := 1; n <= sparePages; n++ {
			page, err := site.Search(ctx, name, n)
			if err != nil {
				return noVideo
			}
			if film, ok := open(page.Titles); ok {
				return film
			}
			if !page.HasMore || noVideo.Info.Name != "" {
				break // далі нічого або фільм знайдено, але без відео
			}
		}
	}
	return noVideo
}

func (f *Films) remember(cards []TitleCard) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range cards {
		if !slices.ContainsFunc(f.seen, func(o TitleCard) bool { return sameRef(o.TitleRef, c.TitleRef) }) {
			f.seen = append(f.seen, c)
		}
	}
}

func (f *Films) remembered() []TitleCard {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen[:len(f.seen):len(f.seen)]
}

func (f *Films) each(do func(i int, site FilmSite)) {
	var wg sync.WaitGroup
	for i, site := range f.sites {
		wg.Go(func() { do(i, site) })
	}
	wg.Wait()
}

func sameRef(a, b TitleRef) bool { return a.Provider == b.Provider && a.Slug == b.Slug }

// identity — за чим упізнати той самий фільм на різних сайтах. Зіграти чужий фільм
// гірше, ніж показати зайвий рядок, тому сумнів завжди — «різні».
type identity struct {
	names     []string // українські: сайти пишуть кілька через « / »
	originals []string
	year      int
}

var (
	reNameYear = regexp.MustCompile(`\s*\((\d{4})\)$`)
	// «Сам удома 2: Загублений у Нью-Йорку» — підзаголовок пишуть не всюди. Без номера
	// частини відкидати його не можна: «Піноккіо» і «Піноккіо: …» — різні фільми.
	reNamePart = regexp.MustCompile(`^(.+ \d{1,2})[:.] `)
)

// identityOf бере рік із «Назва (1990)», якщо окремо його немає: ref із бібліотеки
// має саму лише назву.
func identityOf(c TitleCard) identity {
	name, id := c.Name, identity{year: c.Year}
	if m := reNameYear.FindStringSubmatch(name); m != nil {
		name = strings.TrimSuffix(name, m[0])
		if id.year == 0 {
			id.year, _ = strconv.Atoi(m[1])
		}
	}
	id.names, id.originals = splitNames(name), splitNames(c.OriginalName)
	return id
}

func pageIdentity(info TitleInfo) identity {
	return identityOf(TitleCard{TitleRef: info.TitleRef, OriginalName: info.OriginalName, Year: info.Year})
}

func splitNames(s string) []string {
	var out []string
	for _, n := range strings.Split(s, " / ") {
		if n = CleanText(n); filmKey(n) != "" {
			out = append(out, n)
		}
	}
	return out
}

// or доповнює a тим, чого в ній бракує, з b — іншого опису того самого фільму.
func (a identity) or(b identity) identity {
	if a.year == 0 {
		a.year = b.year
	}
	if len(a.originals) == 0 {
		a.originals = b.originals
	}
	for _, n := range b.names {
		if !slices.Contains(a.names, n) {
			a.names = append(a.names[:len(a.names):len(a.names)], n)
		}
	}
	return a
}

// widen додає назви з cards — карток інших сайтів, які ведуть на той самий фільм,
// зокрема через третю: «Сам удома» ↔ «Home Alone» ↔ «Один вдома».
func (a identity) widen(cards []TitleCard) identity {
	for {
		rest := slices.DeleteFunc(cards, func(c TitleCard) bool {
			id := identityOf(c)
			if !id.same(a) {
				return false
			}
			a = a.or(id)
			return true
		})
		if len(rest) == len(cards) {
			return a
		}
		cards = rest
	}
}

// conflicts — фільми напевно різні: інший рік або інша назва мовою оригіналу.
// Однойменні українською фільми одного року трапляються («Піноккіо», 2022).
func (a identity) conflicts(b identity) bool {
	return a.year != b.year || a.bothOriginal(b) && !a.sameOriginal(b)
}

func (a identity) same(b identity) bool {
	if a.year == 0 || a.conflicts(b) {
		return false
	}
	return a.bothOriginal(b) || anySame(slices.Concat(a.names, a.originals), slices.Concat(b.names, b.originals))
}

func (a identity) bothOriginal(b identity) bool { return len(a.originals) > 0 && len(b.originals) > 0 }

// sameOriginal: оригінал теж пишуть по-різному — «Dune» і «Dune: Part One», «Home
// Alone 5: …» і «Home Alone: …». Таке — той самий фільм, лише коли збіглася й уся
// українська назва, а номери частин, якщо вони є в обох, однакові.
func (a identity) sameOriginal(b identity) bool {
	return anySame(a.originals, b.originals) || anyPair(a.names, b.names, func(x, y string) bool { return filmKey(x) == filmKey(y) }) &&
		anyPair(a.originals, b.originals, func(x, y string) bool {
			short, shortNumbers := titleWords(x)
			long, longNumbers := titleWords(y)
			if len(shortNumbers) > 0 && len(longNumbers) > 0 && !slices.Equal(shortNumbers, longNumbers) {
				return false
			}
			if len(short) > len(long) {
				short, long = long, short
			}
			return len(short) > 0 && slices.Equal(short, long[:len(short)])
		})
}

// titleWords — слова назви й окремо числа з неї.
func titleWords(name string) (words, numbers []string) {
	for _, w := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if strings.Trim(w, "0123456789") == "" {
			numbers = append(numbers, w)
		} else {
			words = append(words, w)
		}
	}
	return words, numbers
}

func anySame(a, b []string) bool {
	return anyPair(a, b, func(x, y string) bool {
		// Без підзаголовка — лише проти повної назви: «Вихід 2: Ніч» і
		// «Вихід 2: День» — різні фільми.
		return filmKey(x) == filmKey(y) || partKey(x) == filmKey(y) || filmKey(x) == partKey(y)
	})
}

func anyPair(a, b []string, match func(x, y string) bool) bool {
	return slices.ContainsFunc(a, func(x string) bool {
		return slices.ContainsFunc(b, func(y string) bool { return match(x, y) })
	})
}

func partKey(name string) string {
	if m := reNamePart.FindStringSubmatch(name); m != nil {
		return filmKey(m[1])
	}
	return ""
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
