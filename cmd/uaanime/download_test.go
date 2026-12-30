package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/basmanjacks/uaanime/internal/download"
	"github.com/basmanjacks/uaanime/internal/downloadtest"
	"github.com/basmanjacks/uaanime/internal/i18n"
)

// Наскрізні сценарії команди download: справжні провайдер, екстрактори, план,
// конвеєр і CLI-вивід; підставні — лише відеохост (стенд downloadtest) і
// каталог даних. Мережі немає жодної.

// streamHosts — хости, на які показують фікстурні embed-и екстракторів.
// Запит за потоком іде на стенд, усе інше (сторінка тайтлу, embed) — на
// фікстури: так один транспорт обслуговує весь шлях від пошуку до сегмента.
var streamHosts = map[string]bool{
	"ashdi.vip":          true,
	"s.moonanime.art":    true,
	"calypso.tortuga.tw": true,
}

// streamStub відводить запити за потоком на HLS-стенд. Шлях переписується в
// розкладку стенда: фікстурний URL потоку (…/hls/…/index.m3u8) стає
// /master.m3u8, а все, що стенд згенерував сам (/q/720/index.m3u8,
// /q/720/segment0.ts), лишається як є — відносні URL у плейлистах стенда
// розв'язуються вже від /master.m3u8.
type streamStub struct {
	harness http.RoundTripper
	next    http.RoundTripper
}

func newStreamStub(hls *downloadtest.HLSServer) streamStub {
	rewrites := map[string]string{}
	for host := range streamHosts {
		for _, base := range hls.Rewrites() {
			rewrites[host] = base
		}
	}
	return streamStub{harness: downloadtest.Transport(rewrites), next: fixtureTransport()}
}

func (s streamStub) RoundTrip(req *http.Request) (*http.Response, error) {
	if !isStreamRequest(req.URL) {
		return s.next.RoundTrip(req)
	}
	clone := req.Clone(req.Context())
	clone.URL = harnessURL(req.URL)
	// Стенд вимагає повний набір заголовків moonanime (Referer, User-Agent,
	// Accept, Accept-Language). Обраний фікстурами реліз їх і шле, але інші
	// екстрактори (ashdi) дають лише Referer і User-Agent, тож відсутні
	// дописуємо: строгість чужого хоста перевіряють тести download, а тут
	// важливо, що заголовки потоку дійшли до CDN живими.
	for _, h := range downloadtest.RequiredHeaders {
		if clone.Header.Get(h) == "" {
			clone.Header.Set(h, "*/*")
		}
	}
	return s.harness.RoundTrip(clone)
}

func isStreamRequest(u *url.URL) bool {
	if !streamHosts[u.Hostname()] {
		return false
	}
	return strings.HasSuffix(u.Path, ".m3u8") || strings.Contains(u.Path, "/segment")
}

func harnessURL(u *url.URL) *url.URL {
	out := *u
	if !strings.Contains(u.Path, "/q/") {
		out.Path, out.RawPath, out.RawQuery = "/master.m3u8", "", ""
	}
	return &out
}

// downloadEnv — cliEnv плюс стенд відеохоста на шві newTransport.
func downloadEnv(t *testing.T, opts downloadtest.HLSOptions) (dataDir, dlDir string, hls *downloadtest.HLSServer) {
	t.Helper()
	dataDir = cliEnv(t)
	if opts.Host == "" {
		// Хост потоку, який дають фікстури для обраного релізу (moonanime);
		// саме він стоїть в абсолютних URL варіантів у master-плейлисті стенда.
		opts.Host = "s.moonanime.art"
	}
	if opts.Referer == "" {
		// Фікстури детерміновані, тож стенд вимагає рівно те значення, яке
		// шле екстрактор: так тест ловить втрату заголовків потоку по дорозі
		// до CDN — найчастішу поломку завантаження.
		opts.Referer = "https://moonanime.art/"
	}
	hls = downloadtest.NewHLS(t, opts)
	stub := newStreamStub(hls)
	saved := newTransport
	newTransport = func() http.RoundTripper { return stub }
	t.Cleanup(func() { newTransport = saved })
	return dataDir, t.TempDir(), hls
}

