package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/basmanjacks/uaanime/internal/i18n"
)

const (
	infoFrierenSlug     = "5663-frren-scho-provodzhaye-v-ostannyu-put-2-sezon"
	infoFrierenName     = "Фрірен, що проводжає в останню путь (2 сезон)"
	infoFrierenOriginal = "Sousou no Frieren 2nd Season"
)

func runInfoJSON(t *testing.T, id string) map[string]json.RawMessage {
	t.Helper()
	code, out, errOut := runCLI(t, "info", id, "--json")
	mustExit(t, 0, code, out, errOut)
	if errOut != "" {
		t.Fatalf("stderr = %q, очікував порожній рядок", errOut)
	}
	var fields map[string]json.RawMessage
	mustJSON(t, out, &fields)
	return fields
}

func TestInfoJSON(t *testing.T) {
	cliEnv(t)
	fields := runInfoJSON(t, infoFrierenSlug)
	keys := keysOf(fields)
	slices.Sort(keys)
	wantKeys := []string{"episodes_aired", "episodes_total", "genres", "id", "name", "next_season", "original_name", "other_seasons", "poster", "rating", "status", "votes", "year"}
	if !slices.Equal(keys, wantKeys) {
		t.Fatalf("поля JSON = %v, очікував %v", keys, wantKeys)
	}
	for key, want := range map[string]string{
		"id":             `"anitube:` + infoFrierenSlug + `"`,
		"name":           `"` + infoFrierenName + `"`,
		"original_name":  `"` + infoFrierenOriginal + `"`,
		"year":           "2026",
		"status":         `"completed"`,
		"episodes_aired": "10",
		"episodes_total": "10",
		"rating":         "9.4",
		"votes":          "1173",
	} {
		if got := string(fields[key]); got != want {
			t.Errorf("%s = %s, очікував %s", key, got, want)
		}
	}
	var genres []string
	mustJSON(t, string(fields["genres"]), &genres)
	if want := []string{"Драма", "Пригоди", "Фентезі"}; !slices.Equal(genres, want) {
		t.Errorf("genres = %v, очікував %v", genres, want)
	}
	var seasons []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	mustJSON(t, string(fields["other_seasons"]), &seasons)
	wantIDs := []string{"anitube:4640-zaklinannya-frren", fixtureTitleID}
	if len(seasons) != len(wantIDs) {
		t.Fatalf("other_seasons = %+v, очікував %v", seasons, wantIDs)
	}
	for i, want := range wantIDs {
		if seasons[i].ID != want || seasons[i].Name == "" {
			t.Errorf("other_seasons[%d] = %+v, очікував id %q і назву", i, seasons[i], want)
		}
	}
	var poster string
	mustJSON(t, string(fields["poster"]), &poster)
	if !strings.HasPrefix(poster, "https://anitube.in.ua/") {
		t.Errorf("poster = %q, очікував абсолютну адресу AniTube", poster)
	}
}

func TestInfoOtherFixtures(t *testing.T) {
	cliEnv(t)
	for _, tc := range []struct {
		id   string
		want map[string]string
	}{
		{"anitube:9000002-synthetic-ongoing", map[string]string{"status": `"ongoing"`, "episodes_aired": "9", "episodes_total": "0"}},
		{"3733-korolvstvo-2-sezon", map[string]string{"original_name": `"Kingdom 2nd Season"`, "year": "2013"}},
		{"4304-sudzume-zachinyaye-dver", map[string]string{"other_seasons": "[]"}},
		{syntheticTitleID, map[string]string{"genres": "[]", "status": `""`, "poster": `""`}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			fields := runInfoJSON(t, tc.id)
			for key, want := range tc.want {
				if got := string(fields[key]); got != want {
					t.Errorf("%s = %s, очікував %s", key, got, want)
				}
			}
		})
	}
}

func TestInfoNextSeason(t *testing.T) {
	cliEnv(t)
	const id = "3700-ataka-titanv-fnalniy-sezon"
	const nextID = "anitube:3911-ataka-titanv-fnalniy-sezon-sezon-4-chastina-2"
	var next *infoSeason
	mustJSON(t, string(runInfoJSON(t, id)["next_season"]), &next)
	if next == nil || next.ID != nextID || next.Name == "" {
		t.Fatalf("next_season = %+v, очікував %s", next, nextID)
	}
	code, out, errOut := runCLI(t, "info", id)
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, "Далі: "+nextID)

	// Фільм без франшизи: ключ є, значення — null.
	if got := string(runInfoJSON(t, "4304-sudzume-zachinyaye-dver")["next_season"]); got != "null" {
		t.Errorf("next_season = %s, очікував null", got)
	}
}

func TestInfoText(t *testing.T) {
	cliEnv(t)
	code, out, errOut := runCLI(t, "info", infoFrierenSlug)
	mustExit(t, 0, code, out, errOut)
	if errOut != "" {
		t.Errorf("stderr = %q, очікував порожній рядок", errOut)
	}
	for _, want := range []string{infoFrierenName, infoFrierenOriginal, "10 з 10", "Драма, Пригоди, Фентезі", "9.4 (1173)", fixtureTitleID + "\t"} {
		mustContain(t, "stdout", out, want)
	}

	code, out, errOut = runCLI(t, "info", "anitube:9000002-synthetic-ongoing")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, "9 з ?")
}

func TestInfoUsage(t *testing.T) {
	cliEnv(t)
	for _, args := range [][]string{{"info", "bad/../slug", "--json"}, {"info", "--json"}, {"info", infoFrierenSlug, "extra", "--json"}} {
		code, out, errOut := runCLI(t, args...)
		mustExit(t, 2, code, out, errOut)
		if got := jsonErrorOf(t, out, errOut); got.Code != i18n.CodeUsage {
			t.Errorf("%v: помилка %+v, очікував код %q", args, got, i18n.CodeUsage)
		}
	}
	mustContain(t, "довідка", i18n.MsgUsage, "uaanime info <title-id> [--json]")
}

func TestInfoProviderError(t *testing.T) {
	_, ft, _ := journeyEnv(t)
	ft.failHost("anitube.in.ua", fault{status: http.StatusServiceUnavailable})

	code, out, errOut := runCLI(t, "info", infoFrierenSlug, "--json")
	mustExit(t, 1, code, out, errOut)
	got := jsonErrorOf(t, out, errOut)
	if got.Code != i18n.CodeProvider {
		t.Errorf("помилка %+v, очікував код %q", got, i18n.CodeProvider)
	}
	mustJSONErrorDetails(t, got, "site_down", true, 0)
}

func TestInfoStatus(t *testing.T) {
	for _, tc := range []struct {
		name         string
		aired, total int
		want         string
	}{
		{"усі серії вийшли", 10, 10, "completed"},
		{"вийшло більше за заявлене", 11, 10, "completed"},
		{"вийшла частина серій", 9, 10, "ongoing"},
		{"загальна кількість невідома", 9, 0, "ongoing"},
		{"серії ще не вийшли", 0, 10, ""},
		{"немає даних", 0, 0, ""},
		{"некоректна загальна кількість", 9, -1, ""},
		{"некоректна кількість випущених серій", -1, 10, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := infoStatus(tc.aired, tc.total); got != tc.want {
				t.Errorf("infoStatus(%d, %d) = %q, очікував %q", tc.aired, tc.total, got, tc.want)
			}
		})
	}
}
