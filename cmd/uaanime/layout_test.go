package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/basmanjacks/uaanime/internal/download"
	"github.com/basmanjacks/uaanime/internal/downloadtest"
	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/library"
	"github.com/basmanjacks/uaanime/internal/store"
)

// Наскрізні сценарії `download --layout plex` на фікстурах: два тайтли-сезони
// «Фрірен» (1 і 2 сезон) мають лягти в одну теку серіалу.

const (
	fixtureSeason2ID = "anitube:5663-frren-scho-provodzhaye-v-ostannyu-put-2-sezon"
	// fixtureShowName — назва серіалу без позначки сезону.
	fixtureShowName = "Фрірен, що проводжає в останню путь"
	fixtureOriginal = "Sousou no Frieren"
	fixtureYear     = 2023
)

type layoutRequestCounter struct {
	http.RoundTripper
	titleURL string
	all      atomic.Int32
	title    atomic.Int32
}

func (c *layoutRequestCounter) RoundTrip(req *http.Request) (*http.Response, error) {
	c.all.Add(1)
	if req.URL.String() == c.titleURL {
		c.title.Add(1)
	}
	return c.RoundTripper.RoundTrip(req)
}

func countLayoutRequests(t *testing.T) *layoutRequestCounter {
	t.Helper()
	saved := newTransport
	counter := &layoutRequestCounter{RoundTripper: saved(), titleURL: fixtureRef(t).URL}
	newTransport = func() http.RoundTripper { return counter }
	t.Cleanup(func() { newTransport = saved })
	return counter
}

func writeFixtureLayoutMarker(t *testing.T, folder, name string) {
	t.Helper()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	ref := fixtureRef(t)
	if err := download.WriteMarker(folder, download.Marker{Provider: ref.Provider, Slug: ref.Slug, Name: name}); err != nil {
		t.Fatal(err)
	}
}

// rePlexFile — «<Серіал> - S01E01 - <Студія> [<Тип>, 720p].ts».
func rePlexFile(season string) *regexp.Regexp {
	return regexp.MustCompile(`^` + regexp.QuoteMeta(fixtureShowName) + ` - S` + season + `E01 - [^/]+ \[[^\]]+, 720p\]\.ts$`)
}

func downloadJSON(t *testing.T, args ...string) downloadResult {
	t.Helper()
	code, out, errOut := runCLI(t, append([]string{"download"}, append(args, "--json")...)...)
	if code != 0 {
		t.Fatalf("download %v = %d\nstdout: %s\nstderr: %s", args, code, out, errOut)
	}
	var res downloadResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("розбір %q: %v", out, err)
	}
	return res
}