// savedFile знаходить збережену серію за ref, а не за ім'ям файла: назву
// збирає сам завантажувач, і тест не має повторювати її правила.
func savedFile(t *testing.T, dir string, ep int) download.SavedFile {
	t.Helper()
	files := download.Saved(dir, fixtureRef(t))[ep]
	if len(files) != 1 {
		t.Fatalf("Saved(%s)[%d] = %+v, очікував рівно один файл", dir, ep, files)
	}
	return files[0]
}

// walkDir — усі файли дерева відносно кореня (для перевірок «нічого не лишилось»).
func walkDir(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, rel)
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", root, err)
	}
	return out
}

// Головний сценарій: обрана якість, цілий файл, sidecar і marker на місці.
func TestDownloadSavesEpisode(t *testing.T) {
	_, dlDir, hls := downloadEnv(t, downloadtest.HLSOptions{})

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--quality", "720", "--dir", dlDir)
	if code != 0 {
		t.Fatalf("download = %d, want 0\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	f := savedFile(t, dlDir, 1)
	if f.Height != 720 {
		t.Fatalf("збережено %dp, очікував 720p", f.Height)
	}
	body, err := os.ReadFile(f.Path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", f.Path, err)
	}
	if want := hls.Expected(720); string(body) != string(want) {
		t.Fatalf("байти файла = %d, очікував %d", len(body), len(want))
	}
	if f.Bytes != int64(len(body)) {
		t.Fatalf("SavedFile.Bytes = %d, очікував %d", f.Bytes, len(body))
	}
	// Якість справді просили в стенда, а не взяли першу-ліпшу.
	if !strings.Contains(strings.Join(hls.Paths(), " "), "/q/720/") {
		t.Fatalf("стенд не бачив /q/720/: %v", hls.Paths())
	}
	// Ідентичність збереженого: marker папки і sidecar файла.
	folder := filepath.Dir(f.Path)
	if _, err := os.Stat(filepath.Join(folder, ".uaanime-title.json")); err != nil {
		t.Fatalf("marker папки: %v", err)
	}
	sidecar := filepath.Join(folder, "."+filepath.Base(f.Path)+".json")
	if _, err := os.Stat(sidecar); err != nil {
		t.Fatalf("sidecar: %v", err)
	}
	mustContain(t, "stdout", out, f.Path)
	// Нічого зайвого: ані .part, ані плейсхолдера.
	for _, name := range walkDir(t, dlDir) {
		if strings.Contains(name, ".part") {
			t.Fatalf("лишився %s", name)
		}
	}

	// Повторний запуск того самого завдання не качає вдруге і чесно каже, чому.
	code, _, errOut = runCLI(t, "download", fixtureTitleID, "1", "--quality", "720", "--dir", dlDir)
	if code != 1 {
		t.Fatalf("повторний download = %d, want 1", code)
	}
	mustContain(t, "stderr", errOut, i18n.MsgAlreadySaved)
}

// --quality, якої в релізі немає: відмова зі списком наявних, а не мовчазна
// підміна на найближчу.
func TestDownloadMissingQuality(t *testing.T) {
	_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--quality", "4320", "--dir", dlDir)
	if code != 1 {
		t.Fatalf("download --quality 4320 = %d, want 1\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	for _, want := range []string{"1080p", "720p", "480p"} {
		mustContain(t, "stderr", errOut, want)
	}
	if files := walkDir(t, dlDir); len(files) != 0 {
		t.Fatalf("папка завантажень не порожня: %v", files)
	}
}

// Ctrl+C посеред завантаження: код 1, повідомлення про скасування і жодного
// сліду на диску — ані .part, ані порожнього плейсхолдера.
func TestDownloadCancelledBySignal(t *testing.T) {
	_, dlDir, hls := downloadEnv(t, downloadtest.HLSOptions{Segments: 8})
	release := make(chan struct{})
	defer close(release)
	hls.BlockSegment(6, release)

	type result struct {
		code   int
		errOut string
	}
	done := make(chan result, 1)
	go func() {
		code, _, errOut := runCLI(t, "download", fixtureTitleID, "1", "--quality", "720", "--dir", dlDir)
		done <- result{code, errOut}
	}()

	// Сигнал шлемо лише тоді, коли завантаження справді пішло: NotifyContext
	// уже встановлено, тож SIGINT дістанеться команді, а не вб'є тест.
	waitFor(t, 10*time.Second, func() bool {
		return strings.Contains(strings.Join(hls.Paths(), " "), "segment6.ts")
	})
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
		t.Fatalf("SIGINT: %v", err)
	}

	select {
	case r := <-done:
		if r.code != 1 {
			t.Fatalf("download після SIGINT = %d, want 1", r.code)
		}
		mustContain(t, "stderr", r.errOut, i18n.MsgDownloadCancelled)
	case <-time.After(20 * time.Second):
		t.Fatal("download не завершився після SIGINT")
	}
	for _, name := range walkDir(t, dlDir) {
		if strings.Contains(name, ".part") || strings.HasSuffix(name, ".ts") {
			t.Fatalf("після скасування лишився %s", name)
		}
	}
}

// --json: рівно один об'єкт на stdout і жодного рядка прогресу.
func TestDownloadJSON(t *testing.T) {
	_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--json", "--dir", dlDir)
	if code != 0 {
		t.Fatalf("download --json = %d, want 0\nstderr: %s", code, errOut)
	}
	dec := json.NewDecoder(strings.NewReader(out))
	var got downloadResult
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("розбір %q: %v", out, err)
	}
	if dec.More() {
		t.Fatalf("на stdout більше одного об'єкта: %q", out)
	}
	f := savedFile(t, dlDir, 1)
	if got.Path != f.Path || got.Bytes != f.Bytes || got.Height != f.Height {
		t.Fatalf("JSON = %+v, очікував path=%s bytes=%d height=%d", got, f.Path, f.Bytes, f.Height)
	}
	if got.Seconds < 0 {
		t.Fatalf("seconds = %v", got.Seconds)
	}
	// Який реліз прийшов — те саме, що в sidecar, без читання sidecar.
	if got.ID != fixtureTitleID || got.Episode != 1 || got.Studio != f.Studio || got.Kind != f.Kind || got.Studio == "" {
		t.Fatalf("JSON = %+v, очікував id=%s episode=1 studio=%q kind=%q", got, fixtureTitleID, f.Studio, f.Kind)
	}
}

// Збережена серія грає з диска: у команді плеєра — шлях до файла і жодного
// http-URL. Доказ того, що локальне відтворення працює і в headless.
func TestPlayDryRunUsesSavedFile(t *testing.T) {
	dataDir, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})
	cfg := []byte(`{"download_dir":` + strconv.Quote(dlDir) + `}`)
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), cfg, 0o600); err != nil {
		t.Fatalf("config.json: %v", err)
	}

	code, _, errOut := runCLI(t, "download", fixtureTitleID, "1", "--quality", "1080")
	if code != 0 {
		t.Fatalf("download = %d, want 0\nstderr: %s", code, errOut)
	}
	f := savedFile(t, dlDir, 1)

	code, out, errOut := runCLI(t, "play", fixtureTitleID, "1", "--dry-run")
	if code != 0 {
		t.Fatalf("play --dry-run = %d, want 0\nstderr: %s", code, errOut)
	}
	argv := lastLine(out)
	mustContain(t, "argv", argv, f.Path)
	if strings.Contains(argv, "http://") || strings.Contains(argv, "https://") {
		t.Fatalf("argv тягне з мережі: %s", argv)
	}
}

