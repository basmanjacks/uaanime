package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/basmanjacks/uaanime/internal/download"
	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/playback"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// upgradePreview — рядок `upgrade --dry-run`: що взяли б і що пішло б у кошик.
type upgradePreview struct {
	ID       string        `json:"id"`
	Episode  int           `json:"episode"`
	Studio   string        `json:"studio"`
	Kind     provider.Kind `json:"kind"`
	Height   int           `json:"height"`
	Replaces []string      `json:"replaces"`
}

// cmdUpgrade — `upgrade <id> [N|N-M]` у рівно одному з двох режимів: --kind
// (субтитри на диску → озвучення) або --quality без --kind (той самий реліз у
// вищій якості). Без серій — усі, що підходять. Одна серія відповідає, як
// download; пакет — рядком на серію, і «нема чого міняти» його не зупиняє й
// коду виходу не псує.
func (a *app) cmdUpgrade(args []string, opt options) int {
	mode := download.ReplaceLower
	switch opt.release.Kind {
	case "":
		// Іншу студію бере download --replace: тут реліз лишається той самий.
		if opt.quality == 0 || opt.release.Studio != "" {
			return usageError(a.json)
		}
	case playback.KindFilter(provider.KindSub):
		return usageError(a.json)
	default:
		mode = download.ReplaceSubs
	}
	ref, ok := a.refFromID(args[0])
	if !ok {
		return 2
	}
	dir, ok := a.targetDir(opt, a.provider.IsFilm(ref))
	if !ok {
		return usageError(a.json)
	}

	saved := download.Saved(dir, ref)
	var episodes []int
	single := false
	if len(args) == 1 {
		for ep := range saved {
			err := download.CheckUpgrade(dir, ref, ep, mode, opt.quality)
			// Серія, яку зараз дивляться, підходить: про неї треба сказати.
			if err == nil || !nothingToReplace(err) {
				episodes = append(episodes, ep)
			}
		}
		slices.Sort(episodes)
	} else {
		first, last, ok := parseEpisodeRange(args[1], a.json)
		if !ok {
			return 2
		}
		single = !strings.Contains(args[1], "-") // «5-5» — пакет, як у download
		for ep := first; ep <= last; ep++ {
			episodes = append(episodes, ep)
		}
	}
	if len(episodes) == 0 {
		if !a.json {
			outln(i18n.MsgUpgradeNothing)
		}
		return 0
	}

	// Що не потребує мережі, з'ясовуємо без неї: інакше на кожну вже гарну
	// серію сайт отримував би зайвий запит.
	checked := make(map[int]error, len(episodes))
	todo := 0
	for _, ep := range episodes {
		checked[ep] = download.CheckUpgrade(dir, ref, ep, mode, opt.quality)
		if checked[ep] == nil {
			todo++
		}
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var s *downloadSession
	if todo > 0 {
		opt.replace = true // назва тайтлу — з диска
		var code int
		if s, code = a.newDownloadSession(sigCtx, args[0], todo > 1, opt); s == nil {
			return code
		}
		defer s.mgr.Close()
	}

	code := 0
	for _, ep := range episodes {
		req := episodeRequest{filter: opt.release, quality: opt.quality, mode: mode}
		if mode == download.ReplaceLower {
			base, _ := download.UpgradeBase(saved[ep])
			req.release = provider.Release{Studio: base.Studio, Kind: base.Kind}
			req.upTo = true
		}
		err := checked[ep]
		if err == nil {
			if opt.dryRun {
				err = a.previewUpgrade(s, ep, req, single)
			} else {
				var res downloadResult
				if res, err = a.downloadEpisode(s, ep, req); err == nil {
					code = max(code, a.printSaved(res, !single))
				}
			}
		}
		if err == nil {
			continue
		}
		err = releaseGone(err)
		cancelled := sigCtx.Err() != nil
		if cancelled {
			err = errDownloadCancelled
		}
		if single {
			a.printCommandError(err)
			return 1
		}
		body := errorBody(err, a.debug)
		if a.json {
			printJSONLine(rangeFailure{ID: titleID(ref), Episode: ep, Error: body})
		} else {
			errf(i18n.MsgUpgradeSkipped+"\n", i18n.EpisodeLabel(a.provider.IsFilm(ref), ep), body.Message)
		}
		if nothingToReplace(err) && !cancelled {
			continue
		}
		code = 1
		if cancelled || !opt.keepGoing {
			break
		}
	}
	return code
}

// previewUpgrade — вибір релізу, якості й старих файлів без жодного запису.
func (a *app) previewUpgrade(s *downloadSession, ep int, req episodeRequest, single bool) error {
	hints, resolve, err := s.selectRelease(ep, req)
	if err != nil {
		return err
	}
	height := req.quality
	switch {
	case req.upTo:
		height, err = bestQuality(s.ctx, s.f, resolve, req.quality)
	case height > 0:
		err = checkQuality(s.ctx, s.f, resolve, height)
	default:
		height, err = topQuality(s, resolve)
	}
	if err != nil {
		return err
	}
	old, err := download.ReplaceTargets(s.dir, s.ref, req.mode,
		download.Sidecar{Episode: ep, Studio: hints.Release.Studio, Kind: hints.Release.Kind, Height: height})
	if err != nil {
		return err
	}
	out := upgradePreview{ID: titleID(s.ref), Episode: ep, Studio: hints.Release.Studio, Kind: hints.Release.Kind, Height: height, Replaces: old}
	switch {
	case a.json && single:
		printJSON(out)
	case a.json:
		printJSONLine(out)
	default:
		outf(i18n.MsgWouldSave+"\n", i18n.EpisodeLabel(s.film, ep), i18n.StudioName(out.Studio), i18n.KindLabel(out.Kind), i18n.QualityLabel(height))
		for _, path := range old {
			outf(i18n.MsgWouldReplace+"\n", path)
		}
	}
	return nil
}

// topQuality — якість, яку взяло б завантаження без --quality.
func topQuality(s *downloadSession, resolve download.ResolveFunc) (int, error) {
	ctx, cancel := context.WithTimeout(s.ctx, planTimeout)
	defer cancel()
	target, err := resolve(ctx)
	if err != nil {
		return 0, err
	}
	plan, err := download.BuildBestPlan(ctx, s.f, target.Groups(), 0)
	if err != nil {
		return 0, err
	}
	return plan.Qualities[0].Height, nil
}

// releaseGone: для upgrade «відео не знайдено» означає, що потрібного релізу
// зараз немає, — стара версія серії при цьому на диску, і вона ціла.
func releaseGone(err error) error {
	if errors.Is(err, errs.ErrNoStream) && !errors.Is(err, errs.ErrHostUnsupported) {
		return fmt.Errorf("реліз недоступний: %w", errs.WithClass(errs.ErrReleaseUnavailable, err))
	}
	return err
}

// nothingToReplace — серія лишилась як була, бо кращого немає або не треба:
// для пакета це звичайний підсумок, а не збій.
func nothingToReplace(err error) bool {
	for _, target := range []error{
		errs.ErrReleaseUnavailable, errs.ErrHostUnsupported, errs.ErrQualityMissing,
		errs.ErrNoBetterQuality, errs.ErrNotNeeded, errs.ErrSavedFileMissing,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}
