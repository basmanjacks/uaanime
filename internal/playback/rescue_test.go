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
}

func (p *slowSpare) Rescue(context.Context, provider.TitleRef) ([]provider.Source, error) {
	p.rescues++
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
			// Знайдене запам'ятовано: повтор уже не питає мертвих і не шукає знову.
			if tc.want != "" {
				if _, err := engine.Resolve(t.Context(), ref, 1, nil); err != nil || p.rescues != tc.rescues {
					t.Errorf("повтор: %v, довших пошуків %d", err, p.rescues)
				}
			}
		})
	}
}
