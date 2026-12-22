package download

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/store"
)

// Кошик: <dir>/.uaanime/trash/<id>/ — index.json і files/NNN. Лежить у самій
// папці завантажень, бо туди потрапляють лише перейменуванням у межах однієї
// ФС: копіювання з видаленням могло б загубити файл посередині.
//
// Індекс пишеться ДО першого переносу з повним переліком, а істиною є те, чи
// лежить files/NNN. Тому окремого стану «перенесено» немає, і операція,
// обірвана kill -9, видна в списку й відновлюється, як завершена.
const (
	trashDirName   = "trash"
	trashIndexName = "index.json"
	trashFilesName = "files"

	// TrashTTL — скільки прибране лежить у кошику (рішення власника 2026-11-29).
	TrashTTL = 7 * 24 * time.Hour
	// DefaultReplacedLimit — межа на сумарний розмір замінених копій, байти.
	DefaultReplacedLimit = 10 << 30
)

// TrashReason — чому файли в кошику. Від неї залежить межа розміру: вона діє
// лише на замінені копії, а прибране людиною чекає свої сім днів.
type TrashReason string

const (
	TrashRemoved  TrashReason = "removed"
	TrashReplaced TrashReason = "replaced"
)

type trashIndex struct {
	ID       string       `json:"id"`
	Created  time.Time    `json:"created"`
	Reason   TrashReason  `json:"reason"`
	Provider string       `json:"provider"`
	Slug     string       `json:"slug"`
	Name     string       `json:"name"`
	Files    []trashEntry `json:"files"`
}

// trashEntry — один файл; його номер у переліку і є ім'ям у files/.
type trashEntry struct {
	// Path — звідки взято, відносно папки завантажень, зі скісними рисками.
	Path    string        `json:"path"`
	Sidecar bool          `json:"sidecar,omitempty"`
	Episode int           `json:"episode"`
	Studio  string        `json:"studio,omitempty"`
	Kind    provider.Kind `json:"kind,omitempty"`
	Height  int           `json:"height,omitempty"`
	Bytes   int64         `json:"bytes"`
}

// TrashItem — запис кошика. Err != nil — індекс пошкоджено: відомий лише ID.
type TrashItem struct {
	ID      string
	Created time.Time
	Reason  TrashReason
	Ref     provider.TitleRef
	Files   []TrashedFile
	Bytes   int64
	Err     error
}

// TrashedFile — відео в кошику; Path — повний шлях, куди його поверне restore.
type TrashedFile struct {
	Path    string
	Episode int
	Studio  string
	Kind    provider.Kind
	Height  int
	Bytes   int64
}

// reTrashID — рівно те, що складає newTrashID: id приходить із командного
// рядка й стає частиною шляху.
var (
	reTrashID   = regexp.MustCompile(`^\d{8}T\d{6}Z-[0-9a-f]{6}$`)
	reTrashSlot = regexp.MustCompile(`^\d{3,}$`)
)

func newTrashID(now time.Time) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b[:])
}

func trashRoot(dir string) string { return filepath.Join(dir, serviceDirName, trashDirName) }

func trashSlot(i int) string { return fmt.Sprintf("%03d", i) }

// trashOp — прочитаний і перевірений запис кошика.
type trashOp struct {
	dir   string // папка завантажень
	path  string // тека операції
	index trashIndex
	// present[i] — чи лежить files/NNN: лише це й можна повернути чи видалити.
	present []bool
}

func (op *trashOp) slot(i int) string {
	return filepath.Join(op.path, trashFilesName, trashSlot(i))
}

func (op *trashOp) empty() bool {
	for _, ok := range op.present {
		if ok {
			return false
		}
	}
	return true
}

func (op *trashOp) ref() provider.TitleRef {
	return provider.TitleRef{Provider: op.index.Provider, Slug: op.index.Slug, Name: op.index.Name}
}