// doctor знає про папку завантажень і не створює її.
func TestDoctorDownloadBlock(t *testing.T) {
	dataDir := cliEnv(t)
	dlDir := filepath.Join(t.TempDir(), "downloads")
	cfg := []byte(`{"download_dir":` + strconv.Quote(dlDir) + `}`)
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), cfg, 0o600); err != nil {
		t.Fatalf("config.json: %v", err)
	}

	code, out, _ := runCLI(t, "doctor", "--json")
	if code != 0 {
		t.Fatalf("doctor --json = %d, want 0", code)
	}
	var rep doctorReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("розбір doctor --json: %v", err)
	}
	if rep.Download.Dir != dlDir || rep.Download.Exists || rep.Download.Writable {
		t.Fatalf("download-блок = %+v, очікував неіснуючу %s", rep.Download, dlDir)
	}
	if _, err := os.Stat(dlDir); !os.IsNotExist(err) {
		t.Fatalf("doctor створив папку завантажень: %v", err)
	}

	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	code, out, _ = runCLI(t, "doctor")
	if code != 0 {
		t.Fatalf("doctor = %d, want 0", code)
	}
	mustContain(t, "stdout", out, dlDir)
}

func waitFor(t *testing.T, limit time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("не дочекалися умови")
}

// Тайтл, якого немає в бібліотеці: назву дістає провайдер ще до черги, і вона
// видна на диску — у папці, в імені файла, в marker і в sidecar. Без цього
// headless download лишав би скрізь слаг, який нічого не каже людині.
func TestDownloadNamesTitleFromProvider(t *testing.T) {
	_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--quality", "720", "--dir", dlDir)
	if code != 0 {
		t.Fatalf("download = %d, want 0\nstdout: %s\nstderr: %s", code, out, errOut)
	}

	titles := download.SavedAll(dlDir)
	if len(titles) != 1 || titles[0].Ref.Name != fixtureTitleName {
		t.Fatalf("SavedAll = %+v, очікував один тайтл із назвою %q", titles, fixtureTitleName)
	}

	f := savedFile(t, dlDir, 1)
	folder := filepath.Dir(f.Path)
	// Правила іменування — не справа тесту: беремо ті самі функції, що й код.
	if base, want := filepath.Base(folder), download.FolderName(fixtureTitleName); base != want {
		t.Errorf("папка = %q, очікував %q", base, want)
	}
	if base := filepath.Base(f.Path); !strings.HasPrefix(base, fixtureTitleName+" - ") {
		t.Errorf("ім'я файла = %q, очікував початок із назви тайтлу", base)
	}
	if marker, ok := download.ReadMarker(folder); !ok || marker.Name != fixtureTitleName {
		t.Errorf("marker = %+v (знайдено=%v), очікував назву %q", marker, ok, fixtureTitleName)
	}
	var side download.Sidecar
	data, err := os.ReadFile(filepath.Join(folder, "."+filepath.Base(f.Path)+".json"))
	if err != nil {
		t.Fatalf("sidecar: %v", err)
	}
	if err := json.Unmarshal(data, &side); err != nil {
		t.Fatalf("розбір sidecar: %v", err)
	}
	if side.Name != fixtureTitleName {
		t.Errorf("sidecar.name = %q, очікував %q", side.Name, fixtureTitleName)
	}
	// Слаг лишається ключем ідентичності, але на видимі імена не потрапляє.
	for _, name := range walkDir(t, dlDir) {
		if strings.Contains(name, "4465-frren") {
			t.Errorf("на диску лишився слаг: %s", name)
		}
	}
}

