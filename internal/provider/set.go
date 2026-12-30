package provider

import (
	"context"
	"sync"
	"time"
)

// Full — провайдер з усіма опційними можливостями. Саме такі складаються в Set:
// інакше обгортка мовчки ховала б можливість, яку має лише один із них.
type Full interface {
	Provider
	Namer
	Informer
	TitleSourcer
}

// filmsSearchTimeout — скільки спільний пошук чекає на фільми: повільний сайт
// фільмів не має затримувати пошук аніме.
const filmsSearchTimeout = 5 * time.Second

// Set — аніме й фільми за одним контрактом. Пошук спільний, усе про конкретний
// тайтл іде до того, чий це ref, а каталог та ідентичність — від аніме. Однакові
// тайтли двох сайтів не зливаються: аніме й фільми майже не перетинаються.
type Set struct {
	Anime, Films Full
}

// IsFilm — чи веде ref на фільм: тайтл з однією серією без сезонів і новинок.
func (s Set) IsFilm(ref TitleRef) bool { return ref.Provider == s.Films.ID() }

// IsFilm питає p, чи це фільм. Провайдер, який фільмів не має, про них і не знає,
// тому можливість опційна, як Namer та Informer.
func IsFilm(p Provider, ref TitleRef) bool {
	f, ok := p.(interface{ IsFilm(TitleRef) bool })
	return ok && f.IsFilm(ref)
}

// owner — чий це тайтл; невідомий провайдер із бібліотеки лишається за аніме.
func (s Set) owner(ref TitleRef) Full {
	if s.IsFilm(ref) {
		return s.Films
	}
	return s.Anime
}

func (s Set) ID() string   { return s.Anime.ID() }
func (s Set) Name() string { return s.Anime.Name() }
func (s Set) Caps() Caps   { return s.Anime.Caps() }

func (s Set) Catalog(ctx context.Context, kind CatalogKind) ([]TitleCard, error) {
	return s.Anime.Catalog(ctx, kind)
}

// Search питає обидва джерела одночасно; аніме в списку першим. Збій одного не
// ховає знайденого іншим (Partial), але порожній список зі збоєм — це помилка, а
// не «нічого не знайдено».
func (s Set) Search(ctx context.Context, q string, page int) (Page, error) {
	var (
		films    Page
		filmsErr error
		wg       sync.WaitGroup
	)
	wg.Go(func() {
		ctx, cancel := context.WithTimeout(ctx, filmsSearchTimeout)
		defer cancel()
		films, filmsErr = s.Films.Search(ctx, q, page)
	})
	anime, animeErr := s.Anime.Search(ctx, q, page)
	wg.Wait()

	found := Page{
		Titles:  append(anime.Titles[:len(anime.Titles):len(anime.Titles)], films.Titles...),
		HasMore: anime.HasMore || films.HasMore,
		Partial: animeErr != nil || filmsErr != nil,
	}
	if len(found.Titles) > 0 || !found.Partial {
		return found, nil
	}
	if animeErr != nil {
		return Page{}, animeErr
	}
	return Page{}, filmsErr
}

func (s Set) Episodes(ctx context.Context, ref TitleRef) ([]Episode, error) {
	return s.owner(ref).Episodes(ctx, ref)
}

func (s Set) Sources(ctx context.Context, ref TitleRef, episode int) ([]Source, error) {
	return s.owner(ref).Sources(ctx, ref, episode)
}

func (s Set) TitleName(ctx context.Context, ref TitleRef) (string, error) {
	return s.owner(ref).TitleName(ctx, ref)
}

func (s Set) Info(ctx context.Context, ref TitleRef) (TitleInfo, error) {
	return s.owner(ref).Info(ctx, ref)
}

func (s Set) TitleSources(ctx context.Context, ref TitleRef) ([]Source, error) {
	return s.owner(ref).TitleSources(ctx, ref)
}
