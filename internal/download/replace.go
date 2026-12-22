package download

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// ReplaceMode — що завантаження робить зі старими файлами цієї серії.
type ReplaceMode int

const (
	// ReplaceNone — нічого: новий файл лягає поруч (звичайне завантаження).
	ReplaceNone ReplaceMode = iota
	// ReplaceEpisode — `download --replace`: у кошик ідуть усі свої файли серії.
	ReplaceEpisode
	// ReplaceSubs — `upgrade --kind voiced`: лише коли серія є тільки в субтитрах.
	ReplaceSubs
	// ReplaceLower — `upgrade --quality`: нижчі файли того самого релізу.
	ReplaceLower
)

const (
	stagingDirName = "staging"
	// Допуск різниці тривалості старого й нового файла — як у бота домашнього
	// сервера: озвучка буває з іншою заставкою, а той самий реліз — ні.
	releaseDrift = 0.05
	qualityDrift = 0.02
)

func stagingDir(dir string) string { return filepath.Join(dir, serviceDirName, stagingDirName) }

// voiceRank — скільки озвучення в релізі ми можемо обіцяти. Multi й невідомий
// тип — посередині: там може бути озвучення, і субтитрами їх не замінюють, а
// підтвердженого озвучення вони самі не замінюють.
func voiceRank(k provider.Kind) int {
	switch k {
	case provider.KindDub, provider.KindVoiceover:
		return 2
	case provider.KindSub:
		return 0
	}
	return 1
}

// replaceTargets — які файли серії поступляться місцем новому next. Єдине
// місце, де живуть правила заміни; викликається до першого байта і ще раз
// перед самою підміною, бо за час завантаження диск міг змінитися.
func replaceTargets(mode ReplaceMode, files []SavedFile, next Sidecar) ([]SavedFile, error) {
	own := ownFiles(files)
	var old []SavedFile
	switch mode {
	case ReplaceNone:
		return nil, nil
	case ReplaceEpisode:
		for _, f := range own {
			if !savedAs(f, next) {
				old = append(old, f)
			}
		}
	case ReplaceSubs:
		if len(own) == 0 {
			return nil, fmt.Errorf("серії %d немає на диску: %w", next.Episode, errs.ErrSavedFileMissing)
		}
		if !onlySubs(own) {
			return nil, fmt.Errorf("серія %d: %w", next.Episode, errs.ErrNotNeeded)
		}
		if voiceRank(next.Kind) != 2 {
			return nil, fmt.Errorf("серія %d: %w", next.Episode, errs.ErrReleaseUnavailable)
		}
		old = own
	case ReplaceLower:
		for _, f := range own {
			if !provider.SameRelease(provider.Release{Studio: f.Studio, Kind: f.Kind}, provider.Release{Studio: next.Studio, Kind: next.Kind}) {
				continue
			}
			// Невідома висота (0) не доводить, що файл гірший: не чіпаємо.
			if f.Height <= 0 || next.Height <= f.Height {
				return nil, fmt.Errorf("серія %d: %dp проти %dp: %w", next.Episode, next.Height, f.Height, errs.ErrNoBetterQuality)
			}
			old = append(old, f)
		}
		if len(old) == 0 {
			return nil, fmt.Errorf("серії %d у цьому релізі немає на диску: %w", next.Episode, errs.ErrSavedFileMissing)
		}
	}
	for _, f := range old {
		if voiceRank(next.Kind) < voiceRank(f.Kind) {
			return nil, fmt.Errorf("серія %d: %s замість %s: %w", next.Episode, next.Kind, f.Kind, errs.ErrVoiceLoss)
		}
	}
	return old, nil
}

func savedAs(f SavedFile, s Sidecar) bool {
	return f.Known && provider.SameStudio(f.Studio, s.Studio) && f.Kind == s.Kind && f.Height == s.Height
}

func onlySubs(own []SavedFile) bool {
	for _, f := range own {
		if f.Kind != provider.KindSub {
			return false
		}
	}
	return true
}

// UpgradeBase — файл серії, якість якого підвищує `upgrade --quality`: спершу
// озвучення, потім висота. Його реліз і береться в новій якості.
func UpgradeBase(files []SavedFile) (SavedFile, bool) {
	var best SavedFile
	found := false
	for _, f := range ownFiles(files) {
		r, b := voiceRank(f.Kind), voiceRank(best.Kind)
		if !found || r > b || (r == b && f.Height > best.Height) {
			best, found = f, true
		}
	}
	return best, found
}

// CheckUpgrade — чи є що замінювати в серії, лише за диском і без мережі.
// height — ціль для ReplaceLower. nil — варто йти на сайт.
func CheckUpgrade(dir string, ref provider.TitleRef, ep int, mode ReplaceMode, height int) error {
	files := Saved(dir, ref)[ep]
	switch mode {
	case ReplaceSubs:
		if _, err := replaceTargets(mode, files, Sidecar{Episode: ep, Kind: provider.KindDub}); err != nil {
			return err
		}
	case ReplaceLower:
		base, ok := UpgradeBase(files)
		if !ok {
			return fmt.Errorf("серії %d немає на диску: %w", ep, errs.ErrSavedFileMissing)
		}
		if height > 0 && base.Height >= height {
			return fmt.Errorf("серія %d уже в %dp: %w", ep, base.Height, errs.ErrNotNeeded)
		}
		if _, err := replaceTargets(mode, files, Sidecar{Episode: ep, Studio: base.Studio, Kind: base.Kind, Height: height}); err != nil {
			return err
		}
	}
	return CheckReplace(dir, ref, ep)
}

