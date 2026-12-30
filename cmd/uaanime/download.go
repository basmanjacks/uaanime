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

	// replace — серію зберігали із заміною; тоді вивід доповнює replaceResult.
	replace    bool
	replaced   []string
	trashID    string
	replaceErr error
}

// replaceResult — вивід download --replace і upgrade: звичайні поля плюс що
// пішло в кошик. Без заміни цих ключів немає — старий вивід не змінюється.
type replaceResult struct {
	downloadResult
	Replaced []string `json:"replaced"`
	TrashID  string   `json:"trash_id"`
	// ReplaceError — нову версію збережено, а стара лишилася поруч.
	ReplaceError *jsonErrorBody `json:"replace_error,omitempty"`
}

// printSaved друкує збережену серію: об'єктом, рядком пакета чи текстом. Код 1 —
// коли стару версію прибрати не вдалося.
func (a *app) printSaved(res downloadResult, line bool) int {
	code := 0
	var out any = res
	if res.replace {
		full := replaceResult{downloadResult: res, Replaced: append([]string{}, res.replaced...), TrashID: res.trashID}
		if res.replaceErr != nil {
			body := errorBody(res.replaceErr, a.debug)
			full.ReplaceError = &body
			code = 1
		}
		out = full
	}
	if a.json {
		if line {
			return max(code, printJSONLine(out))
		}
		return max(code, printJSON(out))
	}
	outf(i18n.MsgDownloadDone+"\n", res.Path)
	if len(res.replaced) > 0 {
		outf(i18n.MsgReplaced+"\n", len(res.replaced), res.trashID)
	}
	if res.replaceErr != nil {
		errf(i18n.MsgReplaceFailed+"\n", i18n.ErrorTextWithDebug(res.replaceErr, a.debug))
	}
	return code
}

// episodeRequest — що взяти для однієї серії і що зробити зі старими файлами.
type episodeRequest struct {
	filter  playback.ReleaseFilter
	release provider.Release
	quality int
	// upTo — quality не точна, а стеля: береться найвища не вище за неї.
	upTo bool
	mode download.ReplaceMode
}

// request — запит команди download: однаковий для всіх серій.
func (s *downloadSession) request() episodeRequest {
	req := episodeRequest{filter: s.opt.release, quality: s.opt.quality}
	if s.opt.replace {
		req.mode = download.ReplaceEpisode
	}
	return req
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
	film     bool
	dir      string
	meta     download.TitleMeta
	eng      *playback.Engine
	f        *httpx.Fetcher
	mgr      *download.Manager
	opt      options
	stall    time.Duration
	progress *progressReporter
	probe    download.ProbeFunc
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
	return a.downloadSingle(s, first, s.request())
}

// downloadSingle — одна серія: об'єкт на stdout або помилка на stderr.
func (a *app) downloadSingle(s *downloadSession, ep int, req episodeRequest) int {
	res, err := a.downloadEpisode(s, ep, req)
	if err != nil {
		a.printCommandError(err)
		return 1
	}
	return a.printSaved(res, false)
}