// --dry-run: той самий план, що в download, але нічого не пишеться й не
// качається; --dir ігнорується навіть невалідний.
func TestDownloadDryRun(t *testing.T) {
	_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--dry-run", "--json", "--dir", "relative/dir", "--layout", "auto")
	if code != 0 {
		t.Fatalf("download --dry-run --json = %d, want 0\nstderr: %s", code, errOut)
	}
	dec := json.NewDecoder(strings.NewReader(out))
	var got dryRunResult
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("розбір %q: %v", out, err)
	}
	if dec.More() {
		t.Fatalf("на stdout більше одного об'єкта: %q", out)
	}
	if got.ID != fixtureTitleID || got.Episode != 1 || got.Studio == "" || got.Kind == "" {
		t.Fatalf("JSON = %+v, очікував id=%s episode=1 і реліз", got, fixtureTitleID)
	}
	var heights []int
	for _, q := range got.Qualities {
		heights = append(heights, q.Height)
		if q.Bytes <= 0 || q.Exact {
			t.Fatalf("якість %+v: для HLS очікував оцінку розміру", q)
		}
	}
	if len(heights) != 3 || heights[0] != 1080 || heights[1] != 720 || heights[2] != 480 {
		t.Fatalf("heights = %v, want [1080 720 480]", heights)
	}

	code, out, errOut = runCLI(t, "download", fixtureTitleID, "1", "--dry-run")
	if code != 0 {
		t.Fatalf("download --dry-run = %d\nstderr: %s", code, errOut)
	}
	for _, want := range []string{"1080p", "720p", "480p", "~"} {
		mustContain(t, "stdout", out, want)
	}
	if files := walkDir(t, dlDir); len(files) != 0 {
		t.Fatalf("dry-run щось записав: %v", files)
	}
}

