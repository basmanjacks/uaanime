package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/basmanjacks/uaanime/internal/download"
	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/playback"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/store"
)

// downloadResult — що команда друкує під --json про збережену серію (одна
// серія — один об'єкт, діапазон — компактний рядок на серію): що збережено
// (те саме, що пишеться в sidecar) і скільки це зайняло.
type downloadResult struct {
	Path    string  `json:"path"`
	Bytes   int64   `json:"bytes"`
	Height  int     `json:"height"`
	Seconds float64 `json:"seconds"`
	// ID — title-id у формі, яку приймають інші команди (anitube:<слаг>).
	ID      string        `json:"id"`
	Episode int           `json:"episode"`
	Studio  string        `json:"studio"`
	Kind    provider.Kind `json:"kind"`
}

// planTimeout — скільки чекаємо на резолюцію з планом при перевірці --quality.
// Стільки ж, скільки решта команд дає провайдеру (main.go:260).
const planTimeout = 60 * time.Second

// nameTimeout — скільки чекаємо на назву тайтлу. Менше за решту запитів:
// без назви завантаження все одно піде, лише папка буде зі слагом.
const nameTimeout = 20 * time.Second

// downloadStallTimeout — типовий --stall-timeout headless download: стільки
// завдання може не отримати жодного байта, перш ніж упасти зі stalled.
const downloadStallTimeout = 10 * time.Minute

// errDownloadCancelled — Ctrl+C, SIGTERM або завдання, що зникло зі знімка.
// Друкується рівно як колишній a.fail(CodeCancelled, MsgDownloadCancelled).
var errDownloadCancelled = &commandError{code: i18n.CodeCancelled, text: i18n.MsgDownloadCancelled, err: errs.ErrCancelled}

// downloadSession — те, що download готує один раз на команду: папку, назву й
// метадані тайтлу, рушій, Fetcher і одну чергу на всі серії діапазону.
type downloadSession struct {
	// ctx — сигнальний контекст команди: єдина причина зупинитися — Ctrl+C.
	ctx      context.Context
	ref      provider.TitleRef
	dir      string
	meta     download.TitleMeta
	eng      *playback.Engine
	f        *httpx.Fetcher
	mgr      *download.Manager
	opt      options
	stall    time.Duration
	progress *progressReporter
}

// cmdDownload зберігає серію (або діапазон first..last) на диск. Власний
// контекст із сигналами, а не 60-секундний ctx команд: гігабайтна серія
// качається довше за будь-який розумний тайм-аут, і єдина причина припинити —
// Ctrl+C.
func (a *app) cmdDownload(id string, first, last int, isRange bool, opt options) int {
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, code := a.newDownloadSession(sigCtx, id, isRange, opt)
	if s == nil {
		return code
	}
	defer s.mgr.Close()
	if isRange {
		return a.downloadRange(s, first, last)
	}
	res, err := a.downloadEpisode(s, first)
	if err != nil {
		a.printCommandError(err)
		return 1
	}
	if a.json {
		return printJSON(res)
	}
	outf(i18n.MsgDownloadDone+"\n", res.Path)
	return 0
}