func (op *trashOp) item() TrashItem {
	it := TrashItem{ID: op.index.ID, Created: op.index.Created, Reason: op.index.Reason, Ref: op.ref()}
	for i, e := range op.index.Files {
		if !op.present[i] {
			continue
		}
		it.Bytes += e.Bytes
		if !e.Sidecar {
			it.Files = append(it.Files, TrashedFile{
				Path: filepath.Join(op.dir, filepath.FromSlash(e.Path)), Episode: e.Episode,
				Studio: e.Studio, Kind: e.Kind, Height: e.Height, Bytes: e.Bytes,
			})
		}
	}
	return it
}

// loadTrash читає запис і нічому в ньому не вірить на слово: індекс лежить у
// медіатеці, де його міг зіпсувати хто завгодно, а за ним видаляють назавжди.
func loadTrash(dir, id string) (*trashOp, error) {
	if !reTrashID.MatchString(id) {
		return nil, fmt.Errorf("%q: %w", id, errs.ErrTrashMissing)
	}
	op := &trashOp{dir: dir, path: filepath.Join(trashRoot(dir), id)}
	if err := realDirs(dir, filepath.Join(serviceDirName, trashDirName, id)); err != nil {
		return nil, fmt.Errorf("%s: %w", id, errs.ErrTrashMissing)
	}
	damaged := func(why string) error { return fmt.Errorf("%s: %s: %w", id, why, errs.ErrTrashDamaged) }

	indexPath := filepath.Join(op.path, trashIndexName)
	if info, err := os.Lstat(indexPath); err != nil || !info.Mode().IsRegular() {
		return nil, damaged("немає індексу")
	}
	data, err := os.ReadFile(indexPath)
	if err != nil || json.Unmarshal(data, &op.index) != nil {
		return nil, damaged("індекс не читається")
	}
	ix := op.index
	if ix.ID != id || ix.Provider == "" || ix.Slug == "" || ix.Created.IsZero() || len(ix.Files) == 0 ||
		(ix.Reason != TrashRemoved && ix.Reason != TrashReplaced) {
		return nil, damaged("неповний індекс")
	}
	seen := make(map[string]bool, len(ix.Files))
	for _, e := range ix.Files {
		if !trashablePath(e) || seen[e.Path] || e.Bytes < 0 {
			return nil, damaged("недозволений шлях у переліку")
		}
		seen[e.Path] = true
	}

	op.present = make([]bool, len(ix.Files))
	filesDir := filepath.Join(op.path, trashFilesName)
	info, err := os.Lstat(filesDir)
	if errors.Is(err, os.ErrNotExist) {
		return op, nil
	}
	if err != nil || !info.IsDir() {
		return nil, damaged("тека файлів")
	}
	ents, err := os.ReadDir(filesDir)
	if err != nil {
		return nil, damaged("тека файлів не читається")
	}
	for _, e := range ents {
		if !reTrashSlot.MatchString(e.Name()) {
			continue // .DS_Store та інше стороннє: не наше, лишаємо на місці
		}
		i, err := strconv.Atoi(e.Name())
		if err != nil || i >= len(ix.Files) || e.Name() != trashSlot(i) || !e.Type().IsRegular() {
			return nil, damaged("вміст не збігається з індексом")
		}
		op.present[i] = true
	}
	return op, nil
}

// trashablePath — чи міг uaanime сам покласти такий файл: шлях у межах папки
// завантажень, не в прихованій теці, відео — з видимим іменем, sidecar — зі
// своїм. Перевірка лексична; символічні посилання відсіює realDirs.
func trashablePath(e trashEntry) bool {
	if e.Path == "" || strings.ContainsAny(e.Path, "\\\x00") || !filepath.IsLocal(e.Path) || e.Path != filepath.ToSlash(filepath.Clean(e.Path)) {
		return false
	}
	parts := strings.Split(e.Path, "/")
	if len(parts) < 2 {
		return false // просто в корені папки ми нічого не зберігаємо
	}
	for _, p := range parts[:len(parts)-1] {
		if strings.HasPrefix(p, ".") {
			return false
		}
	}
	base := parts[len(parts)-1]
	if e.Sidecar {
		return strings.HasPrefix(base, ".") && strings.HasSuffix(base, ".json") && base != markerName
	}
	return !strings.HasPrefix(base, ".")
}

