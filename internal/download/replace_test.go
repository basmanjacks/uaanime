package download

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/basmanjacks/uaanime/internal/downloadtest"
	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/store"
)

// replaceBench — тека з уже збереженою серією і стенд, що віддає нову версію
// як FanVoxUA/dub.
type replaceBench struct {
	dir, folder string
	hls         *downloadtest.HLSServer
}

func newReplaceBench(t *testing.T) replaceBench {
	t.Helper()
	quick(t, time.Second)
	dir := t.TempDir()
	return replaceBench{
		dir: dir, folder: filepath.Join(dir, "Фрірен"),
		hls: downloadtest.NewHLS(t, downloadtest.HLSOptions{Segments: 3, Referer: streamHeaders["Referer"]}),
	}
}

func (b replaceBench) job(mode ReplaceMode, height int) Job {
	j := jobFor(b.dir, refFrieren, 1, height, b.hls.URL())
	j.Replace = mode
	return j
}

func (b replaceBench) run(t *testing.T, j Job) (Progress, error) {
	t.Helper()
	return run(t.Context(), fetcherFor(downloadtest.Transport(b.hls.Rewrites())), j, nil)
}

func as(j Job, studio string, kind provider.Kind) Job {
	inner := j.Resolve
	j.Resolve = func(ctx context.Context) (Target, error) {
		tgt, err := inner(ctx)
		tgt.Studio, tgt.Kind = studio, kind
		return tgt, err
	}
	return j
}

// noStaging: у службовій теці не лишилося жодного недокачаного файла.
func noStaging(t *testing.T, dir string) {
	t.Helper()
	if got := entries(t, stagingDir(dir)); len(got) != 0 {
		t.Errorf("у службовій теці лишилося %v", got)
	}
}

// Головний сценарій: нова версія на місці, стара з sidecar-ом у кошику, чужа
// недоторкана, а restore повертає все, як було.
func TestReplaceSwapsVersions(t *testing.T) {
	cases := []struct {
		name   string
		mode   ReplaceMode
		sub    string
		kind   provider.Kind
		height int
	}{
		{"субтитри на озвучення", ReplaceSubs, "Фрірен", provider.KindSub, 1080},
		{"720p на 1080p", ReplaceLower, "Фрірен", provider.KindDub, 720},
		{"download --replace", ReplaceEpisode, "Фрірен", provider.KindDub, 480},
		{"plex", ReplaceSubs, filepath.Join("Фрірен", "Season 01"), provider.KindSub, 720},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newReplaceBench(t)
			folder := filepath.Join(b.dir, c.sub)
			old := saveEpisode(t, folder, refFrieren, 1, "FanVoxUA", c.kind, c.height, "стара")
			other := saveEpisode(t, folder, refFrieren, 2, "FanVoxUA", c.kind, c.height, "інша серія")
			foreign := filepath.Join(folder, mediaName(refFrieren, 1, "Torrent", provider.KindDub, 1080, "mkv"))
			writeBody(t, foreign, "чуже")

			p, err := b.run(t, b.job(c.mode, 1080))
			if err != nil || p.State != StateDone || p.ReplaceErr != nil {
				t.Fatalf("run = %+v, %v", p, err)
			}
			if filepath.Dir(p.Path) != folder || p.TrashID == "" || !slices.Equal(p.Replaced, []string{old}) {
				t.Fatalf("прогрес = %+v", p)
			}
			if string(readFile(t, p.Path)) != string(b.hls.Expected(1080)) {
				t.Fatal("нова версія не ціла")
			}
			if string(readFile(t, foreign)) != "чуже" || string(readFile(t, other)) != "інша серія" {
				t.Fatal("змінено сторонній файл")
			}
			own := ownFiles(Saved(b.dir, refFrieren)[1])
			if len(own) != 1 || own[0].Path != p.Path || own[0].Height != 1080 {
				t.Fatalf("свої файли серії = %+v", own)
			}
			noStaging(t, b.dir)

			items := ListTrash(b.dir)
			if len(items) != 1 || items[0].Reason != TrashReplaced || items[0].Ref.Name != refFrieren.Name {
				t.Fatalf("ListTrash = %+v", items)
			}
			if _, err := RestoreTrash(b.dir, p.TrashID, false); err != nil {
				t.Fatal(err)
			}
			if string(readFile(t, old)) != "стара" {
				t.Fatal("стара версія не повернулася")
			}
			if _, ok := readSidecar(old); !ok {
				t.Fatal("стара версія повернулася без sidecar-а")
			}
		})
	}
}

