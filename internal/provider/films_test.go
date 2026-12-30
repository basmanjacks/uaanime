package provider_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// filmSite — сайт фільмів у пам'яті. down — не відповідає взагалі; hang — мовчить
// до дедлайну; pageErr — пошук працює, а сторінка фільму ні.
type filmSite struct {
	id      string
	films   []fakeFilm
	down    error
	pageErr error
	hang    bool
	delay   time.Duration // на кожен запит
	more    bool
}

type fakeFilm struct {
	slug, name, original string
	year                 int
	noVideo              bool
	pageYear             int // на сторінці інший рік, ніж у картці
}

func (s *filmSite) ID() string   { return s.id }
func (s *filmSite) Name() string { return s.id }

func (s *filmSite) RefFromSlug(slug string) (provider.TitleRef, error) {
	return provider.TitleRef{Provider: s.id, Slug: slug}, nil
}

func (s *filmSite) wait(ctx context.Context) error {
	if s.hang {
		<-ctx.Done()
		return ctx.Err()
	}
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return ctx.Err()
	}
	return s.down
}

func (s *filmSite) Search(ctx context.Context, _ string, _ int) (provider.Page, error) {
	if err := s.wait(ctx); err != nil {
		return provider.Page{}, err
	}
	page := provider.Page{HasMore: s.more}
	for _, f := range s.films {
		page.Titles = append(page.Titles, provider.TitleCard{
			TitleRef:     provider.TitleRef{Provider: s.id, Slug: f.slug, Name: f.name},
			OriginalName: f.original, Year: f.year,
		})
	}
	return page, nil
}

func (s *filmSite) Film(ctx context.Context, ref provider.TitleRef) (provider.Film, error) {
	if err := s.wait(ctx); err != nil {
		return provider.Film{}, err
	}
	if s.pageErr != nil {
		return provider.Film{}, s.pageErr
	}
	i := slices.IndexFunc(s.films, func(f fakeFilm) bool { return f.slug == ref.Slug })
	if i < 0 {
		return provider.Film{}, errs.ErrProvider
	}
	f := s.films[i]
	ref.Name = f.name
	film := provider.Film{Info: provider.TitleInfo{TitleRef: ref, OriginalName: f.original, Year: f.year}}
	if f.pageYear != 0 {
		film.Info.Year = f.pageYear
	}
	if !f.noVideo {
		film.Sources = []provider.Source{{Kind: provider.KindMulti, Embed: "https://" + s.id + "/" + f.slug, Episode: 1}}
	}
	return film, nil
}

func names(cards []provider.TitleCard) (out []string) {
	for _, c := range cards {
		out = append(out, c.Provider+":"+c.Slug)
	}
	return out
}

func embeds(sources []provider.Source) (out []string) {
	for _, s := range sources {
		out = append(out, s.Embed)
	}
	return out
}