func TestDownloadLayoutPlex(t *testing.T) {
	_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})
	show := filepath.Join(dlDir, fixtureShowName)

	s1 := downloadJSON(t, fixtureTitleID, "1", "--quality", "720", "--dir", dlDir, "--layout", "plex")
	season1 := filepath.Join(show, "Season 01")
	if filepath.Dir(s1.Path) != season1 || !rePlexFile("01").MatchString(filepath.Base(s1.Path)) {
		t.Fatalf("шлях = %q, очікував %s/%s - S01E01 - …", s1.Path, season1, fixtureShowName)
	}
	// Sidecar поруч із файлом, marker — у теці сезону, тека серіалу без marker-а.
	if _, err := os.Stat(filepath.Join(season1, "."+filepath.Base(s1.Path)+".json")); err != nil {
		t.Fatalf("sidecar: %v", err)
	}
	if m, ok := download.ReadMarker(season1); !ok || m.Name != fixtureTitleName {
		t.Fatalf("marker теки сезону = %+v, %v", m, ok)
	}
	if _, ok := download.ReadMarker(show); ok {
		t.Fatal("тека серіалу має marker")
	}

	// Повтор — «вже збережено», нічого не качається.
	code, _, errOut := runCLI(t, "download", fixtureTitleID, "1", "--quality", "720", "--dir", dlDir, "--layout=plex", "--json")
	if code != 1 || !strings.Contains(errOut, `"already_saved"`) {
		t.Fatalf("повтор = %d, stderr %s", code, errOut)
	}

	// Другий тайтл — 2 сезон того самого серіалу: та сама тека серіалу.
	s2 := downloadJSON(t, fixtureSeason2ID, "1", "--quality", "720", "--dir", dlDir, "--layout", "plex")
	season2 := filepath.Join(show, "Season 02")
	if filepath.Dir(s2.Path) != season2 || !rePlexFile("02").MatchString(filepath.Base(s2.Path)) {
		t.Fatalf("шлях 2 сезону = %q, очікував у %s", s2.Path, season2)
	}

	// downloads --json бачить обидва тайтли з їхніми теками сезонів.
	code, out, errOut := runCLI(t, "downloads", "--dir", dlDir, "--json")
	if code != 0 {
		t.Fatalf("downloads = %d, stderr %s", code, errOut)
	}
	var listing []downloadsTitle
	if err := json.Unmarshal([]byte(out), &listing); err != nil {
		t.Fatalf("розбір downloads: %v", err)
	}
	want := map[string]struct{ folder, path string }{
		fixtureTitleID:   {season1, s1.Path},
		fixtureSeason2ID: {season2, s2.Path},
	}
	if len(listing) != len(want) {
		t.Fatalf("downloads = %+v", listing)
	}
	for _, title := range listing {
		w, ok := want[title.ID]
		if !ok || len(title.Folders) != 1 || title.Folders[0] != w.folder ||
			len(title.Episodes) != 1 || len(title.Episodes[0].Files) != 1 || title.Episodes[0].Files[0].Path != w.path || !title.Episodes[0].Files[0].Known {
			t.Fatalf("тайтл %s = %+v, очікував теку %s і файл %s", title.ID, title, w.folder, w.path)
		}
	}
	// Нічого зайвого: ані .part, ані теки поза теками сезонів.
	for _, name := range walkDir(t, dlDir) {
		if strings.Contains(name, ".part") {
			t.Fatalf("лишився %s", name)
		}
		if !strings.HasPrefix(name, fixtureShowName+string(filepath.Separator)+"Season 0") && !strings.HasPrefix(name, ".uaanime") {
			t.Fatalf("файл поза теками сезонів: %s", name)
		}
	}
}

func TestDownloadLayoutAutoNew(t *testing.T) {
	dataDir, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})
	requests := countLayoutRequests(t)
	res := downloadJSON(t, fixtureTitleID, "1", "--quality", "720", "--dir", dlDir, "--layout", "auto")
	season := filepath.Join(dlDir, fixtureShowName, "Season 01")
	if filepath.Dir(res.Path) != season || !rePlexFile("01").MatchString(filepath.Base(res.Path)) {
		t.Fatalf("шлях = %q, очікував файл Plex у %q", res.Path, season)
	}
	if m, ok := download.ReadMarker(season); !ok || m.Name != fixtureTitleName || m.OriginalName != fixtureOriginal || m.Year != fixtureYear {
		t.Fatalf("marker нової теки = %+v, %v", m, ok)
	}
	// Один запит для Info та один для джерел серії.
	if got := requests.title.Load(); got != 2 {
		t.Fatalf("запитів сторінки тайтлу = %d, очікував 2", got)
	}

	s, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	lib := &library.Library{}
	ref := fixtureRef(t)
	ref.Name = fixtureTitleName
	lib.EnsureTitle(ref, store.NewID)
	if err := s.SaveLibrary(lib); err != nil {
		t.Fatal(err)
	}
	downloadJSON(t, fixtureTitleID, "2", "--quality", "720", "--dir", dlDir, "--layout", "auto")
	if got := requests.title.Load(); got != 3 {
		t.Fatalf("запитів сторінки після двох завантажень = %d, очікував 3", got)
	}
}

