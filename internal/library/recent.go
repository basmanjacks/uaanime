package library

import (
	"sort"
	"time"
)

// WatchedAt — коли кожен тайтл дивилися востаннє.
func (l *Library) WatchedAt() map[string]time.Time {
	at := make(map[string]time.Time, len(l.Titles))
	for _, p := range l.Progress {
		if p != nil && p.WatchedAt.After(at[p.TitleID]) {
			at[p.TitleID] = p.WatchedAt
		}
	}
	return at
}

// RecentTitles — розпочаті тайтли від найсвіжішого перегляду: порядок
// «Продовжити» і на домівці, і в headless `continue`. Прибраний із бібліотеки
// тайтл сюди не потрапляє: прогрес лишається в журналі й повернеться разом із
// тайтлом.
func (l *Library) RecentTitles() []*LocalTitle {
	at := l.WatchedAt()
	var titles []*LocalTitle
	for _, t := range l.Titles {
		if t == nil || len(t.Sources) == 0 {
			continue
		}
		if _, started := at[t.ID]; !started {
			continue
		}
		if e := l.EntryLookup(t.ID); e != nil && e.Hidden {
			continue
		}
		titles = append(titles, t)
	}
	// ID як другий ключ: однакова мітка часу не має залежати від порядку записів.
	sort.Slice(titles, func(i, j int) bool {
		a, b := at[titles[i].ID], at[titles[j].ID]
		if !a.Equal(b) {
			return a.After(b)
		}
		return titles[i].ID < titles[j].ID
	})
	return titles
}