// newDownloadSession — пролог команди. nil означає, що помилку вже надруковано
// і code — код виходу. Перевірка --layout auto стоїть раніше за будь-яку
// мережу; діапазон ще й читає сторінку тайтлу один раз на всі серії.
func (a *app) newDownloadSession(sigCtx context.Context, id string, isRange bool, opt options) (*downloadSession, int) {
	ref, ok := a.refFromID(id)
	if !ok {
		return nil, 2
	}
	dir, ok := downloadTargetDir(opt.dir, a.cfg.DownloadDir)
	if !ok {
		return nil, usageError(a.json)
	}
	if opt.layout == download.LayoutAuto {
		if _, err := download.AutoLayout(dir, ref); err != nil {
			a.printCommandError(err)
			return nil, 1
		}
	}
	// Назва потрібна до зняття підказок, а Info доповнює marker тим самим запитом.
	meta := download.MarkerMeta(dir, ref)
	if ref.Name == "" {
		if t := a.lib.TitleByRef(ref); t != nil {
			ref.Name = t.Name
		}
	}
	nameCtx, cancelName := context.WithTimeout(sigCtx, nameTimeout)
	if informer, ok := a.provider.(provider.Informer); ok {
		if ref.Name == "" || meta.OriginalName == "" || meta.Year == 0 {
			if info, err := informer.Info(nameCtx, ref); err == nil {
				if ref.Name == "" {
					ref.Name = info.Name
				}
				if meta.OriginalName == "" {
					meta.OriginalName = info.OriginalName
				}
				if meta.Year == 0 {
					meta.Year = info.Year
				}
			}
		}
	} else if namer, ok := a.provider.(provider.Namer); ok && ref.Name == "" {
		if name, err := namer.TitleName(nameCtx, ref); err == nil {
			ref.Name = name
		}
	}
	cancelName()

	eng := a.engineWithoutPlayer()
	if isRange {
		// Одна сторінка тайтлу на весь діапазон, як у --dry-run. Після
		// sourcesTTL довгий діапазон просто перечитає її для наступної серії.
		primeCtx, cancelPrime := context.WithTimeout(sigCtx, planTimeout)
		err := eng.PrimeSources(primeCtx, ref)
		cancelPrime()
		if err != nil {
			a.printCommandError(err)
			return nil, 1
		}
	}
	stall := downloadStallTimeout
	if opt.stallSet {
		stall = opt.stallTimeout
	}
	f := download.NewFetcher(a.rt)
	return &downloadSession{
		ctx:      sigCtx,
		ref:      ref,
		dir:      dir,
		meta:     meta,
		eng:      eng,
		f:        f,
		mgr:      download.NewManager(f),
		opt:      opt,
		stall:    stall,
		progress: newProgressReporter(opt.progress),
	}, 0
}

// downloadEpisode — одна серія від вибору релізу до файла на диску. Нічого не
// друкує, крім прогресу: результат чи помилку показує викликач. Підказки
// знімаються з Lib тут, послідовно (правило 10), а потоки резолвляться перед
// самим завданням цієї серії — URL потоків не кешуються (правило 5).
func (a *app) downloadEpisode(s *downloadSession, ep int) (downloadResult, error) {
	eng, ref := s.eng, s.ref
	hints := eng.ResolveHints(ref, ep)
	// NoLocal: завантажувач іде по потоки навіть тоді, коли серія вже лежить
	// на диску — інакше після збереженого 720p не можна було б узяти 1080p.
	hints.NoLocal = true
	// --studio/--kind звужують вибір; без них — чинний Pick. Фільтр лишається
	// й для резолюції в черзі: мертвий запитаний реліз — release_unavailable.
	hints.Filter = s.opt.release
	// Автоматичний вибір завершується до черги. Далі свіжі потоки шукаються
	// лише для цієї пари, незалежно від змін переваг і працездатності хостів.
	selectCtx, cancelSelect := context.WithTimeout(s.ctx, planTimeout)
	selected, err := eng.ResolveWith(selectCtx, ref, ep, hints, nil)
	cancelSelect()
	if err != nil {
		return downloadResult{}, err
	}
	hints.Release = provider.Release{Studio: selected.Source.Studio, Kind: selected.Source.Kind}
	resolve := func(ctx context.Context) (download.Target, error) {
		res, err := eng.ResolveWith(ctx, ref, ep, hints, nil)
		if err != nil {
			return download.Target{}, err
		}
		return download.Target{
			Streams:    res.Streams,
			Alternates: eng.AlternateStreams(ctx, ref, ep, res),
			Studio:     res.Source.Studio,
			Kind:       res.Source.Kind,
			Name:       res.Name,
		}, nil
	}

	if s.opt.quality > 0 {
		if err := checkQuality(s.ctx, s.f, resolve, s.opt.quality); err != nil {
			return downloadResult{}, err
		}
	}

	jobID, err := s.mgr.Enqueue(download.Job{
		Ref:          ref,
		Episode:      ep,
		Release:      hints.Release,
		Height:       s.opt.quality,
		Dir:          s.dir,
		Layout:       s.opt.layout,
		Meta:         s.meta,
		Resolve:      resolve,
		StallTimeout: s.stall,
	})
	if err != nil {
		return downloadResult{}, err
	}
	return a.watchDownload(s.ctx, s.mgr, jobID, s.progress)
}

