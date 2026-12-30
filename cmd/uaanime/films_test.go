package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/basmanjacks/uaanime/internal/downloadtest"
	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/player"
	"github.com/basmanjacks/uaanime/internal/playertest"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// Фільми наскрізь: справжні сайти, екстрактори, завантажувач і
// CLI-вивід; підставний лише відеохост.

const (
	filmID   = "kinovezha:307-sam-udoma-1990ff"
	filmName = "Сам удома (1990)"
	seriesID = "kinovezha:3123-garri-potter"
)

// filmsEnv — стенд із окремими папками аніме й фільмів у налаштуваннях.
func filmsEnv(t *testing.T) (anime, films string) {
	t.Helper()
	dataDir, anime, _ := downloadEnv(t, downloadtest.HLSOptions{
		Segments: 3, Host: "calypso.tortuga.tw", Referer: "https://tortuga.tw/",
	})
	films = t.TempDir()
	cfg, err := json.Marshal(map[string]string{"download_dir": anime, "films_dir": films})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	return anime, films
}

// search лишається пошуком аніме; фільми — лише на прохання.
func TestSearchFilms(t *testing.T) {
	cliEnv(t)
	for _, tc := range []struct {
		args     []string
		provider string
	}{
		{[]string{"search", "фрірен", "--json"}, "anitube"},
		{[]string{"search", "Один вдома", "--films", "--json"}, "kinovezha"},
	} {
		code, out, errOut := runCLI(t, tc.args...)
		mustExit(t, 0, code, out, errOut)
		var cards []provider.TitleCard
		mustJSON(t, out, &cards)
		if len(cards) == 0 {
			t.Fatalf("%v: порожня видача", tc.args)
		}
		for _, c := range cards {
			if c.Provider != tc.provider {
				t.Errorf("%v: у видачі %+v", tc.args, c)
			}
		}
	}
}

// Завантажити без номера серії → побачити в списку → відкрити з диска →
// прибрати в кошик → повернути. Папка аніме весь час порожня.
func TestFilmJourney(t *testing.T) {
	anime, films := filmsEnv(t)

	code, out, errOut := runCLI(t, "download", filmID, "--quality", "720", "--json")
	mustExit(t, 0, code, out, errOut)
	var saved downloadResult
	mustJSON(t, out, &saved)
	want := filepath.Join(films, filmName, filmName+" [720p].ts")
	if saved.Path != want || saved.ID != filmID {
		t.Fatalf("збережено %+v, очікував %q", saved, want)
	}

	code, out, errOut = runCLI(t, "downloads", "--films", "--json")
	mustExit(t, 0, code, out, errOut)
	var listing []downloadsTitle
	mustJSON(t, out, &listing)
	if len(listing) != 1 || listing[0].ID != filmID || listing[0].Name != filmName {
		t.Fatalf("downloads --films = %s", out)
	}

	code, out, errOut = runCLI(t, "play", filmID, "--dry-run")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "argv", lastLine(out), saved.Path)
	if strings.Contains(out, "http") || strings.Contains(out, "Серія") {
		t.Fatalf("фільм із диска: %s", out)
	}

	before := filesOf(t, films)
	code, out, errOut = runCLI(t, "remove", filmID, "--json")
	mustExit(t, 0, code, out, errOut)
	var removed removeResult
	mustJSON(t, out, &removed)
	code, out, errOut = runCLI(t, "trash", "list", "--films")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "trash list", out, filmName+"\t"+i18n.TuiFilm)
	code, out, errOut = runCLI(t, "trash", "restore", removed.TrashID, "--films")
	mustExit(t, 0, code, out, errOut)
	if got := filesOf(t, films); !slices.Equal(got, before) {
		t.Fatalf("після restore %v, було %v", got, before)
	}
	if got := filesOf(t, anime); len(got) != 0 {
		t.Fatalf("у папці аніме %v", got)
	}
}

// Підказка після remove веде саме в кошик фільмів.
func TestFilmRemoveHintsFilmsTrash(t *testing.T) {
	filmsEnv(t)
	code, out, errOut := runCLI(t, "download", filmID, "--quality", "480")
	mustExit(t, 0, code, out, errOut)
	code, out, errOut = runCLI(t, "remove", filmID)
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "remove", out, "--films")
}

// Розкладка Plex для аніме фільм не зачіпає, а зайва серія — зрозуміла помилка.
func TestFilmLayoutAndEpisode(t *testing.T) {
	_, films := filmsEnv(t)
	code, out, errOut := runCLI(t, "download", filmID, "--quality", "480", "--layout", "auto", "--json")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, filepath.Join(films, filmName, filmName+" [480p].ts"))

	code, out, errOut = runCLI(t, "download", filmID, "2", "--json")
	mustExit(t, 1, code, out, errOut)
}

// Аніме номер серії все ще вимагає: угадувати його не можна.
func TestAnimeStillNeedsEpisode(t *testing.T) {
	cliEnv(t)
	code, out, errOut := runCLI(t, "download", fixtureTitleID, "--json")
	mustExit(t, 2, code, out, errOut)
}

func TestSeriesIsUnsupported(t *testing.T) {
	cliEnv(t)
	code, out, errOut := runCLI(t, "episodes", seriesID, "--json")
	mustExit(t, 1, code, out, errOut)
	if got := jsonErrorOf(t, out, errOut); got.Code != i18n.CodeSeriesUnsupported {
		t.Fatalf("помилка = %+v", got)
	}
}

