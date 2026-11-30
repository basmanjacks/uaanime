package download

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider"
)

func TestParseAutoLayoutAndJobKey(t *testing.T) {
	layout, ok := ParseLayout("auto")
	if !ok || layout != LayoutAuto {
		t.Fatalf("ParseLayout(auto) = %q, %v", layout, ok)
	}
	job := Job{Ref: refFrieren, Episode: 1, Layout: LayoutDefault}
	defaultKey := keyFor(job)
	job.Layout = layout
	if keyFor(job) == defaultKey {
		t.Fatal("auto і default мають однаковий ключ завдання")
	}
}

func TestAutoLayout(t *testing.T) {
	season := filepath.Join("Серіал", "Season 01 [4465]")
	for _, tc := range []struct {
		name    string
		markers []string
		other   []string
		sidecar string
		missing bool
		flag    bool
		want    Layout
	}{
		{name: "порожня тека", want: LayoutPlex},
		{name: "відсутня тека", missing: true, want: LayoutPlex},
		{name: "типовий marker", markers: []string{"Назва"}, want: LayoutDefault},
		{name: "marker сезону", markers: []string{season}, want: LayoutPlex},
		{name: "дві розкладки", markers: []string{"Назва", season}},
		{name: "два типові marker-и", markers: []string{"Назва", "Назва [4465]"}},
		{name: "два marker-и сезонів", markers: []string{season, filepath.Join("Дубль", "Season 01")}},
		{name: "файл із sidecar без marker-а", sidecar: "Назва", want: LayoutDefault},
		{name: "marker і sidecar в одній теці", markers: []string{"Назва"}, sidecar: "Назва", want: LayoutDefault},
		{name: "marker і sidecar в різних розкладках", markers: []string{season}, sidecar: "Назва"},
		{name: "перенесення тек", flag: true},
		{name: "чужі marker-и", other: []string{"Назва", season}, want: LayoutPlex},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.missing {
				dir = filepath.Join(dir, "відсутня")
			}
			for _, folder := range tc.markers {
				mustMarker(t, filepath.Join(dir, folder), refFrieren)
			}
			for _, folder := range tc.other {
				mustMarker(t, filepath.Join(dir, folder), refOther)
			}
			if tc.sidecar != "" {
				writeMedia(t, filepath.Join(dir, tc.sidecar), "серія.ts", 5, sidecarFor(refFrieren, 1, "FanVoxUA", provider.KindDub, 720))
			}
			if tc.flag {
				flag := filepath.Join(dir, ".uaanime", "plex-migration-in-progress")
				if got := MigrationFlagPath(dir); got != flag {
					t.Fatalf("MigrationFlagPath = %q, очікували %q", got, flag)
				}
				writeMedia(t, filepath.Dir(flag), filepath.Base(flag), 5, nil)
			}
			before := snapshotDownloadTree(t, dir)
			got, err := AutoLayout(dir, refFrieren)
			if tc.want == "" {
				if !errors.Is(err, errs.ErrLayoutConflict) {
					t.Errorf("AutoLayout = %q, %v, очікували ErrLayoutConflict", got, err)
				}
			} else if got != tc.want || err != nil {
				t.Errorf("AutoLayout = %q, %v, очікували %q", got, err, tc.want)
			}
			if after := snapshotDownloadTree(t, dir); !maps.Equal(before, after) {
				t.Errorf("AutoLayout змінив дерево: %v → %v", before, after)
			}
		})
	}
}

func snapshotDownloadTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			out[path+string(filepath.Separator)] = ""
		} else {
			out[path] = string(readFile(t, path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type mediaFixture string

func (f mediaFixture) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode:    http.StatusOK,
		Body:          io.NopCloser(strings.NewReader(string(f))),
		ContentLength: int64(len(f)),
	}, nil
}

func TestRunAutoLayout(t *testing.T) {
	const streamURL = "https://media.test/v/720/episode.mp4"
	f := fetcherFor(mediaFixture("відео"))
	meta := TitleMeta{OriginalName: "Frieren", Year: 2023}
	for _, tc := range []struct {
		name   string
		folder string
		layout Layout
		marked bool
	}{
		{name: "новий тайтл", folder: filepath.Join("Фрірен", "Season 02"), layout: LayoutPlex},
		{name: "наявний marker", folder: "Стара назва", layout: LayoutDefault, marked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			folder := filepath.Join(dir, tc.folder)
			if tc.marked {
				mustMarker(t, folder, refSeason2)
			}
			if got := FolderLayout(dir+string(filepath.Separator), folder); got != tc.layout {
				t.Fatalf("FolderLayout = %q, очікували %q", got, tc.layout)
			}
			job := jobFor(dir, refSeason2, 5, 720, streamURL)
			job.Layout = LayoutAuto
			job.Meta = meta
			p, err := run(t.Context(), f, job, nil)
			if err != nil || p.State != StateDone || filepath.Dir(p.Path) != folder {
				t.Fatalf("run = %+v, %v, очікували файл у %q", p, err, folder)
			}
			if m, ok := ReadMarker(folder); !ok || m.Slug != refSeason2.Slug || m.OriginalName != meta.OriginalName || m.Year != meta.Year {
				t.Fatalf("ReadMarker = %+v, %v", m, ok)
			}
			if _, err := run(t.Context(), f, job, nil); !errors.Is(err, errs.ErrAlreadySaved) {
				t.Fatalf("повторне завантаження = %v, очікували ErrAlreadySaved", err)
			}
		})
	}

	t.Run("конфлікт", func(t *testing.T) {
		dir := t.TempDir()
		folders := []string{filepath.Join(dir, "Назва"), filepath.Join(dir, "Серіал", "Season 02")}
		for _, folder := range folders {
			mustMarker(t, folder, refSeason2)
		}
		before := snapshotDownloadTree(t, dir)
		job := jobFor(dir, refSeason2, 5, 720, streamURL)
		job.Layout = LayoutAuto
		job.Meta = meta
		p, err := run(t.Context(), f, job, nil)
		if !errors.Is(err, errs.ErrLayoutConflict) || p.State != StateFailed || p.Path != "" {
			t.Fatalf("run = %+v, %v, очікували відмову до вибору теки", p, err)
		}
		after := snapshotDownloadTree(t, dir)
		delete(after, RefLockPath(dir, refSeason2))
		delete(after, LocksDir(dir)+string(filepath.Separator))
		delete(after, filepath.Dir(LocksDir(dir))+string(filepath.Separator))
		if !maps.Equal(before, after) {
			t.Errorf("завдання з конфліктом змінило дерево: %v → %v", before, after)
		}
	})

	t.Run("серія вже збережена", func(t *testing.T) {
		dir := t.TempDir()
		folder := filepath.Join(dir, "Стара назва")
		mustMarker(t, folder, refSeason2)
		path := writeMedia(t, folder, "серія.ts", 5, sidecarFor(refSeason2, 5, "FanVoxUA", provider.KindDub, 720))
		job := jobFor(dir, refSeason2, 5, 720, streamURL)
		job.Layout = LayoutAuto
		job.Meta = meta
		p, err := run(t.Context(), f, job, nil)
		if !errors.Is(err, errs.ErrAlreadySaved) || p.Path != path {
			t.Fatalf("run = %+v, %v, очікували ErrAlreadySaved для %q", p, err, path)
		}
		if got := MarkerMeta(dir, refSeason2); got != meta {
			t.Fatalf("MarkerMeta = %+v, очікували %+v", got, meta)
		}
	})
}

