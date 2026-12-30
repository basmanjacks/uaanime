package download

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
		later   bool  // запасного знаходить лише довший пошук
		dead    bool  // перший хост не віддає вже плейлиста
		err     error
	}{
		{name: "звичайне", mode: ReplaceNone, heights: []int{1080, 720}},
		{name: "заміна", mode: ReplaceEpisode, heights: []int{1080, 720}},
		{name: "запасного знайшов довший пошук", mode: ReplaceNone, heights: []int{1080, 720}, later: true},
		{name: "довший пошук, коли плейлиста немає", mode: ReplaceNone, heights: []int{1080, 720}, later: true, dead: true},
		{name: "на запасному іншої якості немає", mode: ReplaceNone, heights: []int{480}, err: errs.ErrProvider},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quick(t, time.Second)
			dir := t.TempDir()
			dying := downloadtest.NewHLS(t, downloadtest.HLSOptions{Host: "dying.test", Segments: 8, Referer: streamHeaders["Referer"]})
			dying.FailSegment(5, 100, http.StatusServiceUnavailable)
			spare := downloadtest.NewHLS(t, downloadtest.HLSOptions{Host: "spare.test", Segments: 5, Heights: tc.heights, Referer: streamHeaders["Referer"]})
			hosts := spare.Rewrites()
			if !tc.dead {
				maps.Copy(hosts, dying.Rewrites())
			}

			if tc.mode != ReplaceNone {
				saveEpisode(t, filepath.Join(dir, "Фрірен"), refFrieren, 1, "FanVoxUA", provider.KindDub, 480, "стара")
			}
			job := jobFor(dir, refFrieren, 1, 720, dying.URL())
			job.Replace = tc.mode
			first := job.Resolve
			job.Resolve = func(ctx context.Context) (Target, error) {
				tgt, err := first(ctx)
				found := [][]extractor.Stream{{{URL: spare.URL(), Headers: streamHeaders}}}
				if tc.later {
					tgt.More = func(context.Context) [][]extractor.Stream { return found }
				} else {
					tgt.Alternates = found
				}
				return tgt, err
			}

			var seen []Progress
			p, err := run(t.Context(), fetcherFor(downloadtest.Transport(hosts)), job, func(p Progress) { seen = append(seen, p) })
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
			restarted := slices.ContainsFunc(seen, func(p Progress) bool {
				return p.State == StateRunning && p.Segments == 5 && p.Bytes == 0 && p.BytesPerSec == 0 && p.ETA == 0
			})
			if !restarted {
				t.Error("про початок з нуля не повідомлено")
			}
		})
	}
}

// Запасний файл більший за вільне місце: відмова до першого його байта.
func TestFillChecksSpaceForSpare(t *testing.T) {
	quick(t, time.Second)
	dying := downloadtest.NewHLS(t, downloadtest.HLSOptions{Host: "dying.test", Segments: 3, Referer: streamHeaders["Referer"]})
	dying.FailSegment(1, 100, http.StatusServiceUnavailable)
	spare := downloadtest.NewHLS(t, downloadtest.HLSOptions{Host: "spare.test", Segments: 3, Referer: streamHeaders["Referer"]})
	hosts := dying.Rewrites()
	maps.Copy(hosts, spare.Rewrites())
	f := fetcherFor(downloadtest.Transport(hosts))
	plan, err := BuildBestPlan(t.Context(), f, [][]extractor.Stream{
		{{URL: dying.URL(), Headers: streamHeaders}}, {{URL: spare.URL(), Headers: streamHeaders}},
	}, 720)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := plan.Pick(720)
	for i := range plan.spares[0].Qualities {
		plan.spares[0].Qualities[i].Bytes = 1 << 60
	}
	part, err := os.CreateTemp(t.TempDir(), "part")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = part.Close() }()
	planned := spare.RequestCount()
	err = fill(t.Context(), f, plan, q, part, &Progress{}, func(Progress) {}, nil)
	if !errors.Is(err, errs.ErrDiskFull) || spare.RequestCount() != planned {
		t.Errorf("fill = %v, запитів до запасного %d", err, spare.RequestCount()-planned)
	}
}