// newDownloadSession — пролог команди. nil означає, що помилку вже надруковано
// і code — код виходу. Перевірка --layout auto стоїть раніше за будь-яку
// мережу; діапазон ще й читає сторінку тайтлу один раз на всі серії.
func (a *app) newDownloadSession(sigCtx context.Context, id string, isRange bool, opt options) (*downloadSession, int) {
	ref, ok := a.refFromID(id)
	if !ok {
		return nil, 2
	}
	film := a.provider.IsFilm(ref)
	dir, ok := a.targetDir(opt, film)
	if !ok {
		return nil, usageError(a.json)
	}
	if opt.layout == download.LayoutAuto && !film {
		if _, err := download.AutoLayout(dir, ref); err != nil {
			a.printCommandError(err)
			return nil, 1
		}
	}
	if opt.replace {
		// Замінюємо те, що вже має назву на диску: збій сайту чи нова назва на
		// ньому не мають перейменовувати серії посеред сезону.
		if saved := download.Index(dir)[download.RefKey(ref)].Ref.Name; saved != "" {
			ref.Name = saved
		}
	}
	// Назва потрібна до зняття підказок, а Info доповнює marker тим самим запитом.
	meta := download.MarkerMeta(dir, ref)
	nameCtx, cancelName := context.WithTimeout(sigCtx, nameTimeout)
	if ref.Name == "" || meta.OriginalName == "" || meta.Year == 0 {
		if info, err := a.provider.Info(nameCtx, ref); err == nil {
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
		film:     film,
		dir:      dir,
		meta:     meta,
		eng:      eng,
		f:        f,
		mgr:      download.NewManager(f),
		opt:      opt,
		stall:    stall,
		progress: newProgressReporter(opt.progress),
		probe:    mediaProbe(),
	}, 0
}

// downloadEpisode — одна серія від вибору релізу до файла на диску. Нічого не
// друкує, крім прогресу: результат чи помилку показує викликач. Підказки
// знімаються з Lib тут, послідовно (правило 10), а потоки резолвляться перед
// самим завданням цієї серії — URL потоків не кешуються (правило 5).
func (a *app) downloadEpisode(s *downloadSession, ep int, req episodeRequest) (downloadResult, error) {
	if req.mode != download.ReplaceNone {
		if err := download.CheckReplace(s.dir, s.ref, ep); err != nil {
			return downloadResult{}, err
		}
	}
	hints, resolve, err := s.selectRelease(ep, req)
	if err != nil {
		return downloadResult{}, err
	}
	quality := req.quality
	switch {
	case req.upTo:
		if quality, err = bestQuality(s.ctx, s.f, resolve, req.quality); err != nil {
			return downloadResult{}, err
		}
		if err := s.wouldReplace(ep, req.mode, hints.Release, quality); err != nil {
			return downloadResult{}, err
		}
	case quality > 0:
		if err := checkQuality(s.ctx, s.f, resolve, quality); err != nil {
			return downloadResult{}, err
		}
	}

	jobID, err := s.mgr.Enqueue(download.Job{
		Ref:          s.ref,
		Episode:      ep,
		Release:      hints.Release,
		Height:       quality,
		Dir:          s.dir,
		Film:         s.film,
		Layout:       s.opt.layout,
		Meta:         s.meta,
		Resolve:      resolve,
		StallTimeout: s.stall,
		Replace:      req.mode,
		Probe:        s.probe,
	})
	if err != nil {
		return downloadResult{}, err
	}
	res, err := a.watchDownload(s.ctx, s.mgr, jobID, s.progress)
	res.replace = req.mode != download.ReplaceNone
	return res, err
}

// wouldReplace — помилка, якщо серію, збережену як release у height, немає на
// що міняти.
func (s *downloadSession) wouldReplace(ep int, mode download.ReplaceMode, release provider.Release, height int) error {
	_, err := download.ReplaceTargets(s.dir, s.ref, mode, download.Sidecar{Episode: ep, Studio: release.Studio, Kind: release.Kind, Height: height})
	return err
}

// selectRelease обирає реліз серії й повертає підказки з ним і резолюцію, яка
// щоразу шукає свіжі потоки саме цього релізу.
func (s *downloadSession) selectRelease(ep int, req episodeRequest) (playback.Hints, download.ResolveFunc, error) {
	eng, ref := s.eng, s.ref
	hints := eng.ResolveHints(ref, ep)
	// NoLocal: завантажувач іде по потоки навіть тоді, коли серія вже лежить
	// на диску — інакше після збереженого 720p не можна було б узяти 1080p.
	hints.NoLocal = true
	// --studio/--kind звужують вибір; без них — чинний Pick. Фільтр лишається
	// й для резолюції в черзі: мертвий запитаний реліз — release_unavailable.
	hints.Filter = req.filter
	hints.Release = req.release
	// Автоматичний вибір завершується до черги. Далі свіжі потоки шукаються
	// лише для цієї пари, незалежно від змін переваг і працездатності хостів.
	selectCtx, cancelSelect := context.WithTimeout(s.ctx, planTimeout)
	selected, err := eng.ResolveWith(selectCtx, ref, ep, hints, nil)
	cancelSelect()
	if err != nil {
		return hints, nil, err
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

	return hints, resolve, nil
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
		res, err := a.downloadEpisode(s, ep, s.request())
		if err == nil {
			code = max(code, a.printSaved(res, true))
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
			errf(i18n.MsgDownloadEpisodeFailed+"\n", i18n.EpisodeLabel(s.film, ep), body.Message)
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
	// Replaces — лише з --replace: файли, які пішли б у кошик.
	Replaces *[]string      `json:"replaces,omitempty"`
	Error    *jsonErrorBody `json:"error,omitempty"`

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
	dir := ""
	if opt.replace {
		if dir, ok = a.targetDir(opt, a.provider.IsFilm(ref)); !ok {
			return usageError(a.json)
		}
		if saved := download.Index(dir)[download.RefKey(ref)].Ref.Name; saved != "" {
			ref.Name = saved // та сама назва, що й у справжній заміні
		}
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
				if opt.replace && results[i].err == nil {
					results[i].addReplaces(dir, ref, opt.quality, a.debug)
				}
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
		outf(i18n.MsgDownloadDryRunEpisode+"\n", i18n.EpisodeLabel(a.provider.IsFilm(ref), r.Episode))
		if r.err != nil {
			outf("  %s\n", r.Error.Message)
			continue
		}
		printDryRunLines(r)
	}
	return 0
}

// addReplaces доповнює відповідь --dry-run --replace тим, що пішло б у кошик,
// або помилкою, з якою заміна відмовила б.
func (r *dryRunResult) addReplaces(dir string, ref provider.TitleRef, quality int, debug bool) {
	if quality == 0 {
		quality = r.Qualities[0].Height
	}
	err := download.CheckReplace(dir, ref, r.Episode)
	var old []string
	if err == nil {
		old, err = download.ReplaceTargets(dir, ref, download.ReplaceEpisode,
			download.Sidecar{Episode: r.Episode, Studio: r.Studio, Kind: r.Kind, Height: quality})
	}
	if err != nil {
		body := errorBody(err, debug)
		r.err, r.Error = err, &body
		return
	}
	r.Replaces = &old
}

func printDryRunLines(r dryRunResult) {
	for _, q := range r.Qualities {
		outf(i18n.MsgDownloadDryRunLine+"\n", i18n.QualityLabel(q.Height), i18n.QualitySize(q.Bytes, q.Exact))
	}
	if r.Replaces != nil {
		for _, path := range *r.Replaces {
			outf(i18n.MsgWouldReplace+"\n", path)
		}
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

// bestQuality — найвища якість релізу, не вища за limit, з усіх його хостів.
func bestQuality(ctx context.Context, f *httpx.Fetcher, resolve download.ResolveFunc, limit int) (int, error) {
	planCtx, cancel := context.WithTimeout(ctx, planTimeout)
	defer cancel()
	target, err := resolve(planCtx)
	if err != nil {
		return 0, err
	}
	best, planned := 0, false
	var firstErr error
	for _, streams := range target.Groups() {
		plan, err := download.BuildPlan(planCtx, f, streams)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		planned = true
		for _, h := range plan.Heights() {
			if h <= limit {
				best = max(best, h)
			}
		}
	}
	if !planned {
		return 0, firstErr
	}
	if best == 0 {
		return 0, fmt.Errorf("до %dp нічого немає: %w", limit, errs.ErrNoBetterQuality)
	}
	return best, nil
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

				replaced:   p.Replaced,
				trashID:    p.TrashID,
				replaceErr: p.ReplaceErr,
			}, nil
		case p.State == download.StateCancelled:
			pr.clear()
			return downloadResult{}, errDownloadCancelled
		case p.State == download.StateFailed:
			pr.clear()
			return downloadResult{}, p.Err
		}
		pr.print(i18n.EpisodeLabel(a.provider.IsFilm(p.Ref), p.Episode), p)
		progress.emit(p)

		select {
		case <-events:
		case <-tick.C:
		case <-ctx.Done():
			// Close скасовує активне завдання і ЧЕКАЄ, доки воно прибере .part:
			// після Ctrl+C на диску не лишається ані огризка, ані плейсхолдера.
			pr.clear()
			mgr.Close()
			// Файл міг стати на місце тієї ж миті, коли натиснули Ctrl+C: тоді
			// «скасовано» було б неправдою, а заміна вже відбулася.
			if p, ok := jobProgress(mgr, jobID); ok && p.State == download.StateDone {
				continue
			}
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

// targetDir — папка команди: --dir, інакше налаштована для фільмів чи для аніме.
func (a *app) targetDir(opt options, film bool) (string, bool) {
	return downloadTargetDir(opt.dir, a.cfg.DirFor(film))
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

func (p *progressPrinter) print(label string, pr download.Progress) {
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
	line := progressLine(label, pr)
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

func progressLine(label string, p download.Progress) string {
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
		label, i18n.QualityLabel(p.Height), percent,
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