func TestAmendMarker(t *testing.T) {
	meta := TitleMeta{OriginalName: "Frieren", Year: 2023}
	for _, tc := range []struct {
		name string
		data string
		meta TitleMeta
		want TitleMeta
	}{
		{name: "додає ключі", data: `{"provider":"anitube","slug":"4465-frieren","name":"Фрірен","bot_note":"x"}`, meta: meta, want: meta},
		{name: "заповнює порожні значення", data: `{"provider":"anitube","slug":"4465-frieren","original_name":"","year":0}`, meta: meta, want: meta},
		{name: "зберігає наявне", data: `{"provider":"anitube","slug":"4465-frieren","original_name":"Sousou no Frieren","year":2024}`, meta: meta},
		{name: "зберігає нетипові значення", data: `{"provider":"anitube","slug":"4465-frieren","original_name":null,"year":"2023"}`, meta: meta},
		{name: "нульові метадані", data: `{"provider":"anitube","slug":"4465-frieren"}`},
		{name: "битий marker", data: `{"provider":`, meta: meta},
		{name: "відсутній marker", meta: meta},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folder := t.TempDir()
			path := filepath.Join(folder, markerName)
			stamp := time.Unix(1_600_000_000, 0)
			if tc.data != "" {
				if err := os.WriteFile(path, []byte(tc.data), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, stamp, stamp); err != nil {
					t.Fatal(err)
				}
			}
			if err := AmendMarker(folder, tc.meta); err != nil {
				t.Fatal(err)
			}
			if tc.data == "" {
				if got := entries(t, folder); len(got) != 0 {
					t.Fatalf("у теці з'явились файли: %v", got)
				}
				return
			}
			after := readFile(t, path)
			if tc.want == (TitleMeta{}) {
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(after) != tc.data || !info.ModTime().Equal(stamp) {
					t.Fatalf("marker змінився: %q, mtime %v", after, info.ModTime())
				}
				return
			}
			marker, ok := ReadMarker(folder)
			if !ok || marker.OriginalName != tc.want.OriginalName || marker.Year != tc.want.Year {
				t.Fatalf("ReadMarker = %+v, %v, очікували %+v", marker, ok, tc.want)
			}
			var oldFields, newFields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.data), &oldFields); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(after, &newFields); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"provider", "slug", "name", "bot_note"} {
				if !slices.Equal(oldFields[name], newFields[name]) {
					t.Errorf("значення %s змінилось: %s → %s", name, oldFields[name], newFields[name])
				}
			}
		})
	}
}

func TestMarkerMetaAcrossFolders(t *testing.T) {
	dir := t.TempDir()
	for _, entry := range []struct {
		folder string
		ref    provider.TitleRef
		meta   TitleMeta
	}{
		{"А чужа тека", refOther, TitleMeta{OriginalName: "Other", Year: 2000}},
		{"Назва", refFrieren, TitleMeta{OriginalName: "Frieren"}},
		{filepath.Join("Серіал", "Season 01"), refFrieren, TitleMeta{Year: 2023}},
	} {
		folder := filepath.Join(dir, entry.folder)
		mustMarker(t, folder, entry.ref)
		if err := AmendMarker(folder, entry.meta); err != nil {
			t.Fatal(err)
		}
	}
	want := TitleMeta{OriginalName: "Frieren", Year: 2023}
	if got := MarkerMeta(dir, refFrieren); got != want {
		t.Fatalf("MarkerMeta = %+v, очікували %+v", got, want)
	}
}

func TestReadMarkerWithUnexpectedMetadata(t *testing.T) {
	folder := t.TempDir()
	data := []byte(`{"provider":"anitube","slug":"4465-frieren","original_name":"Frieren","year":"2023"}`)
	if err := os.WriteFile(filepath.Join(folder, markerName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if m, ok := ReadMarker(folder); !ok || m.Provider != refFrieren.Provider || m.Slug != refFrieren.Slug || m.OriginalName != "Frieren" || m.Year != 0 {
		t.Fatalf("ReadMarker = %+v, %v", m, ok)
	}
}