// Діапазон --dry-run: масив по серії, сторінка тайтлу — один раз, серія без
// джерел — помилка всередині масиву, а не провал усієї команди.
func TestDownloadDryRunRange(t *testing.T) {
	downloadEnv(t, downloadtest.HLSOptions{})

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1-2", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("download 1-2 --dry-run = %d\nstderr: %s", code, errOut)
	}
	var got []dryRunResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("розбір %q: %v", out, err)
	}
	if len(got) != 2 || got[0].Episode != 1 || got[1].Episode != 2 {
		t.Fatalf("results = %+v, want episodes 1 and 2", got)
	}
	for _, r := range got {
		if r.Error != nil || len(r.Qualities) == 0 || r.Qualities[0].Height != 1080 {
			t.Fatalf("episode %d = %+v, want 1080p first", r.Episode, r)
		}
	}

	code, out, errOut = runCLI(t, "download", fixtureTitleID, "900-901", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("download 900-901 --dry-run = %d\nstderr: %s", code, errOut)
	}
	got = nil
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("розбір %q: %v", out, err)
	}
	if len(got) != 2 || got[0].Error == nil || got[0].Error.Code != "no_stream" || got[0].Qualities != nil {
		t.Fatalf("results = %+v, want no_stream errors inside", got)
	}

	for _, bad := range []string{"2-1", "0-3", "1-500", "x-2"} {
		if code, _, _ := runCLI(t, "download", fixtureTitleID, bad, "--dry-run"); code != 2 {
			t.Fatalf("download %s --dry-run = %d, want 2", bad, code)
		}
	}
	// Без --dry-run діапазон — справжнє завантаження, але синтаксис той самий.
	for _, bad := range []string{"2-1", "0-3", "1-500", "x-2"} {
		if code, _, _ := runCLI(t, "download", fixtureTitleID, bad); code != 2 {
			t.Fatalf("download %s = %d, want 2", bad, code)
		}
	}
}

// ------------------------------------------------- діапазон, зависання, прогрес

// episodeTwoEmbeds — embed-и серії 2 релізу FANVOXUA на всіх трьох плеєрах
// фікстури. Стенд переписує потік БУДЬ-ЯКОЇ серії на один master.m3u8, тож
// зламати рівно одну серію можна лише раніше — на її embed-сторінках.
var episodeTwoEmbeds = []string{
	"ashdi.vip/vod/104246",
	"moonanime.art/iframe/mabgfygykaqfsyciyguwhdciner",
	"tortuga.tw/vod/98563",
}

// failingEmbeds відповідає 404 на запити, URL яких містить один із шаблонів.
type failingEmbeds struct {
	next    http.RoundTripper
	matches []string
}

func (f failingEmbeds) RoundTrip(req *http.Request) (*http.Response, error) {
	for _, m := range f.matches {
		if strings.Contains(req.URL.String(), m) {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Status:     "404 Not Found",
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    req,
			}, nil
		}
	}
	return f.next.RoundTrip(req)
}

// failEpisodeTwo ламає серію 2 поверх downloadEnv.
func failEpisodeTwo(t *testing.T) {
	t.Helper()
	inner := newTransport
	newTransport = func() http.RoundTripper { return failingEmbeds{next: inner(), matches: episodeTwoEmbeds} }
	t.Cleanup(func() { newTransport = inner })
}

// jsonLines — рядки stdout діапазону: кожен окремий компактний JSON.
func jsonLines(t *testing.T, out string) []string {
	t.Helper()
	if out == "" {
		return nil
	}
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("stdout не закінчується переводом рядка: %q", out)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	for _, l := range lines {
		if !json.Valid([]byte(l)) || strings.HasPrefix(l, " ") {
			t.Fatalf("рядок не є компактним JSON: %q", l)
		}
	}
	return lines
}