func TestDownloadLayoutAutoExisting(t *testing.T) {
	for _, rel := range []string{"Власна тека", filepath.Join("Власний серіал", "Season 01 [4465]")} {
		t.Run(rel, func(t *testing.T) {
			_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})
			folder := filepath.Join(dlDir, rel)
			const markerName = "Моя назва тайтлу"
			writeFixtureLayoutMarker(t, folder, markerName)
			path := filepath.Join(folder, ".uaanime-title.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			mustJSON(t, string(data), &fields)
			fields["bot_note"] = json.RawMessage(`{"saved":true}`)
			if err := store.WriteAtomic(path, fields); err != nil {
				t.Fatal(err)
			}

			res := downloadJSON(t, fixtureTitleID, "1", "--quality", "720", "--dir", dlDir, "--layout=auto")
			if filepath.Dir(res.Path) != folder {
				t.Fatalf("шлях = %q, очікував файл у %q", res.Path, folder)
			}
			if m, ok := download.ReadMarker(folder); !ok || m.Name != markerName || m.OriginalName != fixtureOriginal || m.Year != fixtureYear {
				t.Fatalf("оновлений marker = %+v, %v", m, ok)
			}
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var updated map[string]json.RawMessage
			mustJSON(t, string(data), &updated)
			var note map[string]bool
			mustJSON(t, string(updated["bot_note"]), &note)
			if !note["saved"] {
				t.Fatalf("bot_note = %s", updated["bot_note"])
			}
		})
	}
}

func TestDownloadLayoutAutoConflict(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, string)
	}{
		{"кілька тек", func(t *testing.T, dir string) {
			writeFixtureLayoutMarker(t, filepath.Join(dir, fixtureTitleName), fixtureTitleName)
			writeFixtureLayoutMarker(t, filepath.Join(dir, fixtureShowName, "Season 01"), fixtureTitleName)
		}},
		{"перенесення", func(t *testing.T, dir string) {
			flag := download.MigrationFlagPath(dir)
			if err := os.MkdirAll(filepath.Dir(flag), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(flag, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := cliEnv(t)
			dir := t.TempDir()
			tc.setup(t, dir)
			requests := countLayoutRequests(t)
			before := walkDir(t, dir)
			beforeData := walkDir(t, dataDir)

			code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--dir", dir, "--layout", "auto", "--json")
			mustExit(t, 1, code, out, errOut)
			if got := jsonErrorOf(t, out, errOut); got.Code != "layout_conflict" {
				t.Errorf("помилка = %+v, очікував layout_conflict", got)
			}
			if got := requests.all.Load(); got != 0 {
				t.Errorf("запитів при конфлікті = %d, очікував 0", got)
			}
			if after := walkDir(t, dir); !slices.Equal(after, before) {
				t.Errorf("дерево завантажень змінилося: %v → %v", before, after)
			}
			if after := walkDir(t, dataDir); !slices.Equal(after, beforeData) {
				t.Errorf("дерево даних змінилося: %v → %v", beforeData, after)
			}
			if _, err := os.Stat(download.LocksDir(dir)); !os.IsNotExist(err) {
				t.Errorf("тека локів після конфлікту: %v", err)
			}
		})
	}
}

// Типова розкладка не змінилася: без прапорця і з --layout default — той
// самий шлях, що й до етапу 5. Plex-файл того самого релізу її не блокує.
func TestDownloadLayoutDefaultUnchanged(t *testing.T) {
	_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})
	reDefault := regexp.MustCompile(`^` + regexp.QuoteMeta(fixtureTitleName) + ` - 01 - [^/]+ \[[^\]]+, 720p\]\.ts$`)

	plex := downloadJSON(t, fixtureTitleID, "1", "--quality", "720", "--dir", dlDir, "--layout", "plex")
	plexMarker, ok := download.ReadMarker(filepath.Dir(plex.Path))
	if !ok || plexMarker.Slug != fixtureRef(t).Slug {
		t.Fatalf("marker Plex до типового завантаження = %+v, %v", plexMarker, ok)
	}
	def := downloadJSON(t, fixtureTitleID, "1", "--quality", "720", "--dir", dlDir)
	folder := filepath.Join(dlDir, fixtureTitleName)
	if filepath.Dir(def.Path) != folder || !reDefault.MatchString(filepath.Base(def.Path)) {
		t.Fatalf("типовий шлях = %q, очікував %s/%s - 01 - …", def.Path, folder, fixtureTitleName)
	}
	if def.Studio != plex.Studio || def.Kind != plex.Kind || def.Height != plex.Height {
		t.Fatalf("реліз різниться: %+v проти %+v", def, plex)
	}
	if m, ok := download.ReadMarker(folder); !ok || m.Name != fixtureTitleName {
		t.Fatalf("marker = %+v, %v", m, ok)
	}

	code, _, errOut := runCLI(t, "download", fixtureTitleID, "1", "--quality", "720", "--dir", dlDir, "--layout", "default")
	if code != 1 {
		t.Fatalf("--layout default повтор = %d, want 1", code)
	}
	mustContain(t, "stderr", errOut, i18n.MsgAlreadySaved)

	if files := download.Saved(dlDir, fixtureRef(t))[1]; len(files) != 2 {
		t.Fatalf("збережено %d файлів, очікував 2", len(files))
	}
}