// Без Replace усе як раніше: новий файл поруч, кошика немає.
func TestNoReplaceKeepsBoth(t *testing.T) {
	b := newReplaceBench(t)
	saveEpisode(t, b.folder, refFrieren, 1, "FanVoxUA", provider.KindSub, 720, "стара")
	p, err := b.run(t, b.job(ReplaceNone, 1080))
	if err != nil || p.TrashID != "" || p.Replaced != nil {
		t.Fatalf("run = %+v, %v", p, err)
	}
	if got := Saved(b.dir, refFrieren)[1]; len(got) != 2 {
		t.Fatalf("Saved = %+v", got)
	}
	if _, err := os.Lstat(trashRoot(b.dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("звичайне завантаження створило кошик")
	}
}

// Відмови до першого сегмента і збої посередині: на диску рівно те, що було.
func TestReplaceFailureKeepsOld(t *testing.T) {
	probe := func(oldInfo, newInfo MediaInfo, newErr error) ProbeFunc {
		return func(_ context.Context, path string) (MediaInfo, error) {
			if strings.HasSuffix(path, partSuffix) {
				return newInfo, newErr
			}
			return oldInfo, nil
		}
	}
	ep := MediaInfo{Height: 720, DurationSec: 1000}
	cases := []struct {
		name   string
		kind   provider.Kind
		height int
		mode   ReplaceMode
		setup  func(*testing.T, replaceBench, *Job)
		want   error
		// early — відмова має прийти раніше за сегменти.
		early bool
	}{
		{"обрив сегмента", provider.KindSub, 720, ReplaceSubs, func(_ *testing.T, b replaceBench, _ *Job) { b.hls.FailSegment(2, 100, http.StatusNotFound) }, nil, false},
		{"озвучення на субтитри", provider.KindDub, 720, ReplaceEpisode, func(_ *testing.T, _ replaceBench, j *Job) { *j = as(*j, "FanVoxUA", provider.KindSub) }, errs.ErrVoiceLoss, true},
		{"озвучення вже є", provider.KindDub, 720, ReplaceSubs, nil, errs.ErrNotNeeded, true},
		{"якість не краща", provider.KindDub, 1080, ReplaceLower, nil, errs.ErrNoBetterQuality, true},
		{"якість старого невідома", provider.KindDub, 0, ReplaceLower, nil, errs.ErrNoBetterQuality, true},
		{"та сама версія", provider.KindDub, 1080, ReplaceEpisode, nil, errs.ErrAlreadySaved, true},
		{"дивляться", provider.KindSub, 720, ReplaceSubs, func(t *testing.T, b replaceBench, _ *Job) {
			c, err := store.ShareFile(Saved(b.dir, refFrieren)[1][0].Path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
		}, errs.ErrPlaying, true},
		{"бот переносить теки", provider.KindSub, 720, ReplaceSubs, func(t *testing.T, b replaceBench, _ *Job) { writeBody(t, MigrationFlagPath(b.dir), "") }, errs.ErrLayoutConflict, true},
		{"новий файл не читається", provider.KindSub, 720, ReplaceSubs, func(_ *testing.T, _ replaceBench, j *Job) { j.Probe = probe(ep, MediaInfo{}, errs.ErrFileDamaged) }, errs.ErrFileDamaged, false},
		{"інша тривалість", provider.KindSub, 720, ReplaceSubs, func(_ *testing.T, _ replaceBench, j *Job) {
			j.Probe = probe(ep, MediaInfo{Height: 1080, DurationSec: 940}, nil)
		}, errs.ErrDurationMismatch, false},
		{"справжня висота не краща", provider.KindDub, 720, ReplaceLower, func(_ *testing.T, _ replaceBench, j *Job) {
			j.Probe = probe(ep, MediaInfo{Height: 720, DurationSec: 1000}, nil)
		}, errs.ErrNoBetterQuality, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newReplaceBench(t)
			saveEpisode(t, b.folder, refFrieren, 1, "FanVoxUA", c.kind, c.height, "стара")
			j := b.job(c.mode, 1080)
			if c.setup != nil {
				c.setup(t, b, &j)
			}
			before := tree(t, b.dir)
			_, err := b.run(t, j)
			if err == nil {
				t.Fatal("заміна вдалася")
			}
			if c.want != nil {
				wantErr(t, err, c.want)
			}
			sameTree(t, "невдала заміна", tree(t, b.dir), before)
			noStaging(t, b.dir)
			if c.early && slices.ContainsFunc(b.hls.Paths(), func(p string) bool { return strings.Contains(p, "segment") }) {
				t.Error("сегменти качалися попри відмову")
			}
		})
	}
}

// Розумна різниця тривалості й недоступний ffprobe заміні не заважають.
func TestReplaceProbeTolerance(t *testing.T) {
	for name, probe := range map[string]ProbeFunc{
		"4 % різниці": func(_ context.Context, path string) (MediaInfo, error) {
			if strings.HasSuffix(path, partSuffix) {
				return MediaInfo{Height: 1080, DurationSec: 1040}, nil
			}
			return MediaInfo{Height: 720, DurationSec: 1000}, nil
		},
		"старий не читається": func(_ context.Context, path string) (MediaInfo, error) {
			return MediaInfo{}, errs.ErrFileDamaged
		},
		"ffprobe не запустився": func(_ context.Context, path string) (MediaInfo, error) {
			if strings.HasSuffix(path, partSuffix) {
				return MediaInfo{}, errors.New("збій")
			}
			return MediaInfo{Height: 720, DurationSec: 1000}, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newReplaceBench(t)
			saveEpisode(t, b.folder, refFrieren, 1, "FanVoxUA", provider.KindSub, 720, "стара")
			j := b.job(ReplaceSubs, 1080)
			j.Probe = probe
			if p, err := b.run(t, j); err != nil || p.TrashID == "" {
				t.Fatalf("run = %+v, %v", p, err)
			}
		})
	}
}