// rangeFailure — рядок серії діапазону, що не вдалася (--json).
type rangeFailure struct {
	ID      string        `json:"id"`
	Episode int           `json:"episode"`
	Error   jsonErrorBody `json:"error"`
}

// downloadRange качає серії first..last по черзі, друкуючи кожну одразу по
// завершенні. Без --keep-going зупиняється на першій невдалій; Ctrl+C
// зупиняє завжди. Код 0 — лише коли вдалися всі.
func (a *app) downloadRange(s *downloadSession, first, last int) int {
	code := 0
	for ep := first; ep <= last; ep++ {
		res, err := a.downloadEpisode(s, ep)
		if err == nil {
			if a.json {
				code = max(code, printJSONLine(res))
			} else {
				outf(i18n.MsgDownloadDone+"\n", res.Path)
			}
			continue
		}
		code = 1
		cancelled := s.ctx.Err() != nil
		if cancelled {
			// Хоч би на якому кроці серію перервав сигнал — це скасування.
			err = errDownloadCancelled
		}
		body := errorBody(err, a.debug)
		if a.json {
			printJSONLine(rangeFailure{ID: titleID(s.ref), Episode: ep, Error: body})
		} else {
			errf(i18n.MsgDownloadEpisodeFailed+"\n", ep, body.Message)
		}
		if cancelled || !s.opt.keepGoing {
			break
		}
	}
	return code
}

// printJSONLine — один компактний JSON-рядок на stdout (рядок діапазону).
func printJSONLine(v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		errln(i18n.ErrorText(err))
		return 1
	}
	return 0
}

// dryRunQuality — один рядок відповіді `download --dry-run`.
type dryRunQuality struct {
	Height int   `json:"height"`
	Bytes  int64 `json:"bytes"`
	Exact  bool  `json:"exact"`
}

// dryRunResult — що взяло б завантаження серії: реліз і якості плану за
// спаданням; перша — та, яку бере `download` без --quality. У діапазоні
// серія, що не вдалася, несе Error замість релізу і якостей.
type dryRunResult struct {
	ID        string          `json:"id"`
	Episode   int             `json:"episode"`
	Studio    string          `json:"studio,omitempty"`
	Kind      provider.Kind   `json:"kind,omitempty"`
	Qualities []dryRunQuality `json:"qualities,omitempty"`
	Error     *jsonErrorBody  `json:"error,omitempty"`

	err error
}

// dryRunWorkers — скільки серій діапазону перевіряються одночасно. Сайт
// тайтлу питається один раз (PrimeSources); паралельно йдуть лише плеєри.
const dryRunWorkers = 4

// maxRangeSpan — найбільший діапазон серій одного запуску (download і
// download --dry-run).
const maxRangeSpan = 200

