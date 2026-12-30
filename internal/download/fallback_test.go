package download

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/basmanjacks/uaanime/internal/downloadtest"
	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/extractor"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// Хост замовк посеред файла: завантаження починається спочатку з іншого хоста
// того самого релізу — і звичайне, і заміна. Кількість сегментів різна, тож
// мішанина двох хостів видала б себе байтами.
func TestRunMovesToNextHostMidway(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    ReplaceMode
		heights []int // запасного хоста
		err     error
	}{
		{name: "звичайне", mode: ReplaceNone, heights: []int{1080, 720}},
		{name: "заміна", mode: ReplaceEpisode, heights: []int{1080, 720}},
		{name: "на запасному іншої якості немає", mode: ReplaceNone, heights: []int{480}, err: errs.ErrProvider},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quick(t, time.Second)
			dir := t.TempDir()
			dying := downloadtest.NewHLS(t, downloadtest.HLSOptions{Host: "dying.test", Segments: 8, Referer: streamHeaders["Referer"]})
			dying.FailSegment(5, 100, http.StatusServiceUnavailable)
			spare := downloadtest.NewHLS(t, downloadtest.HLSOptions{Host: "spare.test", Segments: 5, Heights: tc.heights, Referer: streamHeaders["Referer"]})
			hosts := dying.Rewrites()
			maps.Copy(hosts, spare.Rewrites())

			if tc.mode != ReplaceNone {
				saveEpisode(t, filepath.Join(dir, "Фрірен"), refFrieren, 1, "FanVoxUA", provider.KindDub, 480, "стара")
			}
			job := jobFor(dir, refFrieren, 1, 720, dying.URL())
			job.Replace = tc.mode
			first := job.Resolve
			job.Resolve = func(ctx context.Context) (Target, error) {
				tgt, err := first(ctx)
				tgt.Alternates = [][]extractor.Stream{{{URL: spare.URL(), Headers: streamHeaders}}}
				return tgt, err
			}

			p, err := run(t.Context(), fetcherFor(downloadtest.Transport(hosts)), job, nil)
			if tc.err != nil {
				if !errors.Is(err, tc.err) || p.State != StateFailed {
					t.Fatalf("run = %+v, %v", p, err)
				}
				assertClean(t, filepath.Join(dir, "Фрірен"))
				return
			}
			if err != nil || p.State != StateDone || p.SegmentsDone != 5 || p.Segments != 5 {
				t.Fatalf("run = %+v, %v", p, err)
			}
			if want := spare.Expected(720); !bytes.Equal(readFile(t, p.Path), want) || p.Bytes != int64(len(want)) {
				t.Fatal("у файлі не рівно те, що віддав запасний хост")
			}
		})
	}
}
