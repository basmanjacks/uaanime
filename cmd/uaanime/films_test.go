package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/basmanjacks/uaanime/internal/downloadtest"
	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// Фільми наскрізь: справжні провайдер kinovezha, екстрактор, завантажувач і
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

// doctor показує обидва сайти й обидві папки, папок не створюючи.
func TestDoctorFilms(t *testing.T) {
	_, films := filmsEnv(t)
	code, out, errOut := runCLI(t, "doctor", "--json")
	mustExit(t, 0, code, out, errOut)
	var rep doctorReport
	mustJSON(t, out, &rep)
	if rep.Films.Dir != films || !rep.Films.Writable {
		t.Errorf("films = %+v", rep.Films)
	}
	if len(rep.Providers) != 2 || rep.Providers[0].ID != "anitube" || rep.Providers[1].ID != "kinovezha" {
		t.Fatalf("providers = %+v", rep.Providers)
	}
	for _, p := range rep.Providers {
		if !p.Alive || p.LastOK == nil {
			t.Errorf("%s: %+v", p.ID, p)
		}
	}
}