// cmdDownloadDryRun — `download <id> N|N-M --dry-run`: той самий вибір релізу
// і план (усі хости релізу), що й справжнє завантаження, але нічого не пише,
// не створює теку й не ставить у чергу; --dir, --quality, --layout
// ігноруються. Одна серія — один об'єкт і код 1 на помилку; діапазон — масив
// з помилками окремих серій усередині і код 0, якщо сайт тайтлу відповів.
func (a *app) cmdDownloadDryRun(id string, first, last int, isRange bool, opt options) int {
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ref, ok := a.refFromID(id)
	if !ok {
		return 2
	}
	n := last - first + 1
	ctx, cancel := context.WithTimeout(sigCtx, planTimeout*time.Duration(1+(n-1)/dryRunWorkers))
	defer cancel()

	eng := a.engineWithoutPlayer()
	if isRange {
		// Одна сторінка тайтлу на весь діапазон: по запиту на серію сайт
		// відповідає 429 уже на кількох паралельних.
		if err := eng.PrimeSources(ctx, ref); err != nil {
			a.printCommandError(err)
			return 1
		}
	}
	hints := make([]playback.Hints, n)
	for i := range hints { // ResolveHints читає Lib — лише послідовно (правило 10)
		h := eng.ResolveHints(ref, first+i)
		h.NoLocal = true
		h.Filter = opt.release
		hints[i] = h
	}
	f := download.NewFetcher(a.rt)
	results := make([]dryRunResult, n)
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < min(dryRunWorkers, n); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				results[i] = dryRunEpisode(ctx, eng, f, ref, first+i, hints[i], a.debug)
			}
		}()
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	if !isRange {
		r := results[0]
		if r.err != nil {
			a.printCommandError(r.err)
			return 1
		}
		if a.json {
			return printJSON(r)
		}
		printDryRunLines(r)
		return 0
	}
	if a.json {
		return printJSON(results)
	}
	for _, r := range results {
		outf(i18n.MsgDownloadDryRunEpisode+"\n", r.Episode)
		if r.err != nil {
			outf("  %s\n", r.Error.Message)
			continue
		}
		printDryRunLines(r)
	}
	return 0
}

func printDryRunLines(r dryRunResult) {
	for _, q := range r.Qualities {
		outf(i18n.MsgDownloadDryRunLine+"\n", i18n.QualityLabel(q.Height), i18n.QualitySize(q.Bytes, q.Exact))
	}
}

// dryRunEpisode — вибір релізу й план однієї серії. async-safe: підказки
// зняті з Lib заздалегідь.
func dryRunEpisode(ctx context.Context, eng *playback.Engine, f *httpx.Fetcher, ref provider.TitleRef, ep int, h playback.Hints, debug bool) dryRunResult {
	out := dryRunResult{ID: titleID(ref), Episode: ep}
	fail := func(err error) dryRunResult {
		out.err = err
		body := errorBody(err, debug)
		out.Error = &body
		return out
	}
	selected, err := eng.ResolveWith(ctx, ref, ep, h, nil)
	if err != nil {
		return fail(err)
	}
	target := download.Target{
		Streams:    selected.Streams,
		Alternates: eng.AlternateStreams(ctx, ref, ep, selected),
	}
	plan, err := download.BuildBestPlan(ctx, f, target.Groups(), 0)
	if err != nil {
		return fail(err)
	}
	out.Studio, out.Kind = selected.Source.Studio, selected.Source.Kind
	out.Qualities = make([]dryRunQuality, 0, len(plan.Qualities))
	for _, q := range plan.Qualities {
		out.Qualities = append(out.Qualities, dryRunQuality{Height: q.Height, Bytes: q.Bytes, Exact: q.Exact})
	}
	return out
}

// checkQuality відмовляє ще до черги, якщо просять якість, якої в релізі
// немає: інакше Plan.Pick мовчки віддав би найближчу, і людина отримала б
// 1080p замість проханих 4320p, навіть не дізнавшись про підміну.
// Резолюція тут не змарнована: job стартує з того самого мемо джерел.
func checkQuality(ctx context.Context, f *httpx.Fetcher, resolve download.ResolveFunc, height int) error {
	planCtx, cancel := context.WithTimeout(ctx, planTimeout)
	defer cancel()
	target, err := resolve(planCtx)
	if err != nil {
		return err
	}
	plan, err := download.BuildBestPlan(planCtx, f, target.Groups(), height)
	if err != nil {
		return err
	}
	heights := plan.Heights()
	if slices.Contains(heights, height) {
		return nil
	}
	labels := make([]string, 0, len(heights))
	for _, h := range heights {
		labels = append(labels, i18n.QualityLabel(h))
	}
	return &commandError{
		code: i18n.CodeQualityMissing,
		text: fmt.Sprintf(i18n.MsgDownloadQualityMissing, height, strings.Join(labels, ", ")),
		err:  errs.ErrQualityMissing,
	}
}