// Перегляд почався вже під час завантаження: підміни немає, старий файл цілий.
func TestReplacePlayingStartedMeanwhile(t *testing.T) {
	b := newReplaceBench(t)
	old := saveEpisode(t, b.folder, refFrieren, 1, "FanVoxUA", provider.KindSub, 720, "стара")
	release := make(chan struct{})
	b.hls.BlockSegment(3, release)
	before := tree(t, b.dir)
	done := make(chan error, 1)
	go func() {
		_, err := run(context.Background(), fetcherFor(downloadtest.Transport(b.hls.Rewrites())), b.job(ReplaceSubs, 1080), nil)
		done <- err
	}()
	waitSegments(t, b.hls)
	c, err := store.ShareFile(old)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	close(release)
	wantErr(t, <-done, errs.ErrPlaying)
	sameTree(t, "перегляд", tree(t, b.dir), before)
	noStaging(t, b.dir)
}

func TestReplaceCancelKeepsOld(t *testing.T) {
	b := newReplaceBench(t)
	saveEpisode(t, b.folder, refFrieren, 1, "FanVoxUA", provider.KindSub, 720, "стара")
	release := make(chan struct{})
	defer close(release)
	b.hls.BlockSegment(3, release)
	before := tree(t, b.dir)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Progress, 1)
	go func() {
		p, _ := run(ctx, fetcherFor(downloadtest.Transport(b.hls.Rewrites())), b.job(ReplaceSubs, 1080), nil)
		done <- p
	}()
	waitSegments(t, b.hls)
	cancel()
	if p := <-done; p.State != StateCancelled {
		t.Fatalf("стан = %v, %v", p.State, p.Err)
	}
	sameTree(t, "скасування", tree(t, b.dir), before)
	noStaging(t, b.dir)
}