// realDirs перевіряє, що кожен компонент rel під dir — справжня тека, а не
// символічне посилання: інакше перенос чи видалення пішли б за межі папки.
func realDirs(dir, rel string) error {
	current := dir
	for _, part := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s: не тека: %w", current, errs.ErrNoWriteAccess)
		}
	}
	return nil
}

// migrationIdle — відмова, поки бот переносить теки: він рухає файли без
// наших локів, і наш перенос посеред його роботи зіпсував би обидва.
func migrationIdle(dir string) error {
	flag := MigrationFlagPath(dir)
	if _, err := os.Lstat(flag); err == nil {
		return fmt.Errorf("%s: триває перенесення тек Plex: %w", flag, errs.ErrLayoutConflict)
	}
	return nil
}

// ownFiles — файли, які uaanime створив сам: із достовірним sidecar-ом цього
// тайтлу. Файл, упізнаний лише за marker-ом теки та іменем, — чужий: у теку
// тайтлу людина могла покласти що завгодно.
func ownFiles(files []SavedFile) []SavedFile {
	var out []SavedFile
	for _, f := range files {
		if f.Known {
			out = append(out, f)
		}
	}
	return out
}

// claimFiles займає файли на час переносу; ErrPlaying — хоч один із них зараз
// грає. release викликати завжди, коли err == nil.
func claimFiles(files []SavedFile) (release func(), err error) {
	var held []io.Closer
	release = func() {
		for _, c := range held {
			_ = c.Close()
		}
	}
	for _, f := range files {
		c, err := store.ClaimFile(f.Path, errs.ErrPlaying)
		if errors.Is(err, os.ErrNotExist) {
			continue // зник сам: перенос скаже про це точніше
		}
		if err != nil {
			release()
			return nil, fmt.Errorf("%s: %w", filepath.Base(f.Path), diskOrBusy(f.Path, err))
		}
		held = append(held, c)
	}
	return release, nil
}

func diskOrBusy(path string, err error) error {
	if errors.Is(err, errs.ErrPlaying) {
		return err
	}
	return diskError(path, err)
}

type episodeFile struct {
	episode int
	SavedFile
}

type move struct{ from, to string }

// moveToTrash переносить відео разом із sidecar-ами в одну операцію кошика:
// або все, або нічого. Викликач тримає ref-лок тайтлу і claimFiles.
//
// Відео йде раніше за свій sidecar: обірваний перенос лишає в теці паспорт без
// файла (нікому не заважає), а не відео без паспорта, яке ми вважали б чужим.
func moveToTrash(dir string, ref provider.TitleRef, reason TrashReason, files []episodeFile, now time.Time) (string, error) {
	if err := migrationIdle(dir); err != nil {
		return "", err
	}
	ix := trashIndex{ID: newTrashID(now), Created: now.UTC(), Reason: reason, Provider: ref.Provider, Slug: ref.Slug, Name: ref.Name}
	var moves []move
	op := filepath.Join(trashRoot(dir), ix.ID)
	add := func(path string, f episodeFile, sidecar bool, size int64) error {
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return fmt.Errorf("%s: поза папкою завантажень: %w", path, errs.ErrNoWriteAccess)
		}
		e := trashEntry{Path: filepath.ToSlash(rel), Sidecar: sidecar, Episode: f.episode, Studio: f.Studio, Kind: f.Kind, Height: f.Height, Bytes: size}
		if !trashablePath(e) {
			return fmt.Errorf("%s: не файл завантажень: %w", path, errs.ErrNoWriteAccess)
		}
		moves = append(moves, move{path, filepath.Join(op, trashFilesName, trashSlot(len(ix.Files)))})
		ix.Files = append(ix.Files, e)
		return realDirs(dir, filepath.Dir(rel))
	}
	for _, f := range files {
		info, err := os.Lstat(f.Path)
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%s: %w", f.Path, errs.ErrSavedFileMissing)
		}
		if err != nil {
			return "", diskError(f.Path, err)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s: не звичайний файл: %w", f.Path, errs.ErrNoWriteAccess)
		}
		if err := add(f.Path, f, false, info.Size()); err != nil {
			return "", err
		}
		sc := sidecarPath(f.Path)
		if info, err := os.Lstat(sc); err == nil && info.Mode().IsRegular() {
			if err := add(sc, f, true, info.Size()); err != nil {
				return "", err
			}
		}
	}
	if len(moves) == 0 {
		return "", fmt.Errorf("нема чого переносити: %w", errs.ErrSavedFileMissing)
	}

	if err := os.MkdirAll(trashRoot(dir), 0o755); err != nil {
		return "", diskError(trashRoot(dir), err)
	}
	if err := realDirs(dir, filepath.Join(serviceDirName, trashDirName)); err != nil {
		return "", err
	}
	if err := os.Mkdir(op, 0o755); err != nil {
		return "", diskError(op, err)
	}
	drop := func() { dropTrashDir(op) }
	if err := store.WriteAtomic(filepath.Join(op, trashIndexName), ix); err != nil {
		drop()
		return "", diskError(op, err)
	}
	if err := os.Mkdir(filepath.Join(op, trashFilesName), 0o755); err != nil {
		drop()
		return "", diskError(op, err)
	}
	if err := renameAll(moves); err != nil {
		// Те, що не вдалося повернути, лишається в кошику разом з індексом:
		// dropTrashDir не чіпає непорожньої теки.
		drop()
		return "", err
	}
	return ix.ID, nil
}