// watchDownload веде завдання до термінального стану і повертає результат
// або помилку, нічого не друкуючи, крім прогресу. Стан читається зі
// Snapshot, а канал подій лише будить: так загублений сигнал (ємність 1)
// нічого не ламає, а тикер однаково перемальовує рядок прогресу.
func (a *app) watchDownload(ctx context.Context, mgr *download.Manager, jobID int64, progress *progressReporter) (downloadResult, error) {
	pr := newProgressPrinter(a.json)
	events := mgr.Events()
	tick := time.NewTicker(redrawEvery)
	defer tick.Stop()
	started := time.Now()

	for {
		p, ok := jobProgress(mgr, jobID)
		switch {
		case !ok:
			// Завдання зникло зі знімка — такого не буває без Forget, якого
			// в CLI немає, але мовчки крутитися вічно гірше за чесний вихід.
			pr.clear()
			return downloadResult{}, errDownloadCancelled
		case p.State == download.StateDone:
			pr.clear()
			return downloadResult{
				Path:    p.Path,
				Bytes:   p.Bytes,
				Height:  p.Height,
				Seconds: roundSeconds(time.Since(started)),
				ID:      titleID(p.Ref),
				Episode: p.Episode,
				Studio:  p.Release.Studio,
				Kind:    p.Release.Kind,
			}, nil
		case p.State == download.StateCancelled:
			pr.clear()
			return downloadResult{}, errDownloadCancelled
		case p.State == download.StateFailed:
			pr.clear()
			return downloadResult{}, p.Err
		}
		pr.print(p)
		progress.emit(p)

		select {
		case <-events:
		case <-tick.C:
		case <-ctx.Done():
			// Close скасовує активне завдання і ЧЕКАЄ, доки воно прибере .part:
			// після Ctrl+C на диску не лишається ані огризка, ані плейсхолдера.
			pr.clear()
			mgr.Close()
			return downloadResult{}, errDownloadCancelled
		}
	}
}

func jobProgress(mgr *download.Manager, id int64) (download.Progress, bool) {
	for _, p := range mgr.Snapshot() {
		if p.ID == id {
			return p, true
		}
	}
	return download.Progress{}, false
}

func roundSeconds(d time.Duration) float64 {
	return math.Round(d.Seconds()*100) / 100
}

// downloadTargetDir обирає папку: --dir важливіший за налаштування. Шлях із
// командного рядка мусить бути абсолютним — відносний означав би, що та сама
// команда з іншого каталогу кладе гігабайти в інше місце.
func downloadTargetDir(flag, configured string) (string, bool) {
	if flag == "" {
		return configured, configured != ""
	}
	dir := filepath.Clean(store.ExpandHome(flag))
	if !filepath.IsAbs(dir) {
		return "", false
	}
	return dir, true
}

const (
	// redrawEvery — крок перемальовки рядка в терміналі (4 рази на секунду).
	redrawEvery = 250 * time.Millisecond
	// logEvery — крок того самого рядка, коли вивід іде в файл чи в пайп:
	// там кожен рядок лишається назавжди, тож частіше — це сміття в логах.
	logEvery = 5 * time.Second
)

// progressPrinter друкує прогрес одним рядком. У терміналі рядок
// переписується через \r; у пайпі — дописується новий раз на п'ять секунд,
// бо \r у файлі перетворює лог на кашу. Під --json мовчить зовсім: stdout
// належить JSON-результатам (об'єкт серії або рядки діапазону).
type progressPrinter struct {
	quiet bool
	tty   bool
	last  time.Time
	width int // довжина попереднього рядка, щоб затерти його хвіст
}

func newProgressPrinter(jsonOut bool) *progressPrinter {
	return &progressPrinter{quiet: jsonOut, tty: stdoutIsTTY()}
}

