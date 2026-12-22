package download

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/store"
)

var trashNow = time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

func mediaName(ref provider.TitleRef, ep int, studio string, kind provider.Kind, height int, ext string) string {
	return Filename(Parts{Title: ref.Name, Episode: ep, Studio: studio, Kind: kind, Height: height, Ext: ext})
}

// saveEpisode кладе серію так, як це робить завантажувач: marker, sidecar, файл.
func saveEpisode(t *testing.T, folder string, ref provider.TitleRef, ep int, studio string, kind provider.Kind, height int, body string) string {
	t.Helper()
	mustMarker(t, folder, ref)
	path := writeMedia(t, folder, mediaName(ref, ep, studio, kind, height, "ts"), 0, sidecarFor(ref, ep, studio, kind, height))
	writeBody(t, path, body)
	return path
}

func writeBody(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tree — усі файли папки з їхнім вмістом, крім локів: «нічого не змінилося»
// означає рівно цей набір.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == LocksDir(dir) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		out[rel] = string(readFile(t, path))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Errorf("%s: %s зник або змінився", what, k)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: з'явився %s", what, k)
		}
	}
}

func mustRemove(t *testing.T, dir string, ref provider.TitleRef, first, last int, now time.Time) RemoveResult {
	t.Helper()
	res, err := Remove(dir, ref, first, last, false, now)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	return res
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("помилка = %v, очікував %v", err, target)
	}
}

// Прибране повертається рівно туди ж разом із sidecar-ом; чужий файл тієї ж
// серії в тій самій теці не чіпає ні remove, ні restore.
func TestRemoveAndRestore(t *testing.T) {
	for name, sub := range map[string]string{"default": "Фрірен", "plex": filepath.Join("Фрірен", "Season 01")} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			folder := filepath.Join(dir, sub)
			ours := saveEpisode(t, folder, refFrieren, 1, "FanVoxUA", provider.KindDub, 720, "перша")
			second := saveEpisode(t, folder, refFrieren, 2, "FanVoxUA", provider.KindDub, 720, "друга")
			foreign := filepath.Join(folder, mediaName(refFrieren, 1, "Torrent", provider.KindDub, 1080, "mkv"))
			writeBody(t, foreign, "чуже")
			before := tree(t, dir)

			dry, err := Remove(dir, refFrieren, 1, 2, true, trashNow)
			if err != nil || len(dry.Removed) != 2 || dry.TrashID != "" {
				t.Fatalf("dry-run = %+v, %v", dry, err)
			}
			sameTree(t, "dry-run", tree(t, dir), before)

			res := mustRemove(t, dir, refFrieren, 1, 2, trashNow)
			if len(res.Removed) != 2 || !slices.Equal(res.Kept, []string{foreign}) {
				t.Fatalf("Remove = %+v", res)
			}
			for _, p := range []string{ours, second, sidecarPath(ours), sidecarPath(second)} {
				if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s лишився в теці", p)
				}
			}
			if string(readFile(t, foreign)) != "чуже" {
				t.Fatal("чужий файл змінено")
			}
			// Кошик не видно як збережене.
			if got := Saved(dir, refFrieren); len(got[2]) != 0 || len(got[1]) != 1 {
				t.Fatalf("Saved після remove = %+v", got)
			}
			items := ListTrash(dir)
			if len(items) != 1 || items[0].ID != res.TrashID || items[0].Reason != TrashRemoved || len(items[0].Files) != 2 || items[0].Files[0].Path != ours {
				t.Fatalf("ListTrash = %+v", items)
			}

			inTrash := tree(t, dir)
			if _, err := RestoreTrash(dir, res.TrashID, true); err != nil {
				t.Fatal(err)
			}
			sameTree(t, "restore --dry-run", tree(t, dir), inTrash)
			if _, err := RestoreTrash(dir, res.TrashID, false); err != nil {
				t.Fatalf("RestoreTrash: %v", err)
			}
			sameTree(t, "restore", tree(t, dir), before)
			if _, err := RestoreTrash(dir, res.TrashID, false); !errors.Is(err, errs.ErrTrashMissing) {
				t.Fatalf("повторний restore = %v", err)
			}
		})
	}
}

