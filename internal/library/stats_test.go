package library

import (
	"testing"
	"time"

	"github.com/basmanjacks/uaanime/internal/provider"
)

func statTitle(id string) *LocalTitle {
	return &LocalTitle{ID: id, Name: id, Sources: []provider.TitleRef{{Provider: "p", Slug: "1-" + id}}}
}

func TestRecentTitlesSkipsHiddenAndOrdersByFreshness(t *testing.T) {
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	l := &Library{
		Titles:  []*LocalTitle{statTitle("c"), statTitle("b"), statTitle("a"), statTitle("hidden"), statTitle("planned"), {ID: "orphan"}},
		Entries: []*Entry{{TitleID: "hidden", Hidden: true}},
		Progress: []*Progress{
			{TitleID: "c", Episode: 1, WatchedAt: day},
			{TitleID: "b", Episode: 1, WatchedAt: day},
			{TitleID: "a", Episode: 1, WatchedAt: day.Add(-time.Hour)},
			{TitleID: "a", Episode: 2, WatchedAt: day.Add(time.Hour)},
			{TitleID: "hidden", Episode: 1, WatchedAt: day.Add(2 * time.Hour)},
			{TitleID: "orphan", Episode: 1, WatchedAt: day.Add(2 * time.Hour)},
		},
	}
	var got string
	for _, title := range l.RecentTitles() {
		got += title.ID
	}
	if got != "abc" {
		t.Fatalf("порядок %q, очікував abc: найсвіжіший, далі рівні за ID", got)
	}
}

func TestStats(t *testing.T) {
	kyiv, err := time.LoadLocation("Europe/Kyiv")
	if err != nil {
		t.Skip(err)
	}
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, kyiv)
	at := func(month time.Month, day, hour int) time.Time {
		return time.Date(2026, month, day, hour, 0, 0, 0, kyiv).UTC()
	}
	eps := []provider.Episode{{Number: 1}, {Number: 2}}
	l := &Library{
		Titles: []*LocalTitle{statTitle("done"), statTitle("half"), statTitle("marked"), statTitle("planned")},
		Entries: []*Entry{
			{TitleID: "done", StudioPin: "FanVoxUA"},
			{TitleID: "half", StudioPin: "FanVoxUА"}, // кирилична «А» — та сама студія
			{TitleID: "marked"},
		},
		Progress: []*Progress{
			// Ланцюжок 19–20 грудня: сьогодні ще не дивилися, але він живий.
			{TitleID: "done", Episode: 1, PositionSec: 1300, DurationSec: 1400, Completed: true, WatchedAt: at(12, 19, 23)},
			// 00:00 за Києвом — це ще 19-те за UTC; день має рахуватись київський.
			{TitleID: "done", Episode: 2, PositionSec: 1400, DurationSec: 1400, Completed: true, WatchedAt: at(12, 20, 0)},
			// Перехід на зимовий час 25 жовтня не рве ланцюжок 24–25–26.
			{TitleID: "half", Episode: 1, PositionSec: 600, DurationSec: 1200, Completed: true, WatchedAt: at(10, 24, 12)},
			{TitleID: "half", Episode: 2, PositionSec: 300, DurationSec: 1200, WatchedAt: at(10, 25, 12)},
			{TitleID: "half", Episode: 3, PositionSec: 1200, DurationSec: 1200, Completed: true, WatchedAt: at(10, 26, 12)},
			// Ручні позначки: серії є, часу й днів немає.
			{TitleID: "marked", Episode: 1, Completed: true, WatchedAt: at(12, 21, 9)},
			nil,
		},
	}
	st := l.Stats(func(title *LocalTitle) []provider.Episode {
		if title.ID == "marked" {
			return nil // список невідомий — «завершено» не обіцяємо
		}
		return eps
	}, now)

	if st.Episodes != 5 || st.Marked != 1 {
		t.Errorf("серій %d (вручну %d), очікував 5 і 1", st.Episodes, st.Marked)
	}
	if want := 1400.0*2 + 1200*2 + 300; st.WatchedSec != want {
		t.Errorf("час %v, очікував %v", st.WatchedSec, want)
	}
	if st.Titles != 3 || st.TitlesDone != 1 {
		t.Errorf("тайтлів %d, завершено %d, очікував 3 і 1", st.Titles, st.TitlesDone)
	}
	if st.Streak != 2 || st.BestStreak != 3 {
		t.Errorf("днів поспіль %d, найдовше %d, очікував 2 і 3", st.Streak, st.BestStreak)
	}
	if len(st.Months) != 2 || st.Months[0].Month.Month() != time.December || st.Months[0].Episodes != 2 || st.Months[1].Episodes != 2 {
		t.Errorf("місяці %+v", st.Months)
	}
	if len(st.Studios) != 1 || st.Studios[0].Studio != "FanVoxUA" || st.Studios[0].Episodes != 4 {
		t.Errorf("студії %+v, очікував одну FanVoxUA з 4 серіями", st.Studios)
	}
	if len(st.Top) != 3 || st.Top[0].Title.ID != "done" || st.Top[2].Title.ID != "marked" {
		t.Errorf("топ тайтлів %+v", st.Top)
	}
}

func TestStatsEmpty(t *testing.T) {
	st := (&Library{}).Stats(func(*LocalTitle) []provider.Episode { return nil }, time.Now())
	if st.Episodes != 0 || st.Streak != 0 || st.BestStreak != 0 || st.Top != nil {
		t.Fatalf("порожня бібліотека дала %+v", st)
	}
}