// doctor показує всі сайти й обидві папки, папок не створюючи.
func TestDoctorFilms(t *testing.T) {
	_, films := filmsEnv(t)
	code, out, errOut := runCLI(t, "doctor", "--json")
	mustExit(t, 0, code, out, errOut)
	var rep doctorReport
	mustJSON(t, out, &rep)
	if rep.Films.Dir != films || !rep.Films.Writable {
		t.Errorf("films = %+v", rep.Films)
	}
	var ids []string
	for _, p := range rep.Providers {
		ids = append(ids, p.ID)
		if !p.Alive || p.LastOK == nil {
			t.Errorf("%s: %+v", p.ID, p)
		}
	}
	if want := []string{"anitube", "kinovezha", "eneyida", "kinotron", "uaserial"}; !slices.Equal(ids, want) {
		t.Errorf("providers = %v, очікував %v", ids, want)
	}
}

// Зламався відеохост, а потім і весь сайт: той самий фільм грає з іншого, хоч
// відкривали його з kinovezha.
func TestFilmFallsBackToOtherSites(t *testing.T) {
	_, ft, fp := journeyEnv(t, playertest.NewSession(player.EndQuit, []float64{30}, []float64{6170}))
	played := func() string {
		t.Helper()
		code, out, errOut := runCLI(t, "play", filmID, "--dry-run")
		mustExit(t, 0, code, out, errOut)
		return lastLine(out)
	}
	mustContain(t, "усе справне", played(), "tortuga.tw")

	ft.failHost("tortuga.tw", fault{status: http.StatusInternalServerError})
	mustContain(t, "без відеохоста", played(), "ashdi.vip")

	// Назву й рік, за якими фільм шукають деінде, пам'ятає бібліотека.
	code, out, errOut := runCLI(t, "play", filmID)
	mustExit(t, 0, code, out, errOut)
	if len(fp.Starts()) != 1 {
		t.Fatalf("запусків %d", len(fp.Starts()))
	}
	ft.failHost("kinovezha.tv", fault{err: errs.ErrOffline})
	mustContain(t, "без сайту", played(), "ashdi.vip")
	for _, args := range [][]string{
		{"resolve", filmID, "--json"},
		{"episodes", filmID, "--fresh", "--json"},
		{"info", filmID, "--json"},
	} {
		code, out, errOut := runCLI(t, args...)
		mustExit(t, 0, code, out, errOut)
	}
	ft.failHost("ashdi.vip", fault{status: http.StatusNotFound})
	mustContain(t, "без сайту і двох хостів", played(), "hdvbua.pro")
}

// Сайт упав, а фільм уже в бібліотеці: заміна бере відео з іншого сайту. Коли ж
// відеохост замість потоку віддає сторінку, старий файл лишається на місці.
func TestFilmReplaceFromOtherSite(t *testing.T) {
	dataDir, _, _ := downloadEnv(t, downloadtest.HLSOptions{
		Segments: 3, Host: "ashdi.vip", Referer: "https://ashdi.vip/",
	})
	films := t.TempDir()
	cfg, err := json.Marshal(map[string]string{"films_dir": films})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	streams := newTransport()
	ft := newFaultTransport()
	ft.next = streams
	newTransport = func() http.RoundTripper { return ft } // повертає downloadEnv
	ft.failHost("tortuga.tw", fault{status: http.StatusInternalServerError})
	ft.failHost("hdvbua.pro", fault{status: http.StatusInternalServerError})

	code, out, errOut := runCLI(t, "download", filmID, "--quality", "720", "--json")
	mustExit(t, 0, code, out, errOut)
	before := walkDir(t, films)

	ft.next = fixtureTransport() // на адресу потоку приходить HTML
	code, out, errOut = runCLI(t, "download", filmID, "--replace", "--json")
	mustExit(t, 1, code, out, errOut)
	if got := walkDir(t, films); !slices.Equal(got, before) {
		t.Fatalf("після невдалої заміни %v, було %v", got, before)
	}

	ft.next = streams
	ft.failHost("kinovezha.tv", fault{err: errs.ErrOffline})
	code, out, errOut = runCLI(t, "download", filmID, "--replace", "--json")
	mustExit(t, 0, code, out, errOut)
	var got downloadResult
	mustJSON(t, out, &got)
	if got.Height != 1080 || filepath.Ext(got.Path) != ".ts" {
		t.Fatalf("збережено %+v", got)
	}
}

// Один сайт мовчить: решта показана, а людина знає, що список неповний.
func TestSearchFilmsWarnsAboutDeadSite(t *testing.T) {
	_, ft, _ := journeyEnv(t)
	ft.failHost("kinovezha.tv", fault{err: errs.ErrOffline})
	code, out, errOut := runCLI(t, "search", "Сам удома", "--films")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, "kinotron:364-sam-udoma-1990a")
	mustContain(t, "stderr", errOut, i18n.TuiSearchPartial)
	if strings.Contains(out, "uaserial:0-sam-udoma-1-odyn-vdoma4") {
		t.Errorf("той самий фільм двічі:\n%s", out)
	}
}

// Скрипт теж мусить знати, що видача неповна, а stdout лишається списком.
func TestSearchFilmsJSONWarnsAboutDeadSite(t *testing.T) {
	_, ft, _ := journeyEnv(t)
	ft.failHost("kinovezha.tv", fault{err: errs.ErrOffline})
	code, out, errOut := runCLI(t, "search", "щщщщйцу", "--films", "--json")
	mustExit(t, 0, code, out, errOut)
	var cards []provider.TitleCard
	mustJSON(t, out, &cards)
	var warning struct{ Warning struct{ Code string } }
	mustJSON(t, errOut, &warning)
	if len(cards) != 0 || warning.Warning.Code != "partial" {
		t.Fatalf("stdout %q, stderr %q", out, errOut)
	}
}