func TestRemoveNothingOwn(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "Фрірен")
	saveEpisode(t, folder, refFrieren, 1, "FanVoxUA", provider.KindDub, 720, "a")
	writeBody(t, filepath.Join(folder, mediaName(refFrieren, 5, "Torrent", provider.KindDub, 1080, "mkv")), "чуже")
	before := tree(t, dir)
	for _, ep := range []int{5, 9} {
		_, err := Remove(dir, refFrieren, ep, ep, false, trashNow)
		wantErr(t, err, errs.ErrSavedFileMissing)
	}
	sameTree(t, "remove", tree(t, dir), before)
}

// Зниклу теку restore відтворює разом із marker-ом, а зайняту — не чіпає.
func TestRestoreFolderAndConflicts(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "Фрірен")
	path := saveEpisode(t, folder, refFrieren, 1, "FanVoxUA", provider.KindDub, 720, "старе")
	id := mustRemove(t, dir, refFrieren, 1, 1, trashNow).TrashID

	// На місці вже інший файл.
	writeBody(t, path, "нове")
	_, err := RestoreTrash(dir, id, false)
	wantErr(t, err, errs.ErrRestoreConflict)
	if string(readFile(t, path)) != "нове" || len(ListTrash(dir)) != 1 {
		t.Fatal("restore перезаписав файл або спорожнив кошик")
	}

	// Теку зайняв інший тайтл.
	other := provider.TitleRef{Provider: refFrieren.Provider, Slug: "9999-inshyi", Name: "Інший"}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := WriteMarker(folder, Marker{Provider: other.Provider, Slug: other.Slug}); err != nil {
		t.Fatal(err)
	}
	_, err = RestoreTrash(dir, id, false)
	wantErr(t, err, errs.ErrRestoreConflict)

	// Теки немає зовсім.
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreTrash(dir, id, false); err != nil {
		t.Fatal(err)
	}
	if m, ok := ReadMarker(folder); !ok || m.Slug != refFrieren.Slug {
		t.Fatalf("marker = %+v, %v", m, ok)
	}
	if f := Saved(dir, refFrieren)[1]; len(f) != 1 || !f[0].Known || string(readFile(t, path)) != "старе" {
		t.Fatalf("Saved = %+v", f)
	}
}

// Перенос, обірваний між файлами: у кошику лише відео, решта на місці. Запис
// видно, і restore повертає рівно те, що є.
func TestTrashInterruptedMove(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "Фрірен")
	saveEpisode(t, folder, refFrieren, 1, "FanVoxUA", provider.KindDub, 720, "a")
	saveEpisode(t, folder, refFrieren, 2, "FanVoxUA", provider.KindDub, 720, "b")
	before := tree(t, dir)
	id := mustRemove(t, dir, refFrieren, 1, 2, trashNow).TrashID
	op, err := loadTrash(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(op.index.Files); i++ {
		if err := os.Rename(op.slot(i), filepath.Join(dir, op.index.Files[i].Path)); err != nil {
			t.Fatal(err)
		}
	}
	if items := ListTrash(dir); len(items) != 1 || len(items[0].Files) != 1 || items[0].Files[0].Episode != 1 {
		t.Fatalf("ListTrash = %+v", items)
	}
	if _, err := RestoreTrash(dir, id, false); err != nil {
		t.Fatal(err)
	}
	sameTree(t, "restore", tree(t, dir), before)
}

// Не вдався один перенос — повертаються всі.
func TestMoveToTrashRollsBack(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	writeBody(t, a, "a")
	writeBody(t, b, "b")
	busy := filepath.Join(dir, "busy")
	writeBody(t, busy, "зайнято")
	before := tree(t, dir)
	if err := renameAll([]move{{a, filepath.Join(dir, "a2")}, {b, busy}}); err == nil {
		t.Fatal("перенос на зайняте місце вдався")
	}
	sameTree(t, "відкат", tree(t, dir), before)
}

