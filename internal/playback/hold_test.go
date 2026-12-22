//go:build unix

package playback

import (
	"context"
	"errors"
	"testing"

	"github.com/basmanjacks/uaanime/internal/download"
	"github.com/basmanjacks/uaanime/internal/extractor"
	"github.com/basmanjacks/uaanime/internal/player"
	"github.com/basmanjacks/uaanime/internal/playertest"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/store"
)

// claimingPlayer на старті сесії пробує зайняти файл, як це робить заміна.
type claimingPlayer struct {
	*playertest.Player
	path string
	got  error
}

var errHeld = errors.New("файл тримають")

func (p *claimingPlayer) Start(ctx context.Context, url, title string, headers map[string]string, at float64) (player.Session, error) {
	c, err := store.ClaimFile(p.path, errHeld)
	if err == nil {
		_ = c.Close()
	}
	p.got = err
	return p.Player.Start(ctx, url, title, headers, at)
}

// Збережена серія зайнята рівно на час сесії.
func TestRunHoldsLocalFile(t *testing.T) {
	path := saveFile(t, t.TempDir(), download.Parts{Title: localTitleName, Episode: 1, Studio: "FanVoxUA", Kind: provider.KindDub, Height: 720, Ext: ".ts"}, true)
	for _, local := range []bool{true, false} {
		fp := &claimingPlayer{Player: &playertest.Player{Sessions: []*playertest.Session{playertest.NewSession(player.EndQuit, []float64{1}, []float64{10})}}, path: path}
		eng, _, _ := journalEngine(t)
		eng.Player = fp
		res := &Resolved{Episode: 1, Local: local, Stream: extractor.Stream{URL: path}}
		if _, err := eng.Run(t.Context(), res, "title-id"); err != nil {
			t.Fatal(err)
		}
		if held := errors.Is(fp.got, errHeld); held != local {
			t.Fatalf("local=%v: під час сесії %v", local, fp.got)
		}
		c, err := store.ClaimFile(path, errHeld)
		if err != nil {
			t.Fatalf("після сесії файл зайнятий: %v", err)
		}
		_ = c.Close()
	}
}