// CheckReplace — чи можна зараз міняти файли серії: теки не переносять,
// розкладка однозначна і серію ніхто не дивиться.
func CheckReplace(dir string, ref provider.TitleRef, ep int) error {
	if _, err := replaceLayout(dir, ref, ep); err != nil {
		return err
	}
	release, err := claimFiles(ownFiles(Saved(dir, ref)[ep]))
	if err != nil {
		return err
	}
	release()
	return nil
}

// ReplaceTargets — шляхи файлів, які пішли б у кошик, якби серію зберегли як
// next (для --dry-run).
func ReplaceTargets(dir string, ref provider.TitleRef, mode ReplaceMode, next Sidecar) ([]string, error) {
	old, err := replaceTargets(mode, Saved(dir, ref)[next.Episode], next)
	if err != nil {
		return nil, err
	}
	return paths(old), nil
}

func paths(files []SavedFile) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

// replaceLayout — розкладка нового файла: та, у якій лежать старі файли серії.
// Їх немає — розкладка тайтлу на диску, а для нового тайтлу — типова, як без
// заміни. Файли серії в обох розкладках — конфлікт: котру теку вважати
// правильною, вирішує людина.
func replaceLayout(dir string, ref provider.TitleRef, ep int) (Layout, error) {
	if err := migrationIdle(dir); err != nil {
		return "", err
	}
	title := Index(dir)[RefKey(ref)]
	var layout Layout
	for _, f := range ownFiles(title.Files[ep]) {
		if layout != "" && layout != f.Layout {
			return "", fmt.Errorf("серія %d у двох розкладках: %w", ep, errs.ErrLayoutConflict)
		}
		layout = f.Layout
	}
	if layout != "" {
		return layout, nil
	}
	if len(title.Files) == 0 && len(foldersByMarker(dir, ref)) == 0 && len(seasonFoldersByMarker(dir, ref)) == 0 {
		return LayoutDefault, nil
	}
	return AutoLayout(dir, ref)
}

// folderSeason — номер із «Season NN» (зокрема «Season NN [id]»); 0 — не тека сезону.
func folderSeason(folder string) int {
	name := filepath.Base(folder)
	if !isSeasonFolder(name) {
		return 0
	}
	digits, _, _ := strings.Cut(strings.TrimPrefix(name, "Season "), " ")
	n, _ := strconv.Atoi(digits)
	return n
}

// replacement — усе, що download уже з'ясував до першого байта.
type replacement struct {
	plan   *Plan
	q      Quality
	folder string
	final  string
	sc     Sidecar
	layout Layout
	season int
}

// replace завантажує нову версію в службову теку, перевіряє, публікує і лише
// тоді прибирає старі файли в кошик. Збій у будь-якій точці лишає на диску
// хоча б одну цілу версію. Викликач тримає ref-лок.
func replace(ctx context.Context, f *httpx.Fetcher, j Job, r replacement, p *Progress, report func(Progress), watch *stallWatch) error {
	if r.season > 0 {
		// Теку сезону дає marker, а номер у назві файла — назва тайтлу. Сайт
		// перейменував сезон — і «S01E05» ліг би в «Season 02» замість доброго.
		if n := folderSeason(r.folder); n != r.season {
			return fmt.Errorf("сезон %d у теці %s: %w", r.season, filepath.Base(r.folder), errs.ErrLayoutConflict)
		}
	}
	if j.Ref.Name == "" {
		j.Ref.Name = r.sc.Name // назва йде в індекс кошика
	}
	files := Saved(j.Dir, j.Ref)[j.Episode]
	old, err := replaceTargets(j.Replace, files, r.sc)
	if err != nil {
		return err
	}
	release, err := claimFiles(ownFiles(files))
	if err != nil {
		return err
	}
	release() // плеєр може стартувати, поки ми качаємо: заважати йому не маємо чим

	for _, have := range ownFiles(files) {
		if have.Layout != r.layout || !savedAs(have, r.sc) {
			continue
		}
		p.Path = have.Path
		if len(old) == 0 {
			return fmt.Errorf("%s: %w", filepath.Base(have.Path), errs.ErrAlreadySaved)
		}
		// Потрібна версія вже є, а старі лишилися поруч (заміну обірвали або
		// версії збирали руками): завантажувати нічого, лишилось прибрати.
		if err := verifyMedia(ctx, j.Probe, have.Path, old, j.Replace); err != nil {
			return err
		}
		p.Bytes = have.Bytes
		return retire(j, old, files, p)
	}

	stage := stagingDir(j.Dir)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return diskError(stage, err)
	}
	if err := probeRename(stage, r.folder); err != nil {
		return err
	}
	if err := checkSpace(stage, r.q.Bytes); err != nil {
		return err
	}
	sweepParts(stage, "")
	part, err := os.CreateTemp(stage, "episode.*"+partSuffix)
	if err != nil {
		return diskError(stage, err)
	}
	defer func() {
		_ = part.Close()
		_ = os.Remove(part.Name()) // після публікації такого імені вже немає
	}()
	if err := fill(ctx, f, r.plan, r.q, part, p, report, watch); err != nil {
		return err
	}
	watch.stop() // байтів більше не буде: перевірка й підміна — не зависання
	if info, err := os.Stat(part.Name()); err != nil || info.Size() == 0 || info.Size() != p.Bytes {
		return fmt.Errorf("серія %d: на диску не стільки, скільки прийшло: %w", j.Episode, errs.ErrFileDamaged)
	}
	if err := verifyMedia(ctx, j.Probe, part.Name(), old, j.Replace); err != nil {
		return err
	}

	// За час завантаження могло змінитися все, що перевірялося на початку.
	if err := migrationIdle(j.Dir); err != nil {
		return err
	}
	files = Saved(j.Dir, j.Ref)[j.Episode]
	if old, err = replaceTargets(j.Replace, files, r.sc); err != nil {
		return err
	}
	if release, err = claimFiles(ownFiles(files)); err != nil {
		return err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return err // далі заміна вже не переривається
	}
	final, err := publish(part.Name(), r.final, r.sc)
	if err != nil {
		return err
	}
	p.Path = final
	return retireHeld(j, old, p)
}

