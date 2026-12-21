package i18n

import (
	"fmt"
	"time"

	"github.com/basmanjacks/uaanime/internal/library"
)

const (
	MsgNothingToContinue   = "продовжувати нічого — почни щось через пошук"
	MsgCatalogDubOnlyFresh = "у топі сезону сайт не каже, що озвучено, — --dub працює лише з fresh"

	TuiStatsItem     = "Статистика"
	TuiStatsTitle    = "Статистика"
	TuiStatsMonths   = "За місяцями"
	TuiStatsStudios  = "Студії"
	TuiStatsTop      = "Найбільше часу"
	TuiStatsTime     = "Час перегляду"
	TuiStatsEpisodes = "Переглянуто"
	TuiStatsMarked   = "Позначено вручну"
	TuiStatsNoTime   = "%s · без часу"
	TuiStatsTitles   = "Тайтлів"
	TuiStatsOfDone   = "%d · завершено %d"
	TuiStatsStreak   = "Днів поспіль"
	TuiStatsBest     = "%d · найдовше %d"
	TuiStatsLessMin  = "менше хвилини"
)

// Скільки рядків показуємо в кожному розділі: підсумок має читатися одним
// поглядом, а повні списки є у `stats --json`.
const (
	statsMonths  = 6
	statsStudios = 5
	statsTop     = 5
)

// StatsRow — рядок статистики; Title — тайтл, якщо рядок про нього.
type StatsRow struct {
	Label, Value string
	Title        *library.LocalTitle
}

// StatsSection — розділ статистики; перший — без заголовка.
type StatsSection struct {
	Title string
	Rows  []StatsRow
}

// StatsText — статистика людською мовою: той самий зміст для екрана й для
// команди. Порожні розділи не повертаються.
func StatsText(st library.Stats) []StatsSection {
	total := StatsSection{Rows: []StatsRow{
		{Label: TuiStatsTime, Value: watchTime(st.WatchedSec)},
		{Label: TuiStatsEpisodes, Value: Episodes(st.Episodes)},
	}}
	if st.Marked > 0 {
		total.Rows = append(total.Rows, StatsRow{Label: TuiStatsMarked, Value: fmt.Sprintf(TuiStatsNoTime, Episodes(st.Marked))})
	}
	total.Rows = append(total.Rows,
		StatsRow{Label: TuiStatsTitles, Value: fmt.Sprintf(TuiStatsOfDone, st.Titles, st.TitlesDone)},
		StatsRow{Label: TuiStatsStreak, Value: fmt.Sprintf(TuiStatsBest, st.Streak, st.BestStreak)})
	sections := []StatsSection{total}

	add := func(title string, rows []StatsRow) {
		if len(rows) > 0 {
			sections = append(sections, StatsSection{Title: title, Rows: rows})
		}
	}
	var months, studios, top []StatsRow
	for _, m := range st.Months[:min(statsMonths, len(st.Months))] {
		months = append(months, StatsRow{Label: MonthYear(m.Month), Value: Episodes(m.Episodes) + " · " + watchTime(m.WatchedSec)})
	}
	for _, s := range st.Studios[:min(statsStudios, len(st.Studios))] {
		studios = append(studios, StatsRow{Label: StudioName(s.Studio), Value: Episodes(s.Episodes)})
	}
	for _, t := range st.Top {
		if len(top) == statsTop || t.WatchedSec <= 0 {
			break // відсортовано за часом: далі — лише ручні позначки
		}
		name := t.Title.Name
		if name == "" && len(t.Title.Sources) > 0 {
			name = t.Title.Sources[0].Slug
		}
		top = append(top, StatsRow{Label: name, Value: watchTime(t.WatchedSec), Title: t.Title})
	}
	add(TuiStatsTop, top)
	add(TuiStatsMonths, months)
	add(TuiStatsStudios, studios)
	return sections
}

func watchTime(sec float64) string {
	if s := HumanDuration(sec); s != "" {
		return s
	}
	return TuiStatsLessMin
}

var monthNames = [...]string{"січень", "лютий", "березень", "квітень", "травень", "червень",
	"липень", "серпень", "вересень", "жовтень", "листопад", "грудень"}

// MonthYear — «грудень 2026».
func MonthYear(t time.Time) string {
	return fmt.Sprintf("%s %d", monthNames[t.Month()-1], t.Year())
}

// EpisodesOf — «9 з 12», «9 з ?» або порожньо, коли сайт кількості не каже.
func EpisodesOf(aired, total int) string {
	switch {
	case total > 0:
		return fmt.Sprintf("%d з %d", aired, total)
	case aired > 0:
		return fmt.Sprintf("%d з ?", aired)
	}
	return ""
}