func mustResultLine(t *testing.T, line string, ep int) downloadResult {
	t.Helper()
	var got downloadResult
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("рядок %q не downloadResult: %v", line, err)
	}
	if got.Episode != ep || got.ID != fixtureTitleID || got.Path == "" || got.Bytes <= 0 {
		t.Fatalf("рядок = %+v, очікував серію %d", got, ep)
	}
	return got
}

// mustFailureLine — {"id","episode","error":{code,message,reason,retryable}}.
func mustFailureLine(t *testing.T, line string, ep int) decodedJSONError {
	t.Helper()
	var keys map[string]json.RawMessage
	mustJSON(t, line, &keys)
	if len(keys) != 3 || keys["id"] == nil || keys["episode"] == nil || keys["error"] == nil {
		t.Fatalf("рядок помилки має ключі %v: %s", keysOf(keys), line)
	}
	var v struct {
		ID      string           `json:"id"`
		Episode int              `json:"episode"`
		Error   decodedJSONError `json:"error"`
	}
	mustJSON(t, line, &v)
	if v.ID != fixtureTitleID || v.Episode != ep {
		t.Fatalf("рядок помилки = %+v, очікував серію %d", v, ep)
	}
	var errKeys map[string]json.RawMessage
	mustJSON(t, string(keys["error"]), &errKeys)
	for _, k := range []string{"code", "message", "reason", "retryable"} {
		if errKeys[k] == nil {
			t.Fatalf("error без %q: %s", k, line)
		}
	}
	return v.Error
}

// Діапазон: по компактному рядку на серію, обидві серії на диску.
func TestDownloadRangeJSON(t *testing.T) {
	_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1-2", "--json", "--dir", dlDir)
	mustExit(t, 0, code, out, errOut)
	lines := jsonLines(t, out)
	if len(lines) != 2 {
		t.Fatalf("рядків %d, очікував 2: %q", len(lines), out)
	}
	for i, l := range lines {
		got := mustResultLine(t, l, i+1)
		if f := savedFile(t, dlDir, i+1); got.Path != f.Path || got.Bytes != f.Bytes {
			t.Fatalf("серія %d: %+v, на диску %+v", i+1, got, f)
		}
	}

	// Повтор у ту саму папку: обидва завдання падають уже в черзі
	// (already_saved — звичайний рядок помилки), і --keep-going іде далі.
	code, out, errOut = runCLI(t, "download", fixtureTitleID, "1-2", "--keep-going", "--json", "--dir", dlDir)
	mustExit(t, 1, code, out, errOut)
	lines = jsonLines(t, out)
	if len(lines) != 2 {
		t.Fatalf("повтор: рядків %d, очікував 2: %q", len(lines), out)
	}
	for i, l := range lines {
		if e := mustFailureLine(t, l, i+1); e.Code != "already_saved" {
			t.Fatalf("повтор серії %d: код %q, очікував already_saved", i+1, e.Code)
		}
	}
}

// Серія 2 не резолвиться: без --keep-going діапазон зупиняється на ній, з
// ним — іде далі; код 1 в обох випадках.
func TestDownloadRangeFailure(t *testing.T) {
	_, dlDir, _ := downloadEnv(t, downloadtest.HLSOptions{})
	failEpisodeTwo(t)

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1-3", "--studio", "FANVOXUA", "--json", "--dir", dlDir)
	mustExit(t, 1, code, out, errOut)
	if errOut != "" {
		t.Fatalf("помилка діапазону має йти лише в stdout, stderr = %q", errOut)
	}
	lines := jsonLines(t, out)
	if len(lines) != 2 {
		t.Fatalf("рядків %d, очікував 2: %q", len(lines), out)
	}
	mustResultLine(t, lines[0], 1)
	e := mustFailureLine(t, lines[1], 2)
	if e.Code != i18n.CodeReleaseUnavailable {
		t.Fatalf("серія 2: код %q, очікував %q", e.Code, i18n.CodeReleaseUnavailable)
	}
	if got := download.Saved(dlDir, fixtureRef(t))[3]; len(got) != 0 {
		t.Fatalf("без --keep-going серію 3 не мали качати: %+v", got)
	}

	keepDir := t.TempDir()
	code, out, errOut = runCLI(t, "download", fixtureTitleID, "1-3", "--studio", "FANVOXUA", "--keep-going", "--json", "--dir", keepDir)
	mustExit(t, 1, code, out, errOut)
	lines = jsonLines(t, out)
	if len(lines) != 3 {
		t.Fatalf("рядків %d, очікував 3: %q", len(lines), out)
	}
	mustResultLine(t, lines[0], 1)
	mustFailureLine(t, lines[1], 2)
	mustResultLine(t, lines[2], 3)
	savedFile(t, keepDir, 1)
	savedFile(t, keepDir, 3)

	// Без --json: успіх — рядок «Збережено» на stdout, провал — серія і
	// причина на stderr.
	textDir := t.TempDir()
	code, out, errOut = runCLI(t, "download", fixtureTitleID, "1-3", "--studio", "FANVOXUA", "--keep-going", "--dir", textDir)
	mustExit(t, 1, code, out, errOut)
	if n := strings.Count(out, strings.TrimSuffix(i18n.MsgDownloadDone, "%s")); n != 2 {
		t.Fatalf("stdout має 2 рядки «збережено», є %d: %q", n, out)
	}
	mustContain(t, "stderr", errOut, fmt.Sprintf(i18n.MsgDownloadEpisodeFailed, i18n.EpisodeLabel(false, 2), i18n.MsgReleaseUnavailable))
}

