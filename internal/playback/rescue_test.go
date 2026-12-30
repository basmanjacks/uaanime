package playback

import (
	"context"
	"errors"
	"testing"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/extractor"
	"github.com/basmanjacks/uaanime/internal/library"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/providertest"
)

// slowSpare — провайдер, у якого запасне відео знаходиться лише довшим пошуком.
type slowSpare struct {
	providertest.Stub
	more    []provider.Source
	rescues int
	during  func() // що встигає статися, поки триває довший пошук
}

func (p *slowSpare) Rescue(context.Context, provider.TitleRef) ([]provider.Source, error) {
	p.rescues++
	if p.during != nil {
		p.during()
	}
	return p.more, nil
}

func TestResolveRescuesOnlyWhenNothingPlays(t *testing.T) {
	const dead, live = "https://dead.invalid/1", "https://live.invalid/1"
	src := func(embed string) provider.Source {
		return provider.Source{Kind: provider.KindMulti, Embed: embed, Episode: 1}
	}
	stream := []extractor.Stream{{URL: "https://video.invalid/stream.m3u8"}}
	deadHost := stubExtractor{handle: dead, err: errs.ErrProvider}
	liveHost := stubExtractor{handle: live, streams: stream}

	for _, tc := range []struct {
		name    string
		sources []provider.Source
		more    []provider.Source
		want    string
		rescues int
	}{
		{name: "грає й так", sources: []provider.Source{src(dead), src(live)}, want: live},
		{name: "знайшлося деінде", sources: []provider.Source{src(dead)}, more: []provider.Source{src(dead), src(live)}, want: live, rescues: 1},
		{name: "деінде те саме", sources: []provider.Source{src(dead)}, more: []provider.Source{src(dead)}, rescues: 1},
		{name: "деінде теж мертве", sources: []provider.Source{src(dead)}, more: []provider.Source{src("https://other.invalid/1")}, rescues: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := provider.TitleRef{Provider: "stub", Slug: "1-title", Name: "Шрек (2001)"}
			p := &slowSpare{Stub: sourcesStub(tc.sources), more: tc.more}
			engine := &Engine{Provider: p, Extractors: []extractor.Extractor{deadHost, liveHost}, Lib: &library.Library{}}

			res, err := engine.Resolve(t.Context(), ref, 1, nil)
			if tc.want == "" {
				if !errors.Is(err, errs.ErrProvider) {
					t.Fatalf("err = %v, очікував першу помилку", err)
				}
			} else if err != nil || res.Source.Embed != tc.want {
				t.Fatalf("Resolve = %+v, %v; очікував %s", res, err, tc.want)
			}
			if p.rescues != tc.rescues {
				t.Errorf("довших пошуків %d, очікував %d", p.rescues, tc.rescues)
			}
			// Знайдене запам'ятовано: повтор уже не шукає знову.
			if tc.want != "" {
				if _, err := engine.Resolve(t.Context(), ref, 1, nil); err != nil || p.rescues != tc.rescues {
					t.Errorf("повтор: %v, довших пошуків %d", err, p.rescues)
				}
			}
		})
	}
}

// Озвучення впало, швидко знайшлися лише субтитри: перш ніж їх грати, варто
// пошукати довше. А хто саби й хотів, той не чекає.
func TestResolveSearchesLongerBeforeSubs(t *testing.T) {
	const dead, subs, voiced = "https://dead.invalid/1", "https://subs.invalid/1", "https://voiced.invalid/1"
	host := func(handle string) stubExtractor {
		return stubExtractor{handle: handle, streams: []extractor.Stream{{URL: "https://video.invalid/stream.m3u8"}}}
	}
	known := []provider.Source{
		{Kind: provider.KindMulti, Embed: dead, Episode: 1},
		{Kind: provider.KindSub, Embed: subs, Episode: 1},
	}
	for _, tc := range []struct {
		name    string
		more    []provider.Source
		prefer  provider.Kind
		want    string
		rescues int
	}{
		{name: "озвучення є деінде", more: []provider.Source{{Kind: provider.KindMulti, Embed: voiced, Episode: 1}}, want: voiced, rescues: 1},
		{name: "озвучення немає ніде", want: subs, rescues: 1},
		{name: "людина хоче субтитри", prefer: provider.KindSub, want: subs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &slowSpare{Stub: sourcesStub(known), more: tc.more}
			engine := &Engine{
				Provider: p, Lib: &library.Library{}, Prefs: library.Prefs{PreferKind: tc.prefer},
				Extractors: []extractor.Extractor{stubExtractor{handle: dead, err: errs.ErrProvider}, host(subs), host(voiced)},
			}
			res, err := engine.Resolve(t.Context(), provider.TitleRef{Provider: "stub", Slug: "1-title"}, 1, nil)
			if err != nil || res.Source.Embed != tc.want || p.rescues != tc.rescues {
				t.Fatalf("Resolve = %+v, %v; довших пошуків %d", res, err, p.rescues)
			}
		})
	}
}