func waitSegments(t *testing.T, hls *downloadtest.HLSServer) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if slices.ContainsFunc(hls.Paths(), func(p string) bool { return strings.Contains(p, "segment") }) {
			return
		}
	}
	t.Fatal("завантаження не почалося")
}

// Кошик недоступний: нова версія збережена, стара лишилася, і про це сказано.
// Повтор команди нічого не качає, а лише дочищає.
func TestReplaceTrashFailureThenFinish(t *testing.T) {
	b := newReplaceBench(t)
	old := saveEpisode(t, b.folder, refFrieren, 1, "FanVoxUA", provider.KindSub, 720, "стара")
	writeBody(t, trashRoot(b.dir), "файл на місці теки кошика")

	p, err := b.run(t, b.job(ReplaceSubs, 1080))
	if err != nil || p.ReplaceErr == nil || p.TrashID != "" || len(p.Replaced) != 0 {
		t.Fatalf("run = %+v, %v", p, err)
	}
	if len(Saved(b.dir, refFrieren)[1]) != 2 {
		t.Fatal("на диску мають бути обидві версії")
	}

	if err := os.Remove(trashRoot(b.dir)); err != nil {
		t.Fatal(err)
	}
	segments := func() int {
		n := 0
		for _, path := range b.hls.Paths() {
			if strings.Contains(path, "segment") {
				n++
			}
		}
		return n
	}
	was := segments()
	p2, err := b.run(t, b.job(ReplaceEpisode, 1080))
	if err != nil || p2.Path != p.Path || !slices.Equal(p2.Replaced, []string{old}) || p2.TrashID == "" {
		t.Fatalf("повтор = %+v, %v", p2, err)
	}
	if segments() != was {
		t.Error("повтор качав сегменти")
	}
}

// Сайт перейменував сезон: назва файла розійшлася б із текою — відмова.
func TestReplaceSeasonMismatch(t *testing.T) {
	b := newReplaceBench(t)
	saveEpisode(t, filepath.Join(b.dir, "Фрірен", "Season 02"), refFrieren, 1, "FanVoxUA", provider.KindSub, 720, "стара")
	before := tree(t, b.dir)
	_, err := b.run(t, b.job(ReplaceSubs, 1080))
	wantErr(t, err, errs.ErrLayoutConflict)
	sameTree(t, "сезон", tree(t, b.dir), before)
}

// Серія у двох розкладках — людина вирішує сама.
func TestReplaceTwoLayouts(t *testing.T) {
	b := newReplaceBench(t)
	saveEpisode(t, b.folder, refFrieren, 1, "FanVoxUA", provider.KindSub, 720, "a")
	saveEpisode(t, filepath.Join(b.dir, "Фрірен Plex", "Season 01"), refFrieren, 1, "FanVoxUA", provider.KindSub, 720, "b")
	_, err := b.run(t, b.job(ReplaceSubs, 1080))
	wantErr(t, err, errs.ErrLayoutConflict)
	wantErr(t, CheckUpgrade(b.dir, refFrieren, 1, ReplaceSubs, 0), errs.ErrLayoutConflict)
}