// Той самий фільм із різних сайтів — один рядок; тезки й частини — різні.
func TestFilmsSearchMerges(t *testing.T) {
	films := provider.Films{
		&filmSite{id: "a", films: []fakeFilm{
			{slug: "1", name: "Сам удома (1990)", original: "Home Alone", year: 1990},
			{slug: "2", name: "Сам удома 2: Загублений у Нью-Йорку (1992)", original: "Home Alone 2: Lost in New York", year: 1992},
			{slug: "3", name: "Піноккіо: Правдива історія (2022)", original: "Pinocchio: A True Story", year: 2022},
			{slug: "4", name: "Тезка (2000)", year: 2000},
			{slug: "5", name: "Тезка (2000)", year: 2000},
		}},
		&filmSite{id: "b", more: true, films: []fakeFilm{
			{slug: "1", name: "Один вдома (1990)", original: "HOME ALONE", year: 1990},
			{slug: "2", name: "Сам удома 2 / Один вдома 2: Загублений (1992)", year: 1992},
			{slug: "3", name: "Піноккіо (2022)", original: "Pinocchio", year: 2022},
			{slug: "6", name: "Сам удома (2021)", year: 2021},
			{slug: "7", name: "Сам удома"},
		}},
		&filmSite{id: "c", films: []fakeFilm{{slug: "1", name: "Сам удома 1 / Один вдома 1 (1990)", year: 1990}}},
	}
	page, err := films.Search(t.Context(), "", 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a:1", "a:2", "a:3", "a:4", "a:5", "b:3", "b:6", "b:7"}
	if got := names(page.Titles); !slices.Equal(got, want) || !page.HasMore || page.Partial {
		t.Errorf("видача %v (more %v, partial %v), очікував %v", got, page.HasMore, page.Partial, want)
	}

	// Перший сайт назви «Один вдома» не знає, але решта каже, що це той самий фільм.
	page, err = films.Search(t.Context(), "один вдома", 1)
	if err != nil || !slices.Equal(names(page.Titles)[:2], []string{"a:1", "a:2"}) {
		t.Errorf("інша назва: %v, %v", names(page.Titles), err)
	}
	// Збіг у назві — над тим, що сайт знайшов у описі.
	page, err = films.Search(t.Context(), "піноккіо", 1)
	if err != nil || !slices.Equal(names(page.Titles)[:2], []string{"a:3", "b:3"}) {
		t.Errorf("збіги в назві не першими: %v, %v", names(page.Titles), err)
	}
}

func TestFilmsSearchFailures(t *testing.T) {
	ok := &filmSite{id: "ok", films: []fakeFilm{{slug: "1", name: "Шрек (2001)", year: 2001}}}
	dead := &filmSite{id: "dead", down: errs.ErrOffline}
	broken := &filmSite{id: "broken", down: errs.ErrProvider}
	page, err := provider.Films{dead, ok}.Search(t.Context(), "шрек", 1)
	if err != nil || len(page.Titles) != 1 || !page.Partial {
		t.Errorf("один сайт живий: %+v, %v", page, err)
	}
	page, err = provider.Films{dead, &filmSite{id: "empty"}}.Search(t.Context(), "шрек", 1)
	if err != nil || len(page.Titles) != 0 || !page.Partial {
		t.Errorf("живий нічого не знайшов: %+v, %v", page, err)
	}
	if _, err = (provider.Films{dead, broken}).Search(t.Context(), "шрек", 1); !errors.Is(err, errs.ErrOffline) {
		t.Errorf("усі мертві: %v", err)
	}
}

func TestFilmsSources(t *testing.T) {
	home := fakeFilm{slug: "1", name: "Сам удома (1990)", original: "Home Alone", year: 1990}
	other := fakeFilm{slug: "9", name: "Один вдома (1990)", original: "Home Alone", year: 1990}
	with := func(f fakeFilm, change func(*fakeFilm)) []fakeFilm { change(&f); return []fakeFilm{f} }
	spare := &filmSite{id: "b", films: []fakeFilm{{slug: "8", name: "Сам удома (2021)", year: 2021}, other}}

	for _, tc := range []struct {
		name string
		own  *filmSite
		rest []provider.FilmSite
		want []string
		err  error
	}{
		{name: "свій сайт перший", own: &filmSite{films: []fakeFilm{home}}, rest: []provider.FilmSite{spare}, want: []string{"https://a/1", "https://b/9"}},
		{name: "свій сайт упав", own: &filmSite{down: errs.ErrOffline}, rest: []provider.FilmSite{&filmSite{id: "b", films: with(other, func(f *fakeFilm) { f.name = home.name })}}, want: []string{"https://b/9"}},
		{name: "на своєму лише трейлер", own: &filmSite{films: with(home, func(f *fakeFilm) { f.noVideo = true })}, rest: []provider.FilmSite{spare}, want: []string{"https://b/9"}},
		{name: "запасний упав", own: &filmSite{films: []fakeFilm{home}}, rest: []provider.FilmSite{&filmSite{id: "b", down: errs.ErrProvider}, &filmSite{id: "c", pageErr: errs.ErrProvider, films: []fakeFilm{other}}}, want: []string{"https://a/1"}},
		{name: "на сторінці запасного інший рік", own: &filmSite{films: []fakeFilm{home}}, rest: []provider.FilmSite{&filmSite{id: "b", films: with(other, func(f *fakeFilm) { f.pageYear = 1991 })}}, want: []string{"https://a/1"}},
		{name: "відео ніде немає", own: &filmSite{films: with(home, func(f *fakeFilm) { f.noVideo = true })}, rest: []provider.FilmSite{&filmSite{id: "b"}}, err: errs.ErrNoStream},
		{name: "упали всі — помилка свого", own: &filmSite{down: errs.ErrOffline}, rest: []provider.FilmSite{&filmSite{id: "b", down: errs.ErrProvider}}, err: errs.ErrOffline},
		{name: "серіал не підміняється фільмом", own: &filmSite{pageErr: errs.ErrSeries}, rest: []provider.FilmSite{spare}, err: errs.ErrSeries},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.own.id = "a"
			films := append(provider.Films{tc.own}, tc.rest...)
			ref := provider.TitleRef{Provider: "a", Slug: "1", Name: home.name}
			sources, err := films.Sources(t.Context(), ref, 1)
			if !errors.Is(err, tc.err) || !slices.Equal(embeds(sources), tc.want) {
				t.Fatalf("Sources = %v, %v; очікував %v, %v", embeds(sources), err, tc.want, tc.err)
			}
			eps, err := films.Episodes(t.Context(), ref)
			if !errors.Is(err, tc.err) || (tc.err == nil) != (len(eps) == 1) {
				t.Errorf("Episodes = %+v, %v", eps, err)
			}
		})
	}
}

