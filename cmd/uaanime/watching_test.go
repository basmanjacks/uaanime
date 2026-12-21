package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/library"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/store"
)

// seedLibrary пише бібліотеку в каталог даних тесту.
func seedLibrary(t *testing.T, dir string, lib *library.Library) {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	lib.Version = library.LibraryVersion
	if err := st.SaveLibrary(lib); err != nil {
		t.Fatal(err)
	}
}

func watchedLibrary(t *testing.T) *library.Library {
	t.Helper()
	frieren := fixtureRef(t)
	frieren.Name = fixtureTitleName
	day := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	return &library.Library{
		Titles: []*library.LocalTitle{
			{ID: "f", Name: fixtureTitleName, Sources: []provider.TitleRef{frieren}},
			{ID: "old", Name: "Старе", Sources: []provider.TitleRef{{Provider: "anitube", Slug: "1-stare"}}},
		},
		Entries: []*library.Entry{{TitleID: "f", StudioPin: "FanVoxUA"}, {TitleID: "old"}},
		Progress: []*library.Progress{
			{TitleID: "f", Episode: 1, PositionSec: 1400, DurationSec: 1440, Completed: true, WatchedAt: day},
			{TitleID: "f", Episode: 2, PositionSec: 1400, DurationSec: 1440, Completed: true, WatchedAt: day.Add(time.Hour)},
			{TitleID: "old", Episode: 1, PositionSec: 60, DurationSec: 1440, WatchedAt: day.Add(-time.Hour)},
		},
	}
}

func TestContinueDryRun(t *testing.T) {
	dir := cliEnv(t)
	seedLibrary(t, dir, watchedLibrary(t))
	code, out, errOut := runCLI(t, "continue", "--dry-run")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, fixtureTitleName+" · серія 3")
	mustContain(t, "команда плеєра", lastLine(out), "vlc")
}

func TestContinueNothing(t *testing.T) {
	cliEnv(t)
	code, out, errOut := runCLI(t, "continue", "--dry-run", "--json")
	mustExit(t, 1, code, out, errOut)
	if got := jsonErrorOf(t, out, errOut); got.Code != i18n.CodeNothingToContinue {
		t.Errorf("помилка %+v, очікував код %q", got, i18n.CodeNothingToContinue)
	}
}

func TestStats(t *testing.T) {
	dir := cliEnv(t)
	code, out, errOut := runCLI(t, "stats", "--json")
	mustExit(t, 0, code, out, errOut)
	var empty map[string]json.RawMessage
	mustJSON(t, out, &empty)
	for _, key := range []string{"months", "studios", "top"} {
		if string(empty[key]) != "[]" {
			t.Errorf("порожня бібліотека: %s = %s, очікував []", key, empty[key])
		}
	}

	seedLibrary(t, dir, watchedLibrary(t))
	code, out, errOut = runCLI(t, "stats", "--json")
	mustExit(t, 0, code, out, errOut)
	var rep statsReport
	mustJSON(t, out, &rep)
	if rep.Episodes != 2 || rep.WatchedSec != 2*1440+60 || rep.Titles != 2 || rep.TitlesDone != 0 {
		t.Errorf("звіт %+v", rep)
	}
	if len(rep.Top) != 2 || rep.Top[0].ID != fixtureTitleID || rep.Top[0].Episodes != 2 {
		t.Errorf("топ %+v", rep.Top)
	}
	if len(rep.Studios) != 1 || rep.Studios[0] != (statsStudio{"FanVoxUA", 2}) {
		t.Errorf("студії %+v", rep.Studios)
	}
	code, out, errOut = runCLI(t, "stats")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, "49 хв")
	mustContain(t, "stdout", out, fixtureTitleName)
}

func TestCatalogCommand(t *testing.T) {
	cliEnv(t)
	list := func(args ...string) []map[string]json.RawMessage {
		t.Helper()
		code, out, errOut := runCLI(t, append([]string{"catalog"}, append(args, "--json")...)...)
		mustExit(t, 0, code, out, errOut)
		var cards []map[string]json.RawMessage
		mustJSON(t, out, &cards)
		if len(cards) == 0 {
			t.Fatalf("%v: порожній каталог", args)
		}
		return cards
	}
	fresh := list("fresh")
	keys := keysOf(fresh[0])
	slices.Sort(keys)
	want := []string{"episodes_aired", "episodes_total", "genres", "has_dub", "has_sub", "id", "name", "rating", "studios", "year"}
	if !slices.Equal(keys, want) {
		t.Errorf("поля %v, очікував %v", keys, want)
	}
	dubbed := list("fresh", "--dub")
	if len(dubbed) >= len(fresh) {
		t.Errorf("--dub нічого не відсіяв: %d з %d", len(dubbed), len(fresh))
	}
	for _, c := range dubbed {
		if string(c["has_dub"]) != "true" {
			t.Errorf("--dub пропустив %s", c["name"])
		}
	}
	// Топ сезону озвучення не називає: «невідомо», а не «немає».
	if top := list("top-season"); string(top[0]["has_dub"]) != "null" || string(top[0]["genres"]) != "[]" {
		t.Errorf("картка топу %v", top[0])
	}

	for _, args := range [][]string{{"catalog"}, {"catalog", "усе"}, {"catalog", "top-season", "--dub"}} {
		code, out, errOut := runCLI(t, append(args, "--json")...)
		mustExit(t, 2, code, out, errOut)
		if got := jsonErrorOf(t, out, errOut); got.Code != i18n.CodeUsage {
			t.Errorf("%v: %+v", args, got)
		}
	}
}

func TestCatalogCommandSiteDown(t *testing.T) {
	_, ft, _ := journeyEnv(t)
	ft.failHost("anitube.in.ua", fault{status: http.StatusServiceUnavailable})
	code, out, errOut := runCLI(t, "catalog", "fresh", "--json")
	mustExit(t, 1, code, out, errOut)
	mustJSONErrorDetails(t, jsonErrorOf(t, out, errOut), "site_down", true, 0)
}

func TestSearchNothingIsEmptyList(t *testing.T) {
	cliEnv(t)
	code, out, errOut := runCLI(t, "search", "щщщщйцу", "--json")
	mustExit(t, 0, code, out, errOut)
	if out != "[]\n" {
		t.Errorf("stdout = %q, очікував []", out)
	}
}