// Ctrl+C зупиняє весь діапазон навіть із --keep-going: поточна серія —
// рядок cancelled, наступні не починаються, на диску нічого.
func TestDownloadRangeCancelledBySignal(t *testing.T) {
	_, dlDir, hls := downloadEnv(t, downloadtest.HLSOptions{Segments: 8})
	release := make(chan struct{})
	defer close(release)
	hls.BlockSegment(6, release)

	type result struct {
		code        int
		out, errOut string
	}
	done := make(chan result, 1)
	go func() {
		code, out, errOut := runCLI(t, "download", fixtureTitleID, "1-3", "--keep-going", "--json", "--dir", dlDir)
		done <- result{code, out, errOut}
	}()
	waitFor(t, 10*time.Second, func() bool {
		return strings.Contains(strings.Join(hls.Paths(), " "), "segment6.ts")
	})
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
		t.Fatalf("SIGINT: %v", err)
	}
	var r result
	select {
	case r = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("download 1-3 не завершився після SIGINT")
	}
	mustExit(t, 1, r.code, r.out, r.errOut)
	lines := jsonLines(t, r.out)
	if len(lines) != 1 {
		t.Fatalf("рядків %d, очікував 1: %q", len(lines), r.out)
	}
	if e := mustFailureLine(t, lines[0], 1); e.Code != i18n.CodeCancelled {
		t.Fatalf("код %q, очікував cancelled", e.Code)
	}
	for _, name := range walkDir(t, dlDir) {
		if strings.Contains(name, ".part") || strings.HasSuffix(name, ".ts") {
			t.Fatalf("після скасування лишився %s", name)
		}
	}
}

// --stall-timeout: жодного байта за поріг — помилка stalled (повтор
// доречний), а не «скасовано», і на диску нічого не лишилося.
func TestDownloadStalled(t *testing.T) {
	_, dlDir, hls := downloadEnv(t, downloadtest.HLSOptions{Segments: 8})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	hls.BlockSegment(2, release)

	started := time.Now()
	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--stall-timeout", "300ms", "--json", "--dir", dlDir)
	mustExit(t, 1, code, out, errOut)
	got := jsonErrorOf(t, out, errOut)
	if got.Code != i18n.CodeStalled {
		t.Fatalf("код %q, очікував stalled: %s", got.Code, errOut)
	}
	mustJSONErrorDetails(t, got, "unknown", true, 0)
	if took := time.Since(started); took > 30*time.Second {
		t.Fatalf("зависання помічено за %v", took)
	}
	for _, name := range walkDir(t, dlDir) {
		if strings.Contains(name, ".part") || strings.HasSuffix(name, ".ts") {
			t.Fatalf("після зависання лишився %s", name)
		}
	}
}

