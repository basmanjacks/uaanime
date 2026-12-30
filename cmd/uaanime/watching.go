package main

import (
	"context"
	"time"

	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// cmdContinue — перший рядок «Продовжити» без TUI: найсвіжіший тайтл, у якому є
// що дивитися, з тієї серії й секунди, де зупинилися. Далі — звичайний play,
// тож і озвучка, і автоплей, і пульт ті самі.
func (a *app) cmdContinue(ctx context.Context, dryRun bool) int {
	eng := a.engineWithoutPlayer()
	for _, t := range a.lib.RecentTitles() {
		ref := t.Sources[0]
		episodes, _, err := eng.EpisodesCached(ctx, ref)
		if err != nil {
			// Сайт не відповів — список із диска будь-якої давності; немає і
			// його — ResumeIn запропонує лише недодивлену серію.
			episodes, _, _ = a.store.LoadEpisodes(ref)
		}
		ep, _, ok := a.lib.ResumeIn(t.ID, episodes)
		if !ok {
			continue
		}
		name := t.Name
		if name == "" {
			name = ref.Slug
		}
		outln(i18n.ContinueTitle(eng.IsFilm(ref), name, ep))
		return a.cmdPlay(ctx, titleID(ref), ep, dryRun)
	}
	fail(a.json, i18n.CodeNothingToContinue, i18n.MsgNothingToContinue)
	return 1
}

// statsReport — стабільна форма `stats --json`: усі ключі є завжди.
type statsReport struct {
	Episodes       int           `json:"episodes"`
	EpisodesMarked int           `json:"episodes_marked"`
	WatchedSec     int           `json:"watched_sec"`
	Titles         int           `json:"titles"`
	TitlesDone     int           `json:"titles_done"`
	StreakDays     int           `json:"streak_days"`
	BestStreakDays int           `json:"best_streak_days"`
	Months         []statsMonth  `json:"months"`
	Studios        []statsStudio `json:"studios"`
	Top            []statsTitle  `json:"top"`
}

type statsMonth struct {
	Month      string `json:"month"` // 2026-12
	Episodes   int    `json:"episodes"`
	WatchedSec int    `json:"watched_sec"`
}

type statsStudio struct {
	Studio   string `json:"studio"`
	Episodes int    `json:"episodes"`
}

type statsTitle struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Episodes   int    `json:"episodes"`
	WatchedSec int    `json:"watched_sec"`
}

// cmdStats рахує підсумок лише з диска — без мережі.
func (a *app) cmdStats(jsonOut bool) int {
	eng := a.engineWithoutPlayer()
	st := eng.Stats(time.Now())
	if !jsonOut {
		for _, section := range i18n.StatsText(st) {
			if section.Title != "" {
				outf("\n%s\n", section.Title)
			}
			for _, row := range section.Rows {
				outf("  %s\t%s\n", row.Label, row.Value)
			}
		}
		return 0
	}
	rep := statsReport{
		Episodes: st.Episodes, EpisodesMarked: st.Marked, WatchedSec: int(st.WatchedSec),
		Titles: st.Titles, TitlesDone: st.TitlesDone,
		StreakDays: st.Streak, BestStreakDays: st.BestStreak,
		Months:  make([]statsMonth, len(st.Months)),
		Studios: make([]statsStudio, len(st.Studios)),
		Top:     make([]statsTitle, 0, len(st.Top)),
	}
	for i, m := range st.Months {
		rep.Months[i] = statsMonth{Month: m.Month.Format("2006-01"), Episodes: m.Episodes, WatchedSec: int(m.WatchedSec)}
	}
	for i, s := range st.Studios {
		rep.Studios[i] = statsStudio{Studio: s.Studio, Episodes: s.Episodes}
	}
	for _, t := range st.Top {
		var ref provider.TitleRef
		if len(t.Title.Sources) > 0 {
			ref = t.Title.Sources[0]
		}
		rep.Top = append(rep.Top, statsTitle{ID: titleID(ref), Name: t.Title.Name, Episodes: t.Episodes, WatchedSec: int(t.WatchedSec)})
	}
	return printJSON(rep)
}
