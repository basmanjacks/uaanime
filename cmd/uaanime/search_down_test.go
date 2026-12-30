package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/basmanjacks/uaanime/internal/i18n"
)

// staleSearch — відповідь сайту 2026-12-30: збережена порожня видача на будь-який запит.
// Шлях абсолютний, бо тестове середовище змінює робочий каталог.
var staleSearch = func() fault {
	path, err := filepath.Abs("../../internal/provider/anitube/testdata/search-grid-stale.html")
	if err != nil {
		panic(err)
	}
	return fault{file: path}
}()

// Непрацюючий пошук — помилка з причиною, а справжня відсутність — далі [] і код 0.
func TestSearchDownIsNotEmptyResult(t *testing.T) {
	_, ft, _ := journeyEnv(t)
	code, out, errOut := runCLI(t, "search", "щщщщйцу", "--json")
	mustExit(t, 0, code, out, errOut)
	if strings.TrimSpace(out) != "[]" || errOut != "" {
		t.Fatalf("справжня порожня видача: stdout %q, stderr %q", out, errOut)
	}

	ft.failHost("anitube.in.ua", staleSearch)
	code, out, errOut = runCLI(t, "search", "Наруто", "--json")
	mustExit(t, 1, code, out, errOut)
	var got jsonError
	mustJSON(t, errOut, &got)
	want := jsonErrorBody{Code: i18n.CodeProvider, Message: i18n.MsgSearchDown, Reason: "search_down", Retryable: true}
	if out != "" || got.Error != want {
		t.Fatalf("stdout %q, помилка %+v, очікував %+v", out, got.Error, want)
	}

	// Фільми від аніме-сайту не залежать.
	code, out, errOut = runCLI(t, "search", "Сам удома", "--films", "--json")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, "sam-udoma")
}

// doctor не називає справним сайт, пошук якого не працює, і не оновлює last_ok.
func TestDoctorReportsSearchDown(t *testing.T) {
	_, ft, _ := journeyEnv(t)
	ft.failHost("anitube.in.ua", staleSearch)
	code, out, errOut := runCLI(t, "doctor", "--json")
	mustExit(t, 0, code, out, errOut)
	var rep doctorReport
	mustJSON(t, out, &rep)
	for _, p := range rep.Providers {
		if p.ID != "anitube" {
			if !p.Alive || p.Reason != "" {
				t.Errorf("%s: %+v", p.ID, p)
			}
			continue
		}
		if p.Alive || p.Reason != "search_down" || p.Message != i18n.MsgSearchDown || p.LastOK != nil {
			t.Errorf("anitube: %+v", p)
		}
	}
	code, out, errOut = runCLI(t, "doctor")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, "AniTube: сайт відповідає, але пошук не працює")
}