// renameAll виконує всі перейменування або жодного: на помилці вже зроблені
// повертаються назад. Наявного файла не перезаписує ні туди, ні назад.
func renameAll(moves []move) error {
	for i, m := range moves {
		err := renameNew(m.from, m.to)
		if err == nil {
			continue
		}
		for j := i - 1; j >= 0; j-- {
			_ = renameNew(moves[j].to, moves[j].from)
		}
		return err
	}
	return nil
}

func renameNew(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s: %w", to, errs.ErrRestoreConflict)
	} else if !errors.Is(err, os.ErrNotExist) {
		return diskError(to, err)
	}
	if err := os.Rename(from, to); err != nil {
		return diskError(from, err)
	}
	return nil
}

// dropTrashDir прибирає спорожнілу операцію. Лише os.Remove і лише в цьому
// порядку: поки у files/ щось лежить, індекс на це «щось» зберігається.
func dropTrashDir(op string) {
	if err := os.Remove(filepath.Join(op, trashFilesName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
	_ = os.Remove(filepath.Join(op, trashIndexName))
	_ = os.Remove(op)
}

// ListTrash — записи кошика від найновішого; спорожнілі не показуються,
// пошкоджені мають Err. Нічого не пише.
func ListTrash(dir string) []TrashItem {
	var out []TrashItem
	for _, id := range trashIDs(dir) {
		op, err := loadTrash(dir, id)
		if err != nil {
			out = append(out, TrashItem{ID: id, Err: err})
			continue
		}
		if !op.empty() {
			out = append(out, op.item())
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func trashIDs(dir string) []string {
	ents, err := os.ReadDir(trashRoot(dir))
	if err != nil {
		return nil
	}
	var ids []string
	for _, e := range ents {
		if e.IsDir() && reTrashID.MatchString(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	return ids
}

// RestoreTrash повертає файли запису туди, звідки їх узято. Нічого не
// перезаписує: зайняте місце або тека, яку встиг зайняти інший тайтл, —
// ErrRestoreConflict, і не переноситься жоден. dryRun лише перевіряє.
func RestoreTrash(dir, id string, dryRun bool) (TrashItem, error) {
	op, err := loadTrash(dir, id)
	if err != nil {
		return TrashItem{}, err
	}
	if !dryRun {
		lock, err := store.Lock(RefLockPath(dir, op.ref()), errs.ErrDownloadBusy)
		if err != nil {
			return TrashItem{}, err
		}
		defer func() { _ = lock.Close() }()
		// Під локом перечитуємо: запис міг щойно відновити інший процес.
		if op, err = loadTrash(dir, id); err != nil {
			return TrashItem{}, err
		}
	}
	if op.empty() {
		return TrashItem{}, fmt.Errorf("%s: порожній запис: %w", id, errs.ErrTrashMissing)
	}
	if err := migrationIdle(dir); err != nil {
		return TrashItem{}, err
	}

	var media, sidecars []move
	folders := map[string]bool{}
	for i, e := range op.index.Files {
		if !op.present[i] {
			continue
		}
		rel := filepath.FromSlash(e.Path)
		target := filepath.Join(dir, rel)
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			return TrashItem{}, fmt.Errorf("%s: %w", target, errs.ErrRestoreConflict)
		}
		folder := filepath.Dir(rel)
		if !folders[folder] {
			if err := restorable(dir, folder, op.ref()); err != nil {
				return TrashItem{}, err
			}
			folders[folder] = true
		}
		if e.Sidecar {
			sidecars = append(sidecars, move{op.slot(i), target})
		} else {
			media = append(media, move{op.slot(i), target})
		}
	}
	item := op.item()
	if dryRun {
		return item, nil
	}
	for folder := range folders {
		if err := ensureTitleFolder(dir, folder, op.ref()); err != nil {
			return TrashItem{}, err
		}
	}
	// Паспорти раніше за відео — навпаки до переносу в кошик: жодної миті
	// відео не лежить у теці без sidecar-а.
	if err := renameAll(append(sidecars, media...)); err != nil {
		return TrashItem{}, err
	}
	dropTrashDir(op.path)
	return item, nil
}

// restorable — чи можна класти файл у теку folder (відносно dir): її немає,
// або це справжня тека, яку не позначив своєю інший тайтл.
func restorable(dir, folder string, ref provider.TitleRef) error {
	err := realDirs(dir, folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w: %w", folder, errs.ErrRestoreConflict, err)
	}
	if m, ok := ReadMarker(filepath.Join(dir, folder)); ok && (m.Provider != ref.Provider || m.Slug != ref.Slug) {
		return fmt.Errorf("%s: тека іншого тайтлу: %w", folder, errs.ErrRestoreConflict)
	}
	return nil
}

// ensureTitleFolder відтворює зниклу теку разом із marker-ом — під тим самим
// folders.lock, що й FolderFor, щоб її тим часом не зайняв інший тайтл.
func ensureTitleFolder(dir, folder string, ref provider.TitleRef) error {
	lock, err := lockFolders(dir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := restorable(dir, folder, ref); err != nil {
		return err
	}
	path := filepath.Join(dir, folder)
	if _, err := os.Lstat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return diskError(path, err)
	}
	return WriteMarker(path, Marker{Provider: ref.Provider, Slug: ref.Slug, Name: ref.Name})
}

// PurgeOptions — що видалити назавжди. ID — один запис; інакше Expired —
// прострочене й замінені копії понад ReplacedLimit, а без нього — весь кошик.
type PurgeOptions struct {
	ID      string
	Expired bool
	// ReplacedLimit — межа на сумарний розмір замінених копій, байти; 0 — немає.
	ReplacedLimit int64
	DryRun        bool
	Now           time.Time
}

// PurgeResult — видалені записи і ті, яких не чіпали (зайняті, пошкоджені).
type PurgeResult struct {
	Purged  []TrashItem
	Skipped []TrashItem
}

// PurgeTrash видаляє назавжди. Один запис за ID — помилка, якщо не вийшло;
// масове прибирання пропускає проблемні й іде далі.
func PurgeTrash(dir string, o PurgeOptions) (PurgeResult, error) {
	if o.ID != "" {
		item, err := purgeOne(dir, o.ID, o.DryRun)
		if err != nil {
			return PurgeResult{}, err
		}
		return PurgeResult{Purged: []TrashItem{item}}, nil
	}
	var res PurgeResult
	var fresh []TrashItem // ще не прострочені замінені копії
	var total int64
	purge := func(id string) {
		item, err := purgeOne(dir, id, o.DryRun)
		switch {
		case errors.Is(err, errs.ErrTrashMissing):
			// Спорожнілий запис: прибрано мовчки, видаляти в ньому нічого.
		case err != nil:
			res.Skipped = append(res.Skipped, TrashItem{ID: id, Err: err})
		default:
			res.Purged = append(res.Purged, item)
		}
	}
	for _, id := range trashIDs(dir) { // id починається з часу, тож від найстарішого
		op, err := loadTrash(dir, id)
		if err != nil {
			res.Skipped = append(res.Skipped, TrashItem{ID: id, Err: err})
			continue
		}
		if !o.Expired || op.empty() || o.Now.Sub(op.index.Created) > TrashTTL {
			purge(id)
			continue
		}
		if op.index.Reason == TrashReplaced {
			it := op.item()
			fresh = append(fresh, it)
			total += it.Bytes
		}
	}
	if o.Expired && o.ReplacedLimit > 0 {
		sort.SliceStable(fresh, func(i, j int) bool { return fresh[i].Created.Before(fresh[j].Created) })
		for _, it := range fresh {
			if total <= o.ReplacedLimit {
				break
			}
			purge(it.ID)
			total -= it.Bytes
		}
	}
	return res, nil
}

func purgeOne(dir, id string, dryRun bool) (TrashItem, error) {
	op, err := loadTrash(dir, id)
	if err != nil {
		return TrashItem{}, err
	}
	if !dryRun {
		// Під локом тайтлу: порожній запис може бути переносом, який саме
		// починається, а повний — тим, що саме відновлюється.
		lock, err := store.Lock(RefLockPath(dir, op.ref()), errs.ErrDownloadBusy)
		if err != nil {
			return TrashItem{}, err
		}
		defer func() { _ = lock.Close() }()
		if op, err = loadTrash(dir, id); err != nil {
			return TrashItem{}, err
		}
	}
	item := op.item()
	empty := op.empty()
	if !dryRun {
		for i, ok := range op.present {
			if !ok {
				continue
			}
			if err := os.Remove(op.slot(i)); err != nil {
				return TrashItem{}, diskError(op.slot(i), err)
			}
		}
		dropTrashDir(op.path)
	}
	if empty {
		return TrashItem{}, fmt.Errorf("%s: порожній запис: %w", id, errs.ErrTrashMissing)
	}
	return item, nil
}

// RemoveResult — підсумок Remove. Kept — файли тих самих серій, яких uaanime
// не створював: їх видно в `downloads`, але прибирати їх не нам.
type RemoveResult struct {
	TrashID string
	Removed []TrashedFile
	Kept    []string
}

// Remove переносить свої файли серій first..last у кошик однією операцією.
func Remove(dir string, ref provider.TitleRef, first, last int, dryRun bool, now time.Time) (RemoveResult, error) {
	collect := func() ([]episodeFile, RemoveResult) {
		var files []episodeFile
		var res RemoveResult
		title := Index(dir)[RefKey(ref)]
		if ref.Name == "" {
			ref.Name = title.Ref.Name
		}
		for ep := first; ep <= last; ep++ {
			for _, f := range title.Files[ep] {
				if !f.Known {
					res.Kept = append(res.Kept, f.Path)
					continue
				}
				files = append(files, episodeFile{ep, f})
				res.Removed = append(res.Removed, TrashedFile{Path: f.Path, Episode: ep, Studio: f.Studio, Kind: f.Kind, Height: f.Height, Bytes: f.Bytes})
			}
		}
		return files, res
	}
	files, res := collect()
	if len(files) == 0 {
		return RemoveResult{}, fmt.Errorf("серії %d-%d: своїх файлів немає: %w", first, last, errs.ErrSavedFileMissing)
	}
	if !dryRun {
		lock, err := store.Lock(RefLockPath(dir, ref), errs.ErrDownloadBusy)
		if err != nil {
			return RemoveResult{}, err
		}
		defer func() { _ = lock.Close() }()
		if files, res = collect(); len(files) == 0 {
			return RemoveResult{}, fmt.Errorf("серії %d-%d: своїх файлів немає: %w", first, last, errs.ErrSavedFileMissing)
		}
	}
	if err := migrationIdle(dir); err != nil {
		return RemoveResult{}, err
	}
	saved := make([]SavedFile, len(files))
	for i, f := range files {
		saved[i] = f.SavedFile
	}
	release, err := claimFiles(saved)
	if err != nil {
		return RemoveResult{}, err
	}
	defer release()
	if dryRun {
		return res, nil
	}
	res.TrashID, err = moveToTrash(dir, ref, TrashRemoved, files, now)
	if err != nil {
		return RemoveResult{}, err
	}
	return res, nil
}
