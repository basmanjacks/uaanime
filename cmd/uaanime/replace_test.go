package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/basmanjacks/uaanime/internal/download"
	"github.com/basmanjacks/uaanime/internal/downloadtest"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/store"
)

// saveOld кладе на диск серію, ніби її колись завантажив uaanime.
func saveOld(t *testing.T, dir string, ep int, studio string, kind provider.Kind, height int) string {
	t.Helper()
	ref := fixtureRef(t)
	folder := filepath.Join(dir, download.FolderName(fixtureTitleName))
	writeFixtureLayoutMarker(t, folder, fixtureTitleName)
	path := download.Path(dir, folder, download.Parts{Title: fixtureTitleName, Episode: ep, Studio: studio, Kind: kind, Height: height, Ext: "ts"})
	if err := os.WriteFile(path, []byte("стара"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := download.WriteSidecar(path, download.Sidecar{Provider: ref.Provider, Slug: ref.Slug, Name: fixtureTitleName, Episode: ep, Studio: studio, Kind: kind, Height: height}); err != nil {
		t.Fatal(err)
	}
	return path
}

type replacedOut struct {
	downloadResult
	Replaced     []string         `json:"replaced"`
	TrashID      string           `json:"trash_id"`
	ReplaceError *json.RawMessage `json:"replace_error"`
}

// filesOf — дерево без локів: їх лишає будь-яка команда з --dir.
func filesOf(t *testing.T, dir string) []string {
	t.Helper()
	return slices.DeleteFunc(walkDir(t, dir), func(p string) bool { return strings.HasSuffix(p, ".lock") })
}

// Субтитри → озвучення → назад із кошика: повний шлях однієї серії.
func TestUpgradeVoicedAndRestore(t *testing.T) {
	_, dl, _ := downloadEnv(t, downloadtest.HLSOptions{})
	old := saveOld(t, dl, 1, "Glass Moon", provider.KindSub, 720)
	before := filesOf(t, dl)

	code, out, errOut := runCLI(t, "upgrade", fixtureTitleID, "1", "--kind", "voiced", "--dir", dl, "--dry-run", "--json")
	mustExit(t, 0, code, out, errOut)
	var plan upgradePreview
	mustJSON(t, out, &plan)
	if plan.Kind == provider.KindSub || plan.Height != 1080 || !slices.Equal(plan.Replaces, []string{old}) {
		t.Fatalf("dry-run = %+v", plan)
	}
	if got := filesOf(t, dl); !slices.Equal(got, before) {
		t.Fatalf("dry-run щось змінив: %v", got)
	}

	code, out, errOut = runCLI(t, "upgrade", fixtureTitleID, "1", "--kind", "voiced", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	var res replacedOut
	mustJSON(t, out, &res)
	if res.Kind != plan.Kind || res.Studio != plan.Studio || res.TrashID == "" || !slices.Equal(res.Replaced, []string{old}) || res.ReplaceError != nil {
		t.Fatalf("upgrade = %s", out)
	}
	if f := savedFile(t, dl, 1); f.Path != res.Path || f.Height != 1080 {
		t.Fatalf("на диску %+v", f)
	}

	// Повтор: озвучення вже є.
	code, out, errOut = runCLI(t, "upgrade", fixtureTitleID, "1", "--kind", "voiced", "--dir", dl, "--json")
	mustExit(t, 1, code, out, errOut)
	mustContain(t, "stderr", errOut, `"not_needed"`)

	code, out, errOut = runCLI(t, "trash", "list", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	var items []trashItem
	mustJSON(t, out, &items)
	if len(items) != 1 || items[0].TrashID != res.TrashID || items[0].Reason != "replaced" || items[0].ID != fixtureTitleID || items[0].Files[0].Path != old || items[0].Expires == "" {
		t.Fatalf("trash list = %s", out)
	}
	code, out, errOut = runCLI(t, "trash", "list", "--dir", dl)
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, res.TrashID)

	code, out, errOut = runCLI(t, "trash", "restore", res.TrashID, "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	if b, err := os.ReadFile(old); err != nil || string(b) != "стара" {
		t.Fatalf("стара версія: %q, %v", b, err)
	}
}

// 720p → 1080p тієї самої студії; серії, яким нічого кращого немає, пакет не
// псують. Чужий файл серії 3 лишається на місці.
func TestUpgradeQualityBatch(t *testing.T) {
	_, dl, _ := downloadEnv(t, downloadtest.HLSOptions{})
	// Реліз, який віддає стенд, беремо з dry-run: важить збіг, а не назва.
	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--dry-run", "--json")
	mustExit(t, 0, code, out, errOut)
	var pick dryRunResult
	mustJSON(t, out, &pick)
	first := saveOld(t, dl, 1, pick.Studio, pick.Kind, 720)
	good := saveOld(t, dl, 2, pick.Studio, pick.Kind, 1080)
	foreign := filepath.Join(filepath.Dir(first), "Фрірен - 03 [Озвучення, 720p].mkv")
	if err := os.WriteFile(foreign, []byte("чуже"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut = runCLI(t, "upgrade", fixtureTitleID, "--quality", "1080", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	lines := jsonLines(t, out)
	if len(lines) != 1 {
		t.Fatalf("рядків %d: %s", len(lines), out)
	}
	var res replacedOut
	mustJSON(t, lines[0], &res)
	if res.Episode != 1 || !provider.SameStudio(res.Studio, pick.Studio) || res.Kind != pick.Kind || !slices.Equal(res.Replaced, []string{first}) {
		t.Fatalf("upgrade = %s", out)
	}
	if savedFile(t, dl, 1).Height != 1080 || savedFile(t, dl, 2).Path != good {
		t.Fatal("на диску не ті версії")
	}
	if b, _ := os.ReadFile(foreign); string(b) != "чуже" {
		t.Fatal("чужий файл змінено")
	}

	// Діапазон із непотрібними й відсутніми серіями: рядок на кожну, код 0.
	code, out, errOut = runCLI(t, "upgrade", fixtureTitleID, "1-3", "--quality", "1080", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	lines = jsonLines(t, out)
	if len(lines) != 3 {
		t.Fatalf("рядків %d: %s", len(lines), out)
	}
	for i, want := range []string{"not_needed", "not_needed", "saved_file_missing"} {
		if got := mustFailureLine(t, lines[i], i+1); got.Code != want {
			t.Errorf("серія %d: code = %q, очікував %q", i+1, got.Code, want)
		}
	}
	// Підходящих немає зовсім: порожній вивід і успіх.
	code, out, errOut = runCLI(t, "upgrade", fixtureTitleID, "--quality", "1080", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	if out != "" {
		t.Fatalf("stdout = %q", out)
	}
}

// Серію дивляться: окрема серія — код 1 і reason "playing", файл на місці.
func TestUpgradePlaying(t *testing.T) {
	_, dl, hls := downloadEnv(t, downloadtest.HLSOptions{})
	old := saveOld(t, dl, 1, "Glass Moon", provider.KindSub, 720)
	held, err := store.ShareFile(old)
	if err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI(t, "upgrade", fixtureTitleID, "1", "--kind", "voiced", "--dir", dl, "--json")
	mustExit(t, 1, code, out, errOut)
	mustJSONErrorDetails(t, jsonErrorOf(t, out, errOut), "playing", true, 0)
	if hls.RequestCount() != 0 {
		t.Error("відмова мала бути без мережі")
	}
	_ = held.Close()
	code, out, errOut = runCLI(t, "upgrade", fixtureTitleID, "1", "--kind", "voiced", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
}

func TestDownloadReplace(t *testing.T) {
	_, dl, _ := downloadEnv(t, downloadtest.HLSOptions{})
	old := saveOld(t, dl, 1, "Glass Moon", provider.KindSub, 1080)

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--replace", "--quality", "720", "--dir", dl, "--dry-run", "--json")
	mustExit(t, 0, code, out, errOut)
	var plan dryRunResult
	mustJSON(t, out, &plan)
	if plan.Replaces == nil || !slices.Equal(*plan.Replaces, []string{old}) {
		t.Fatalf("dry-run = %s", out)
	}

	code, out, errOut = runCLI(t, "download", fixtureTitleID, "1", "--replace", "--quality", "720", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	var res replacedOut
	mustJSON(t, out, &res)
	if !slices.Equal(res.Replaced, []string{old}) || res.TrashID == "" || savedFile(t, dl, 1).Height != 720 {
		t.Fatalf("download --replace = %s", out)
	}
	// Озвучення субтитрами не замінюється навіть на пряму вимогу.
	code, out, errOut = runCLI(t, "download", fixtureTitleID, "1", "--replace", "--kind", "sub", "--dir", dl, "--json")
	mustExit(t, 1, code, out, errOut)
	mustContain(t, "stderr", errOut, `"voice_loss"`)

	// Серії ще немає: --replace просто завантажує, ключі заміни порожні.
	code, out, errOut = runCLI(t, "download", fixtureTitleID, "2", "--replace", "--quality", "480", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, `"replaced": []`)
}

// Без --replace відповідь download рівно та, на яку розраховує бот v0.7.7.
func TestDownloadKeysUnchanged(t *testing.T) {
	_, dl, _ := downloadEnv(t, downloadtest.HLSOptions{})
	saveOld(t, dl, 1, "Glass Moon", provider.KindSub, 720)
	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--quality", "480", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	var keys map[string]json.RawMessage
	mustJSON(t, out, &keys)
	got := keysOf(keys)
	slices.Sort(got)
	if want := []string{"bytes", "episode", "height", "id", "kind", "path", "seconds", "studio"}; !slices.Equal(got, want) {
		t.Fatalf("ключі %v, очікував %v", got, want)
	}
	if n := len(download.Saved(dl, fixtureRef(t))[1]); n != 2 {
		t.Fatalf("файлів серії %d, очікував 2", n)
	}
	code, out, errOut = runCLI(t, "download", fixtureTitleID, "1", "--dry-run", "--json")
	mustExit(t, 0, code, out, errOut)
	if strings.Contains(out, "replaces") {
		t.Fatalf("dry-run без --replace: %s", out)
	}
}

func TestRemoveAndPurgeCLI(t *testing.T) {
	_, dl, _ := downloadEnv(t, downloadtest.HLSOptions{})
	saveOld(t, dl, 1, "Glass Moon", provider.KindSub, 720)
	saveOld(t, dl, 2, "Glass Moon", provider.KindSub, 720)
	before := filesOf(t, dl)

	code, out, errOut := runCLI(t, "remove", fixtureTitleID, "1-2", "--dry-run", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	if got := filesOf(t, dl); !slices.Equal(got, before) {
		t.Fatalf("dry-run змінив %v", got)
	}
	code, out, errOut = runCLI(t, "remove", fixtureTitleID, "1-2", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	var res removeResult
	mustJSON(t, out, &res)
	if len(res.Removed) != 2 || res.TrashID == "" || res.Kept == nil {
		t.Fatalf("remove = %s", out)
	}
	code, out, errOut = runCLI(t, "remove", fixtureTitleID, "1", "--dir", dl, "--json")
	mustExit(t, 1, code, out, errOut)
	mustContain(t, "stderr", errOut, `"saved_file_missing"`)

	// Свіже --expired не чіпає; за id — видаляє назавжди.
	code, out, errOut = runCLI(t, "trash", "purge", "--expired", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	mustContain(t, "stdout", out, `"purged": []`)
	code, out, errOut = runCLI(t, "trash", "purge", res.TrashID, "--dir", dl)
	mustExit(t, 0, code, out, errOut)
	code, out, errOut = runCLI(t, "trash", "restore", res.TrashID, "--dir", dl, "--json")
	mustExit(t, 1, code, out, errOut)
	mustContain(t, "stderr", errOut, `"trash_missing"`)
	code, out, errOut = runCLI(t, "trash", "list", "--dir", dl, "--json")
	mustExit(t, 0, code, out, errOut)
	if strings.TrimSpace(out) != "[]" {
		t.Fatalf("порожній кошик = %q", out)
	}
}

// Незрозумілий прапорець команда, що рухає файли, не ігнорує: проігнорований
// --dry-run чи --expired став би справжнім видаленням.
func TestDestructiveCommandsUsage(t *testing.T) {
	_, dl, _ := downloadEnv(t, downloadtest.HLSOptions{})
	saveOld(t, dl, 1, "Glass Moon", provider.KindSub, 720)
	before := filesOf(t, dl)
	for _, args := range [][]string{
		{"upgrade", fixtureTitleID},
		{"upgrade", fixtureTitleID, "--kind", "sub"},
		{"upgrade", fixtureTitleID, "--quality", "1080", "--studio", "X"},
		{"upgrade", fixtureTitleID, "--kind", "voiced", "--layout", "plex"},
		{"upgrade", fixtureTitleID, "--kind", "voiced", "--replace"},
		{"remove", fixtureTitleID},
		{"remove", fixtureTitleID, "1", "--dryrun"},
		{"remove", fixtureTitleID, "1", "--quality", "720"},
		{"trash"}, {"trash", "empty"}, {"trash", "restore"},
		{"trash", "list", "--expired"},
		{"trash", "purge", "--expire"},
		{"trash", "purge", "--replaced-limit", "5"},
		{"trash", "purge", "--expired", "--replaced-limit", "-1"},
		{"trash", "purge", "20261222T100000Z-abcdef", "--expired"},
	} {
		code, out, errOut := runCLI(t, append(args, "--dir", dl, "--json")...)
		if code != 2 || !strings.Contains(errOut, `"usage"`) {
			t.Errorf("%v = %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	if got := filesOf(t, dl); !slices.Equal(got, before) {
		t.Fatalf("змінено файли: %v", got)
	}
}