// Явний вибір субтитрів, знайдених довшим пошуком, не викидає з memo озвучення.
func TestRescueKeepsKnownSources(t *testing.T) {
	const voiced, subs = "https://voiced.invalid/1", "https://subs.invalid/1"
	stream := []extractor.Stream{{URL: "https://video.invalid/stream.m3u8"}}
	p := &slowSpare{
		Stub: sourcesStub([]provider.Source{{Kind: provider.KindMulti, Embed: voiced, Episode: 1}}),
		more: []provider.Source{{Kind: provider.KindSub, Embed: subs, Episode: 1}},
	}
	engine := &Engine{Provider: p, Lib: &library.Library{}, Extractors: []extractor.Extractor{
		stubExtractor{handle: voiced, streams: stream}, stubExtractor{handle: subs, streams: stream},
	}}
	ref := provider.TitleRef{Provider: "stub", Slug: "1-title"}
	res, err := engine.ResolveWith(t.Context(), ref, 1, Hints{Release: provider.Release{Kind: provider.KindSub}}, nil)
	if err != nil || res.Source.Embed != subs {
		t.Fatalf("субтитри: %+v, %v", res, err)
	}
	if res, err = engine.Resolve(t.Context(), ref, 1, nil); err != nil || res.Source.Embed != voiced {
		t.Fatalf("автоматичний вибір: %+v, %v", res, err)
	}
}

// Плеєра свого сайту ніхто не вміє: вибір якості теж мусить дочекатися запасного.
func TestReleaseChoicesRescue(t *testing.T) {
	const live = "https://live.invalid/1"
	p := &slowSpare{
		Stub: sourcesStub([]provider.Source{{Kind: provider.KindMulti, Embed: "https://unknown.invalid/1", Episode: 1}}),
		more: []provider.Source{{Kind: provider.KindMulti, Embed: live, Episode: 1}},
	}
	engine := &Engine{Provider: p, Lib: &library.Library{}, Extractors: []extractor.Extractor{stubExtractor{handle: live}}}
	ref := provider.TitleRef{Provider: "stub", Slug: "1-title"}
	choices, err := engine.ReleaseChoices(t.Context(), ref, 1)
	if err != nil || len(choices) != 1 {
		t.Fatalf("ReleaseChoices = %+v, %v", choices, err)
	}

	// Єдиний реліз береться без питань, тож самі субтитри — привід шукати далі,
	// хіба що людина їх і хоче.
	const subs = "https://subs.invalid/1"
	p.Stub = sourcesStub([]provider.Source{{Kind: provider.KindSub, Embed: subs, Episode: 1}})
	for _, tc := range []struct {
		prefer provider.Kind
		want   int
	}{{"", 2}, {provider.KindSub, 1}} {
		engine := &Engine{Provider: p, Lib: &library.Library{}, Extractors: []extractor.Extractor{stubExtractor{handle: live}, stubExtractor{handle: subs}}}
		choices, err := engine.ReleaseChoicesWith(t.Context(), ref, 1, Hints{NoLocal: true, Prefs: library.Prefs{PreferKind: tc.prefer}})
		if err != nil || len(choices) != tc.want {
			t.Errorf("перевага %q: %+v, %v", tc.prefer, choices, err)
		}
	}
}

// Поки тривав довший пошук, паралельний запит знайшов своє: memo має обидва.
func TestRescueKeepsConcurrentlyFoundSources(t *testing.T) {
	ref := provider.TitleRef{Provider: "stub", Slug: "1-title"}
	src := func(embed string) provider.Source {
		return provider.Source{Kind: provider.KindMulti, Embed: embed, Episode: 1}
	}
	p := &slowSpare{Stub: sourcesStub(nil), more: []provider.Source{src("https://b.invalid/1")}}
	engine := &Engine{Provider: p, Lib: &library.Library{}}
	p.during = func() { engine.rememberSources(ref, 1, []provider.Source{src("https://c.invalid/1")}) }
	engine.moreSources(t.Context(), ref, 1, []provider.Source{src("https://a.invalid/1")})
	if got, _ := engine.cachedSources(ref, 1); len(got) != 3 {
		t.Errorf("memo = %+v", got)
	}
}

// Екстрактор дав адресу, а CDN її не віддає: завантажувач питає довший пошук.
func TestDownloadTargetSearchesFurther(t *testing.T) {
	const dead, live = "https://dead.invalid/1", "https://live.invalid/1"
	src := func(embed string, kind provider.Kind) provider.Source {
		return provider.Source{Kind: kind, Embed: embed, Episode: 1}
	}
	host := func(embed string) stubExtractor {
		return stubExtractor{handle: embed, streams: []extractor.Stream{{URL: embed + ".m3u8"}}}
	}
	p := &slowSpare{
		Stub: sourcesStub([]provider.Source{src(dead, provider.KindMulti)}),
		more: []provider.Source{src(dead, provider.KindMulti), src(live, provider.KindMulti), src("https://subs.invalid/1", provider.KindSub)},
	}
	engine := &Engine{Provider: p, Lib: &library.Library{}, Extractors: []extractor.Extractor{host(dead), host(live), host("https://subs.invalid/1")}}
	ref := provider.TitleRef{Provider: "stub", Slug: "1-title"}
	res, err := engine.Resolve(t.Context(), ref, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := engine.DownloadTarget(t.Context(), ref, 1, res)
	if p.rescues != 0 {
		t.Errorf("довший пошук без потреби: %d", p.rescues)
	}
	if more := target.More(t.Context()); len(more) != 1 || more[0][0].URL != live+".m3u8" {
		t.Errorf("More = %+v", more)
	}
}