// retire — retireHeld разом із перевіркою, що серію ніхто не дивиться.
func retire(j Job, old, files []SavedFile, p *Progress) error {
	release, err := claimFiles(ownFiles(files))
	if err != nil {
		return err
	}
	defer release()
	return retireHeld(j, old, p)
}

// retireHeld відправляє старі файли в кошик. Нова версія вже на місці, тому
// відмова кошика — не провал завантаження, а окрема помилка в Progress.
func retireHeld(j Job, old []SavedFile, p *Progress) error {
	if len(old) == 0 {
		return nil
	}
	list := make([]episodeFile, len(old))
	for i, f := range old {
		list[i] = episodeFile{j.Episode, f}
	}
	id, err := moveToTrash(j.Dir, j.Ref, TrashReplaced, list, time.Now())
	if err != nil {
		p.ReplaceErr = err
		return nil
	}
	p.TrashID, p.Replaced = id, paths(old)
	return nil
}

// publish ставить готовий файл на місце: резервація імені, sidecar, rename —
// той самий порядок, що й у звичайному завантаженні.
func publish(part, final string, sc Sidecar) (string, error) {
	final, err := reserve(final, sc)
	if err != nil {
		return final, err
	}
	if err = WriteSidecar(final, sc); err == nil {
		if err = os.Rename(part, final); err == nil {
			return final, nil
		}
	}
	_ = os.Remove(sidecarPath(final))
	if info, serr := os.Lstat(final); serr == nil && info.Mode().IsRegular() && info.Size() == 0 {
		_ = os.Remove(final)
	}
	return final, diskError(final, err)
}

// probeRename з'ясовує до першого байта з мережі, чи можна взагалі перенести
// файл зі службової теки в теку тайтлу (та сама ФС, є права).
func probeRename(stage, folder string) error {
	f, err := os.CreateTemp(stage, ".uaanime-write-test.*")
	if err != nil {
		return diskError(stage, err)
	}
	_ = f.Close()
	target := filepath.Join(folder, filepath.Base(f.Name()))
	if err := os.Rename(f.Name(), target); err != nil {
		_ = os.Remove(f.Name())
		return diskError(folder, err)
	}
	return os.Remove(target)
}

// verifyMedia — додаткова перевірка через ProbeFunc: порівнює новий файл зі
// старим. Без неї, або коли не читається й старий (порівнювати немає з чим),
// мовчить: ffprobe — не залежність.
func verifyMedia(ctx context.Context, probe ProbeFunc, path string, old []SavedFile, mode ReplaceMode) error {
	if probe == nil || len(old) == 0 {
		return nil
	}
	before, err := probe(ctx, old[0].Path)
	if err != nil {
		return ctx.Err()
	}
	after, err := probe(ctx, path)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, errs.ErrFileDamaged):
		return err
	case err != nil:
		return nil
	}
	drift := releaseDrift
	if mode == ReplaceLower {
		drift = qualityDrift
	}
	if d := after.DurationSec - before.DurationSec; before.DurationSec > 0 && after.DurationSec > 0 &&
		max(d, -d) > drift*before.DurationSec {
		return fmt.Errorf("%.0f с проти %.0f с: %w", after.DurationSec, before.DurationSec, errs.ErrDurationMismatch)
	}
	if mode == ReplaceLower && before.Height > 0 && after.Height > 0 && after.Height <= before.Height {
		return fmt.Errorf("справжні %dp проти %dp: %w", after.Height, before.Height, errs.ErrNoBetterQuality)
	}
	return nil
}