// Без року фільм не відрізнити від ремейка: краще нічого, ніж чужий фільм.
func TestFilmsWithoutYearHaveNoSpare(t *testing.T) {
	films := provider.Films{
		&filmSite{id: "a", down: errs.ErrProvider},
		&filmSite{id: "b", films: []fakeFilm{{slug: "1", name: "Дюна (2021)", year: 2021}}},
	}
	ref := provider.TitleRef{Provider: "a", Slug: "1", Name: "Дюна"}
	if sources, err := films.Sources(t.Context(), ref, 1); !errors.Is(err, errs.ErrProvider) {
		t.Errorf("Sources = %v, %v", sources, err)
	}
	if _, err := films.Sources(t.Context(), ref, 2); !errors.Is(err, errs.ErrNoStream) {
		t.Errorf("серія 2: %v", err)
	}
}

// Завислий сайт коштує секунд: у пошуку — п'ять, а коли відео вже є — дві.
func TestFilmsDoNotWaitForHungSite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		films := provider.Films{
			&filmSite{id: "a", films: []fakeFilm{{slug: "1", name: "Шрек (2001)", year: 2001}}},
			&filmSite{id: "b", hang: true},
		}
		start := time.Now()
		page, err := films.Search(t.Context(), "шрек", 1)
		if waited := time.Since(start); err != nil || len(page.Titles) != 1 || !page.Partial || waited > 5*time.Second {
			t.Errorf("пошук: %+v, %v за %v", page, err, waited)
		}
		start = time.Now()
		sources, err := films.Sources(t.Context(), page.Titles[0].TitleRef, 1)
		if waited := time.Since(start); err != nil || len(sources) != 1 || waited > 2*time.Second {
			t.Errorf("джерела: %v, %v за %v", embeds(sources), err, waited)
		}
	})
}

// Повільний сайт не встигає до звичайного запиту, але довший пошук його чекає.
func TestFilmsRescueWaitsForSlowSite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shrek := fakeFilm{slug: "1", name: "Шрек (2001)", year: 2001}
		set := provider.Set{Anime: newSite("anime", nil), Films: provider.Films{
			&filmSite{id: "a", films: []fakeFilm{shrek}},
			&filmSite{id: "b", films: []fakeFilm{shrek}, delay: 1500 * time.Millisecond},
		}}
		ref := provider.TitleRef{Provider: "a", Slug: "1", Name: shrek.name}
		if sources, err := set.Sources(t.Context(), ref, 1); err != nil || len(sources) != 1 {
			t.Errorf("Sources = %v, %v", embeds(sources), err)
		}
		if sources, err := set.Rescue(t.Context(), ref); err != nil || len(sources) != 2 {
			t.Errorf("Rescue = %v, %v", embeds(sources), err)
		}
		if sources, err := set.Rescue(t.Context(), provider.TitleRef{Provider: "anime", Slug: "1"}); err != nil || sources != nil {
			t.Errorf("аніме: %v, %v", embeds(sources), err)
		}
	})
}
