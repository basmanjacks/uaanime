package library

import (
	"sort"
	"time"

	"github.com/basmanjacks/uaanime/internal/provider"
)

// Stats — підсумок журналу перегляду. Нічого не вигадує: години рахуються лише
// із серій, тривалість яких повідомив плеєр. Ручна позначка («переглянуто»
// клавішею) дає серію, але не дає ні часу, ні дня перегляду — її мітка каже,
// коли натиснули клавішу, а не коли дивилися.
type Stats struct {
	Episodes   int     // переглянуто до кінця
	Marked     int     // з них позначено вручну, без часу
	WatchedSec float64 // разом із недодивленими серіями
	Titles     int     // розпочато
	TitlesDone int     // переглянуто все, що вийшло
	Streak     int     // днів поспіль до сьогодні (або до вчора, якщо сьогодні ще ні)
	BestStreak int
	Months     []MonthStat  // від найновішого
	Studios    []StudioStat // за закріпленою студією тайтла, від найбільшої
	Top        []TitleStat  // за часом перегляду, від найбільшого
}

type MonthStat struct {
	Month      time.Time // перше число, у поясі now
	Episodes   int
	WatchedSec float64
}

type StudioStat struct {
	Studio   string
	Episodes int
}

type TitleStat struct {
	Title      *LocalTitle
	Episodes   int
	WatchedSec float64
}

// Stats рахує підсумок. episodes віддає відомий список серій тайтла (порожній —
// невідомий: тоді тайтл не вважається завершеним). now задає і «сьогодні», і
// часовий пояс, у якому доба ділиться на дні.
func (l *Library) Stats(episodes func(*LocalTitle) []provider.Episode, now time.Time) Stats {
	loc := now.Location()
	var st Stats
	months := map[time.Time]*MonthStat{}
	days := map[time.Time]bool{}
	titles := map[string]*TitleStat{}
	for _, p := range l.Progress {
		if p == nil {
			continue
		}
		t := titles[p.TitleID]
		if t == nil {
			t = &TitleStat{}
			titles[p.TitleID] = t
		}
		sec := max(0, p.PositionSec)
		if p.DurationSec > 0 {
			if p.Completed {
				sec = p.DurationSec
			}
			sec = min(sec, p.DurationSec)
		}
		if p.Completed {
			st.Episodes++
			t.Episodes++
			if p.DurationSec <= 0 {
				st.Marked++
				continue
			}
		}
		if sec <= 0 {
			continue
		}
		st.WatchedSec += sec
		t.WatchedSec += sec
		at := p.WatchedAt.In(loc)
		days[dayOf(at)] = true
		month := time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, loc)
		m := months[month]
		if m == nil {
			m = &MonthStat{Month: month}
			months[month] = m
		}
		m.WatchedSec += sec
		if p.Completed {
			m.Episodes++
		}
	}

	studios := map[string]*StudioStat{}
	for _, title := range l.Titles {
		if title == nil || titles[title.ID] == nil {
			continue
		}
		t := titles[title.ID]
		t.Title = title
		st.Titles++
		if eps := episodes(title); len(eps) > 0 && l.StatusOf(title.ID, eps).Kind == StatusDone {
			st.TitlesDone++
		}
		st.Top = append(st.Top, *t)
		if e := l.EntryLookup(title.ID); e != nil && e.StudioPin != "" && t.Episodes > 0 {
			key := provider.StudioKey(e.StudioPin)
			if studios[key] == nil {
				studios[key] = &StudioStat{Studio: e.StudioPin}
			}
			studios[key].Episodes += t.Episodes
		}
	}
	for _, m := range months {
		st.Months = append(st.Months, *m)
	}
	for _, s := range studios {
		st.Studios = append(st.Studios, *s)
	}
	sort.Slice(st.Months, func(i, j int) bool { return st.Months[i].Month.After(st.Months[j].Month) })
	sort.Slice(st.Studios, func(i, j int) bool {
		a, b := st.Studios[i], st.Studios[j]
		if a.Episodes != b.Episodes {
			return a.Episodes > b.Episodes
		}
		return a.Studio < b.Studio
	})
	sort.Slice(st.Top, func(i, j int) bool {
		a, b := st.Top[i], st.Top[j]
		if a.WatchedSec != b.WatchedSec {
			return a.WatchedSec > b.WatchedSec
		}
		if a.Episodes != b.Episodes {
			return a.Episodes > b.Episodes
		}
		return a.Title.ID < b.Title.ID
	})
	st.Streak, st.BestStreak = streaks(days, dayOf(now))
	return st
}

// dayOf — календарний день як опівніч UTC: різниця сусідніх днів завжди рівно
// доба, навіть коли в місцевому поясі переводять годинник.
func dayOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func streaks(days map[time.Time]bool, today time.Time) (current, best int) {
	for day := range days {
		if days[day.AddDate(0, 0, -1)] {
			continue // не початок серії днів
		}
		n := 1
		for days[day.AddDate(0, 0, n)] {
			n++
		}
		best = max(best, n)
		// Сьогодні ще не дивилися — вчорашня серія днів не перервана.
		last := day.AddDate(0, 0, n-1)
		if last.Equal(today) || last.Equal(today.AddDate(0, 0, -1)) {
			current = n
		}
	}
	return current, best
}
