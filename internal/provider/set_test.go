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
	"github.com/basmanjacks/uaanime/internal/providertest"
)

// site — повний провайдер, що підписує кожну відповідь власним ID: за підписом
// видно, хто відповів.
type site struct{ providertest.Stub }

func newSite(id string, search func(context.Context, string, int) (provider.Page, error)) site {
	return site{providertest.Stub{
		IDValue:  id,
		SearchFn: search,
		CatalogFn: func(context.Context, provider.CatalogKind) ([]provider.TitleCard, error) {
			return []provider.TitleCard{card(id, "каталог")}, nil
		},
		EpisodesFn: func(context.Context, provider.TitleRef) ([]provider.Episode, error) {
			return []provider.Episode{{Releases: []provider.Release{{Studio: id}}}}, nil
		},
		SourcesFn: func(context.Context, provider.TitleRef, int) ([]provider.Source, error) {
			return []provider.Source{{Studio: id}}, nil
		},
	}}
}

func (s site) TitleName(context.Context, provider.TitleRef) (string, error) { return s.IDValue, nil }

func (s site) Info(context.Context, provider.TitleRef) (provider.TitleInfo, error) {
	return provider.TitleInfo{TitleRef: provider.TitleRef{Name: s.IDValue}}, nil
}

func (s site) TitleSources(context.Context, provider.TitleRef) ([]provider.Source, error) {
	return []provider.Source{{Studio: s.IDValue}}, nil
}

func card(id, slug string) provider.TitleCard {
	return provider.TitleCard{TitleRef: provider.TitleRef{Provider: id, Slug: slug}}
}

func found(id string, more bool, slugs ...string) func(context.Context, string, int) (provider.Page, error) {
	return func(context.Context, string, int) (provider.Page, error) {
		p := provider.Page{HasMore: more}
		for _, s := range slugs {
			p.Titles = append(p.Titles, card(id, s))
		}
		return p, nil
	}
}

func failed(err error) func(context.Context, string, int) (provider.Page, error) {
	return func(context.Context, string, int) (provider.Page, error) { return provider.Page{}, err }
}

// Усе про тайтл відповідає його сайт, а не перший-ліпший.
func TestSetRoutesByRef(t *testing.T) {
	set := provider.Set{Anime: newSite("anime", nil), Films: newSite("films", nil)}
	for _, tc := range []struct {
		ref  string
		want string
		film bool
	}{
		{"anime", "anime", false},
		{"films", "films", true},
		{"зниклий", "anime", false},
	} {
		ref := provider.TitleRef{Provider: tc.ref, Slug: "1"}
		ctx := t.Context()
		eps, _ := set.Episodes(ctx, ref)
		src, _ := set.Sources(ctx, ref, 1)
		name, _ := set.TitleName(ctx, ref)
		info, _ := set.Info(ctx, ref)
		all, _ := set.TitleSources(ctx, ref)
		got := []string{eps[0].Releases[0].Studio, src[0].Studio, name, info.Name, all[0].Studio}
		if !slices.Equal(got, slices.Repeat([]string{tc.want}, len(got))) {
			t.Errorf("%s: відповіли %v, очікував %s", tc.ref, got, tc.want)
		}
		if provider.IsFilm(set, ref) != tc.film {
			t.Errorf("IsFilm(%s) = %v", tc.ref, !tc.film)
		}
	}
	if cards, _ := set.Catalog(t.Context(), ""); set.ID() != "anime" || cards[0].Provider != "anime" {
		t.Errorf("ID = %q, каталог = %+v, очікував аніме", set.ID(), cards)
	}
	// Провайдер без фільмів про них не знає — і це не помилка.
	if provider.IsFilm(newSite("anime", nil), provider.TitleRef{Provider: "films"}) {
		t.Error("звичайний провайдер назвав тайтл фільмом")
	}
}

func TestSetSearch(t *testing.T) {
	tests := []struct {
		name         string
		anime, films func(context.Context, string, int) (provider.Page, error)
		want         []string
		more         bool
		partial      bool
		err          error
	}{
		{name: "аніме першим", anime: found("anime", false, "a", "b"), films: found("films", true, "c"), want: []string{"a", "b", "c"}, more: true},
		{name: "нічого не знайдено", anime: found("anime", false), films: found("films", false)},
		{name: "фільми впали", anime: found("anime", true, "a"), films: failed(errs.ErrProvider), want: []string{"a"}, more: true, partial: true},
		{name: "аніме впало", anime: failed(errs.ErrOffline), films: found("films", false, "c"), want: []string{"c"}, partial: true},
		{name: "аніме порожнє, фільми впали", anime: found("anime", false), films: failed(errs.ErrProvider), err: errs.ErrProvider},
		{name: "впали обидва — помилка аніме", anime: failed(errs.ErrOffline), films: failed(errs.ErrProvider), err: errs.ErrOffline},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			set := provider.Set{Anime: newSite("anime", tc.anime), Films: newSite("films", tc.films)}
			page, err := set.Search(t.Context(), "q", 1)
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, очікував %v", err, tc.err)
			}
			var got []string
			for _, c := range page.Titles {
				got = append(got, c.Slug)
			}
			if !slices.Equal(got, tc.want) || page.HasMore != tc.more || page.Partial != tc.partial {
				t.Fatalf("видача %v, more %v, partial %v; очікував %+v", got, page.HasMore, page.Partial, tc)
			}
		})
	}
}

// Завислий сайт фільмів затримує пошук аніме на секунди, а не до дедлайну команди.
func TestSetSearchDoesNotWaitForSlowFilms(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		set := provider.Set{
			Anime: newSite("anime", found("anime", false, "a")),
			Films: newSite("films", func(ctx context.Context, _ string, _ int) (provider.Page, error) {
				<-ctx.Done()
				return provider.Page{}, ctx.Err()
			}),
		}
		start := time.Now()
		page, err := set.Search(t.Context(), "q", 1)
		if err != nil || len(page.Titles) != 1 || !page.Partial {
			t.Fatalf("Search = %+v, %v", page, err)
		}
		if waited := time.Since(start); waited > 5*time.Second {
			t.Fatalf("пошук чекав %v", waited)
		}
	})
}