// --progress: JSON-рядки прогресу на stderr, stdout — той самий один об'єкт.
func TestDownloadProgressLines(t *testing.T) {
	_, dlDir, hls := downloadEnv(t, downloadtest.HLSOptions{})
	hls.SlowSegment(1, time.Second)

	code, out, errOut := runCLI(t, "download", fixtureTitleID, "1", "--progress", "--json", "--dir", dlDir)
	mustExit(t, 0, code, out, errOut)
	dec := json.NewDecoder(strings.NewReader(out))
	var res downloadResult
	if err := dec.Decode(&res); err != nil || dec.More() {
		t.Fatalf("stdout = %q, очікував рівно один об'єкт (%v)", out, err)
	}
	if !strings.HasPrefix(out, "{\n  ") {
		t.Fatalf("одна серія друкується з відступами, як і раніше: %q", out)
	}
	lines := jsonLines(t, errOut)
	if len(lines) == 0 {
		t.Fatalf("на stderr жодного рядка прогресу")
	}
	for _, l := range lines {
		var v map[string]map[string]json.RawMessage
		mustJSON(t, l, &v)
		p, ok := v["progress"]
		if !ok || len(v) != 1 {
			t.Fatalf("рядок прогресу %q", l)
		}
		for _, k := range []string{"episode", "bytes", "total", "eta"} {
			if p[k] == nil {
				t.Fatalf("рядок прогресу без %q: %s", k, l)
			}
		}
		if string(p["episode"]) != "1" {
			t.Fatalf("рядок прогресу не тієї серії: %s", l)
		}
	}
}

// Тротлінг рядків --progress: перший — одразу, далі не частіше за 5 с.
func TestProgressThrottle(t *testing.T) {
	now := time.Unix(1000, 0)
	th := progressThrottle{every: 5 * time.Second, now: func() time.Time { return now }}
	steps := []struct {
		advance time.Duration
		want    bool
	}{
		{0, true},
		{time.Second, false},
		{3999 * time.Millisecond, false},
		{time.Millisecond, true},
		{4 * time.Second, false},
		{time.Second, true},
	}
	for i, s := range steps {
		now = now.Add(s.advance)
		if got := th.allow(); got != s.want {
			t.Fatalf("крок %d: allow = %v, want %v", i, got, s.want)
		}
	}
}

// progressReporter пише лише знімки Running і лише крізь тротлінг.
func TestProgressReporterWritesRunningOnly(t *testing.T) {
	var buf strings.Builder
	saved := stderr
	stderr = &buf
	defer func() { stderr = saved }()

	now := time.Unix(1000, 0)
	r := &progressReporter{throttle: progressThrottle{every: 5 * time.Second, now: func() time.Time { return now }}}
	r.emit(download.Progress{Episode: 3, State: download.StateResolving})
	r.emit(download.Progress{Episode: 3, State: download.StateRunning, Bytes: 10, Total: 100, ETA: 1600 * time.Millisecond})
	r.emit(download.Progress{Episode: 3, State: download.StateRunning, Bytes: 20})
	now = now.Add(5 * time.Second)
	r.emit(download.Progress{Episode: 4, State: download.StateRunning, Bytes: 5})
	want := `{"progress":{"episode":3,"bytes":10,"total":100,"eta":2}}` + "\n" +
		`{"progress":{"episode":4,"bytes":5,"total":0,"eta":0}}` + "\n"
	if buf.String() != want {
		t.Fatalf("stderr = %q, want %q", buf.String(), want)
	}
	var off *progressReporter
	off.emit(download.Progress{State: download.StateRunning}) // nil — вимкнено, без паніки
}

// Помилки вжитку нових прапорців — код 2 ще до мережі.
func TestDownloadFlagUsage(t *testing.T) {
	cliEnv(t)
	for _, args := range [][]string{
		{"download", fixtureTitleID, "1", "--stall-timeout", "x"},
		{"download", fixtureTitleID, "1", "--stall-timeout", "-1s"},
		{"download", fixtureTitleID, "1", "--stall-timeout=-5m"},
		{"download", fixtureTitleID, "1", "--stall-timeout"},
		{"download", fixtureTitleID, "1", "--stall-timeout", "--json"},
		{"download", fixtureTitleID, "1", "--stall-timeout="},
	} {
		code, out, errOut := runCLI(t, args...)
		if code != 2 {
			t.Fatalf("%v = %d, want 2\nstdout: %s\nstderr: %s", args, code, out, errOut)
		}
	}
}