// Правила вибору старих файлів: чуже не рахується, озвучення не втрачається.
func TestReplaceTargets(t *testing.T) {
	f := func(studio string, kind provider.Kind, h int, known bool) SavedFile {
		return SavedFile{Path: studio + string(kind), Studio: studio, Kind: kind, Height: h, Known: known}
	}
	next := func(studio string, kind provider.Kind, h int) Sidecar {
		return Sidecar{Episode: 1, Studio: studio, Kind: kind, Height: h}
	}
	sub, dub, foreign := f("A", provider.KindSub, 720, true), f("B", provider.KindDub, 720, true), f("", "", 1080, false)
	cases := []struct {
		name  string
		mode  ReplaceMode
		files []SavedFile
		next  Sidecar
		want  int
		err   error
	}{
		{"чужий файл не ціль", ReplaceEpisode, []SavedFile{foreign}, next("A", provider.KindDub, 720), 0, nil},
		{"усі свої", ReplaceEpisode, []SavedFile{sub, dub, foreign}, next("C", provider.KindVoiceover, 720), 2, nil},
		{"лише чужий", ReplaceSubs, []SavedFile{foreign}, next("C", provider.KindDub, 720), 0, errs.ErrSavedFileMissing},
		{"є й озвучення", ReplaceSubs, []SavedFile{sub, dub}, next("C", provider.KindDub, 720), 0, errs.ErrNotNeeded},
		{"новий теж субтитри", ReplaceSubs, []SavedFile{sub}, next("C", provider.KindSub, 1080), 0, errs.ErrReleaseUnavailable},
		{"інший реліз поруч лишається", ReplaceLower, []SavedFile{sub, dub}, next("B", provider.KindDub, 1080), 1, nil},
		{"такого релізу немає", ReplaceLower, []SavedFile{sub}, next("B", provider.KindDub, 1080), 0, errs.ErrSavedFileMissing},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := replaceTargets(c.mode, c.files, c.next)
			if !errors.Is(err, c.err) || (c.err == nil && err != nil) || len(got) != c.want {
				t.Fatalf("= %+v, %v", got, err)
			}
		})
	}
}

func TestParseProbe(t *testing.T) {
	got, err := parseProbe([]byte(`{"streams":[{"height":1080}],"format":{"duration":"1420.5"}}`))
	if err != nil || got != (MediaInfo{Height: 1080, DurationSec: 1420.5}) {
		t.Fatalf("parseProbe = %+v, %v", got, err)
	}
	_, err = parseProbe([]byte(`{"streams":[],"format":{"duration":"3"}}`))
	wantErr(t, err, errs.ErrFileDamaged)
	if got, err := parseProbe([]byte(`{"streams":[{"height":720}],"format":{}}`)); err != nil || got.DurationSec != 0 {
		t.Fatalf("без тривалості = %+v, %v", got, err)
	}
}

// Фільм лягає в «<Назва>/<Назва> [якість]» за будь-якої розкладки, і заміна
// якості лишає один файл на тому самому місці.
func TestFilmIgnoresLayout(t *testing.T) {
	b := newReplaceBench(t)
	ref := provider.TitleRef{Provider: "films", Slug: "307-home", Name: "Сам удома (1990)"}
	for _, step := range []struct {
		layout Layout
		mode   ReplaceMode
		height int
	}{
		{LayoutPlex, ReplaceNone, 480},
		{LayoutAuto, ReplaceEpisode, 720},
		{"", ReplaceLower, 1080},
	} {
		j := as(jobFor(b.dir, ref, 1, step.height, b.hls.URL()), "", provider.KindMulti)
		j.Film, j.Layout, j.Replace = true, step.layout, step.mode
		p, err := b.run(t, j)
		if err != nil || p.State != StateDone || p.ReplaceErr != nil {
			t.Fatalf("%+v: run = %+v, %v", step, p, err)
		}
		want := filepath.Join(b.dir, ref.Name, fmt.Sprintf("%s [%dp].ts", ref.Name, step.height))
		if p.Path != want {
			t.Fatalf("%+v: шлях %q, очікував %q", step, p.Path, want)
		}
		if saved := Saved(b.dir, ref)[1]; len(saved) != 1 || saved[0].Path != want || saved[0].Height != step.height {
			t.Fatalf("%+v: збережене = %+v", step, saved)
		}
	}
}