// Чужа «Season 01» (бібліотека Plex, файли без sidecar-ів) не чіпається:
// uaanime бере «Season 01 [id]». Чужі файли в самій теці серіалу не заважають.
func TestDownloadLayoutPlexForeignSeason(t *testing.T) {
	_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})
	show := filepath.Join(dlDir, fixtureShowName)
	foreign := filepath.Join(show, "Season 01")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(foreign, "Frieren S01E01.mkv"), filepath.Join(show, "poster.jpg")} {
		if err := os.WriteFile(p, []byte("чуже"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res := downloadJSON(t, fixtureTitleID, "1", "--quality", "720", "--dir", dlDir, "--layout", "plex")
	if want := filepath.Join(show, "Season 01 [4465]"); filepath.Dir(res.Path) != want {
		t.Fatalf("тека = %q, очікував %q", filepath.Dir(res.Path), want)
	}
	ents, err := os.ReadDir(foreign)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "Frieren S01E01.mkv" {
		t.Fatalf("у чужу теку записано: %v", ents)
	}
	if data, err := os.ReadFile(filepath.Join(show, "poster.jpg")); err != nil || string(data) != "чуже" {
		t.Fatalf("чужий файл теки серіалу змінено: %q, %v", data, err)
	}
	if _, ok := download.ReadMarker(show); ok {
		t.Fatal("тека серіалу отримала marker")
	}
}

// Невідома розкладка — помилка вжитку ще до мережі.
func TestDownloadLayoutUsage(t *testing.T) {
	cliEnv(t)
	for _, args := range [][]string{
		{"download", fixtureTitleID, "1", "--layout", "kodi", "--json"},
		{"download", fixtureTitleID, "1", "--layout", "--json"},
		{"download", fixtureTitleID, "1", "--layout=", "--json"},
	} {
		code, out, errOut := runCLI(t, args...)
		if code != 2 || out != "" || !strings.Contains(errOut, `"usage"`) {
			t.Fatalf("%v = %d\nstdout: %s\nstderr: %s", args, code, out, errOut)
		}
	}
	mustContain(t, "usage", i18n.MsgUsage, "--layout plex|auto")
}

// Збережене в plex-розкладці грає з диска так само, як і в типовій.
func TestPlayDryRunUsesPlexFile(t *testing.T) {
	dataDir, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})
	cfg := []byte(`{"download_dir":` + strconv.Quote(dlDir) + `}`)
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), cfg, 0o600); err != nil {
		t.Fatalf("config.json: %v", err)
	}
	res := downloadJSON(t, fixtureTitleID, "1", "--quality", "1080", "--layout", "plex")
	if !strings.Contains(res.Path, string(filepath.Separator)+"Season 01"+string(filepath.Separator)) {
		t.Fatalf("шлях = %q", res.Path)
	}
	code, out, errOut := runCLI(t, "play", fixtureTitleID, "1", "--dry-run")
	if code != 0 {
		t.Fatalf("play --dry-run = %d\nstderr: %s", code, errOut)
	}
	argv := lastLine(out)
	mustContain(t, "argv", argv, res.Path)
	if strings.Contains(argv, "http://") || strings.Contains(argv, "https://") {
		t.Fatalf("argv тягне з мережі: %s", argv)
	}
}