func (p *progressPrinter) print(pr download.Progress) {
	if p.quiet || pr.State != download.StateRunning {
		return
	}
	every := logEvery
	if p.tty {
		every = redrawEvery
	}
	if !p.last.IsZero() && time.Since(p.last) < every {
		return
	}
	p.last = time.Now()
	line := progressLine(pr)
	if !p.tty {
		outln(line)
		return
	}
	pad := ""
	if n := p.width - len([]rune(line)); n > 0 {
		pad = strings.Repeat(" ", n)
	}
	p.width = len([]rune(line))
	outf("\r%s%s", line, pad)
}

// clear прибирає недописаний рядок прогресу, щоб фінальне повідомлення не
// приклеїлося до його хвоста.
func (p *progressPrinter) clear() {
	if p.quiet || !p.tty || p.width == 0 {
		return
	}
	outf("\r%s\r", strings.Repeat(" ", p.width))
	p.width = 0
}

// progressEvery — найчастіший крок рядків --progress: і в одній серії, і на
// весь діапазон разом.
const progressEvery = 5 * time.Second

// progressThrottle пропускає першу подію одразу, а далі — не частіше за every.
// Годинник підставний, щоб тест не спав п'ять секунд.
type progressThrottle struct {
	every time.Duration
	now   func() time.Time
	last  time.Time
}

func (t *progressThrottle) allow() bool {
	now := t.now()
	if !t.last.IsZero() && now.Sub(t.last) < t.every {
		return false
	}
	t.last = now
	return true
}

// progressJSON — рядок --progress на stderr. Усі чотири ключі є завжди:
// total 0 — розмір невідомий, eta 0 — час невідомий (секунди, округлені).
type progressJSON struct {
	Progress struct {
		Episode int   `json:"episode"`
		Bytes   int64 `json:"bytes"`
		Total   int64 `json:"total"`
		ETA     int64 `json:"eta"`
	} `json:"progress"`
}

// progressReporter — --progress: компактні JSON-рядки на stderr для знімків
// Running. nil — прапорця немає, emit нічого не робить. Пише лише з циклу
// watchDownload, тож синхронізація не потрібна.
type progressReporter struct {
	throttle progressThrottle
}

func newProgressReporter(on bool) *progressReporter {
	if !on {
		return nil
	}
	return &progressReporter{throttle: progressThrottle{every: progressEvery, now: time.Now}}
}

func (r *progressReporter) emit(p download.Progress) {
	if r == nil || p.State != download.StateRunning || !r.throttle.allow() {
		return
	}
	var line progressJSON
	line.Progress.Episode = p.Episode
	line.Progress.Bytes = p.Bytes
	line.Progress.Total = max(p.Total, 0)
	if p.ETA > 0 {
		line.Progress.ETA = int64(math.Round(p.ETA.Seconds()))
	}
	enc := json.NewEncoder(stderr)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(line)
}

func progressLine(p download.Progress) string {
	total := "?"
	percent := 0
	if p.Total > 0 {
		total = i18n.Bytes(p.Total)
		percent = int(float64(p.Bytes) / float64(p.Total) * 100)
		percent = min(percent, 100)
	}
	eta := "—"
	if p.ETA > 0 {
		if s := i18n.HumanDuration(p.ETA.Seconds()); s != "" {
			eta = s
		}
	}
	return fmt.Sprintf(i18n.MsgDownloadProgress,
		p.Episode, i18n.QualityLabel(p.Height), percent,
		i18n.Bytes(p.Bytes), total, i18n.Bytes(int64(p.BytesPerSec)), eta)
}

// stdoutIsTTY — чи пише команда просто в термінал. Перевірка йде по
// os.Stdout, тому вона правдива лише поки stdout не підмінено: тести
// збирають вивід у буфер, і \r-перемальовка в ньому була б нечитабельною.
func stdoutIsTTY() bool {
	if stdout != os.Stdout {
		return false
	}
	fi, _ := os.Stdout.Stat()
	return fi != nil && fi.Mode()&os.ModeCharDevice != 0
}