// Індекс лежить у медіатеці, і за ним видаляють назавжди: жодному шляху назовні,
// чужій теці чи зайвому файлу віри немає.
func TestTrashDamagedIndex(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.ts")
	writeBody(t, outside, "поза папкою")
	edit := func(old, new string) func(*testing.T, string) {
		return func(t *testing.T, op string) {
			p := filepath.Join(op, trashIndexName)
			s := string(readFile(t, p))
			if !strings.Contains(s, old) {
				t.Fatalf("в індексі немає %q: %s", old, s)
			}
			writeBody(t, p, strings.Replace(s, old, new, 1))
		}
	}
	cases := map[string]func(*testing.T, string){
		"не JSON":        func(t *testing.T, op string) { writeBody(t, filepath.Join(op, trashIndexName), "{") },
		"немає індексу":  func(t *testing.T, op string) { _ = os.Remove(filepath.Join(op, trashIndexName)) },
		"вихід за теку":  edit(`"path": "Фрірен/`, `"path": "../Фрірен/`),
		"абсолютний":     edit(`"path": "Фрірен/`, `"path": "/Фрірен/`),
		"прихована тека": edit(`"path": "Фрірен/`, `"path": ".uaanime/`),
		"чужий id":       edit(`"id": "2026`, `"id": "2025`),
		"зайвий файл":    func(t *testing.T, op string) { writeBody(t, filepath.Join(op, trashFilesName, "007"), "x") },
		"посилання замість файла": func(t *testing.T, op string) {
			slot := filepath.Join(op, trashFilesName, "000")
			_ = os.Remove(slot)
			if err := os.Symlink(outside, slot); err != nil {
				t.Skip(err)
			}
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			saveEpisode(t, filepath.Join(dir, "Фрірен"), refFrieren, 1, "FanVoxUA", provider.KindDub, 720, "a")
			id := mustRemove(t, dir, refFrieren, 1, 1, trashNow).TrashID
			damage(t, filepath.Join(trashRoot(dir), id))
			before := tree(t, dir)

			if items := ListTrash(dir); len(items) != 1 || !errors.Is(items[0].Err, errs.ErrTrashDamaged) {
				t.Fatalf("ListTrash = %+v", items)
			}
			_, err := RestoreTrash(dir, id, false)
			wantErr(t, err, errs.ErrTrashDamaged)
			_, err = PurgeTrash(dir, PurgeOptions{ID: id})
			wantErr(t, err, errs.ErrTrashDamaged)
			res, err := PurgeTrash(dir, PurgeOptions{})
			if err != nil || len(res.Purged) != 0 || len(res.Skipped) != 1 {
				t.Fatalf("PurgeTrash = %+v, %v", res, err)
			}
			sameTree(t, "пошкоджений запис", tree(t, dir), before)
			if string(readFile(t, outside)) != "поза папкою" {
				t.Fatal("змінено файл поза папкою")
			}
		})
	}
}

func TestTrashBadID(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"", "..", "../..", "20261222T100000Z-abcdef/..", "20261222T100000Z-abcdef"} {
		_, err := RestoreTrash(dir, id, false)
		wantErr(t, err, errs.ErrTrashMissing)
		if id != "" {
			_, err = PurgeTrash(dir, PurgeOptions{ID: id})
			wantErr(t, err, errs.ErrTrashMissing)
		}
	}
}

// Кошик чи теку тайтлу підмінили посиланням: назовні нічого не йде.
func TestTrashSymlinkedDirs(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	saveEpisode(t, filepath.Join(dir, "Фрірен"), refFrieren, 1, "FanVoxUA", provider.KindDub, 720, "a")
	if err := os.MkdirAll(filepath.Join(dir, serviceDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, trashRoot(dir)); err != nil {
		t.Skip(err)
	}
	if _, err := Remove(dir, refFrieren, 1, 1, false, trashNow); err == nil {
		t.Fatal("remove пішов через посилання")
	}
	if got := tree(t, outside); len(got) != 0 {
		t.Fatalf("назовні потрапило %v", got)
	}
	if len(Saved(dir, refFrieren)[1]) != 1 {
		t.Fatal("серія зникла")
	}
}

// Прострочене зникає, свіже лишається; межа розміру діє лише на замінені копії
// і забирає найстаріші.
func TestPurgeExpiredAndLimit(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "Фрірен")
	put := func(ep int, reason TrashReason, age time.Duration) string {
		t.Helper()
		saveEpisode(t, folder, refFrieren, ep, "FanVoxUA", provider.KindDub, 720, strings.Repeat("x", 1000))
		id, err := moveToTrash(dir, refFrieren, reason, []episodeFile{{ep, Saved(dir, refFrieren)[ep][0]}}, trashNow.Add(-age))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	day := 24 * time.Hour
	expired := put(1, TrashRemoved, 8*day)
	oldReplaced := put(2, TrashReplaced, 5*day)
	newReplaced := put(3, TrashReplaced, 1*day)
	kept := put(4, TrashRemoved, 6*day)

	ids := func(items []TrashItem) []string {
		var out []string
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}
	opts := PurgeOptions{Expired: true, ReplacedLimit: 2000, Now: trashNow, DryRun: true}
	before := tree(t, dir)
	res, err := PurgeTrash(dir, opts)
	// Разом із sidecar-ом копія важить понад 1000 байтів, тож дві не вміщаються.
	if want := []string{expired, oldReplaced}; err != nil || !slices.Equal(ids(res.Purged), want) {
		t.Fatalf("dry-run = %v, %v, очікував %v", ids(res.Purged), err, want)
	}
	sameTree(t, "purge --dry-run", tree(t, dir), before)

	opts.DryRun = false
	if res, err = PurgeTrash(dir, opts); err != nil || len(res.Purged) != 2 || len(res.Skipped) != 0 {
		t.Fatalf("purge = %+v, %v", res, err)
	}
	if got, want := ids(ListTrash(dir)), []string{newReplaced, kept}; !slices.Equal(got, want) {
		t.Fatalf("лишилося %v, очікував %v", got, want)
	}
	if _, err := os.Lstat(filepath.Join(trashRoot(dir), expired)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("тека простроченого запису лишилася")
	}

	// Межа 0 — без межі; purge за id; purge всього.
	if res, _ = PurgeTrash(dir, PurgeOptions{Expired: true, Now: trashNow}); len(res.Purged) != 0 {
		t.Fatalf("без межі видалено %v", ids(res.Purged))
	}
	if _, err := PurgeTrash(dir, PurgeOptions{ID: kept}); err != nil {
		t.Fatal(err)
	}
	if res, _ = PurgeTrash(dir, PurgeOptions{}); !slices.Equal(ids(res.Purged), []string{newReplaced}) || len(ListTrash(dir)) != 0 {
		t.Fatalf("purge всього = %v", ids(res.Purged))
	}
}

// Сторонній файл у теці операції не видаляється разом із нею.
func TestPurgeLeavesForeignFiles(t *testing.T) {
	dir := t.TempDir()
	saveEpisode(t, filepath.Join(dir, "Фрірен"), refFrieren, 1, "FanVoxUA", provider.KindDub, 720, "a")
	id := mustRemove(t, dir, refFrieren, 1, 1, trashNow).TrashID
	foreign := filepath.Join(trashRoot(dir), id, trashFilesName, "нотатка.txt")
	writeBody(t, foreign, "моє")
	if _, err := PurgeTrash(dir, PurgeOptions{ID: id}); err != nil {
		t.Fatal(err)
	}
	if string(readFile(t, foreign)) != "моє" {
		t.Fatal("чужий файл видалено")
	}
	if len(ListTrash(dir)) != 0 {
		t.Fatal("запис досі у списку")
	}
}

// Зайнятий тайтл, перегляд і перенесення тек ботом: відмова без змін.
func TestTrashRefusals(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "Фрірен")
	path := saveEpisode(t, folder, refFrieren, 1, "FanVoxUA", provider.KindDub, 720, "a")
	saveEpisode(t, folder, refFrieren, 2, "FanVoxUA", provider.KindDub, 720, "b")
	id := mustRemove(t, dir, refFrieren, 2, 2, trashNow).TrashID
	before := tree(t, dir)

	lock, err := store.Lock(RefLockPath(dir, refFrieren), errs.ErrDownloadBusy)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Remove(dir, refFrieren, 1, 1, false, trashNow)
	wantErr(t, err, errs.ErrDownloadBusy)
	_, err = RestoreTrash(dir, id, false)
	wantErr(t, err, errs.ErrDownloadBusy)
	_, err = PurgeTrash(dir, PurgeOptions{ID: id})
	wantErr(t, err, errs.ErrDownloadBusy)
	_ = lock.Close()

	playing, err := store.ShareFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Remove(dir, refFrieren, 1, 1, false, trashNow)
	wantErr(t, err, errs.ErrPlaying)
	_ = playing.Close()

	flag := MigrationFlagPath(dir)
	writeBody(t, flag, "")
	_, err = Remove(dir, refFrieren, 1, 1, false, trashNow)
	wantErr(t, err, errs.ErrLayoutConflict)
	_, err = RestoreTrash(dir, id, false)
	wantErr(t, err, errs.ErrLayoutConflict)
	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	sameTree(t, "відмови", tree(t, dir), before)
}
