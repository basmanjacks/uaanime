package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/library"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/providertest"
)

// informerStub — провайдер, що вміє сторінку тайтлу; рахує запити до неї.
type informerStub struct {
	providertest.Stub
	calls *int
	info  func(provider.TitleRef) (provider.TitleInfo, error)
}

func (s informerStub) Info(_ context.Context, ref provider.TitleRef) (provider.TitleInfo, error) {
	*s.calls++
	return s.info(ref)
}

// drain виконує команду з усіма вкладеними й повертає модель після відповідей.
func drain(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 100 {
			t.Fatal("команди не закінчуються: цикл")
		}
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		msg := next()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		var more tea.Cmd
		m, more = updateTestModel(t, m, msg)
		queue = append(queue, more)
	}
	return m
}

func openTestTitle(t *testing.T, m Model, ref provider.TitleRef) Model {
	t.Helper()
	updated, cmd := m.openTitle(ref)
	m = drain(t, updated.(Model), cmd)
	mustScreen(t, m, screenEpisodes)
	return m
}

func selectedRow(t *testing.T, m Model) item {
	t.Helper()
	it, ok := m.list.SelectedItem().(item)
	if !ok {
		t.Fatal("нічого не вибрано")
	}
	return it
}

func TestEpisodesOpenOnTheOneToWatch(t *testing.T) {
	for _, tc := range []struct {
		name      string
		completed []int
		want      int
	}{
		{"не почато", nil, 1},
		{"після останньої переглянутої", []int{1, 2, 3}, 4},
		{"усе переглянуто", []int{1, 2, 3, 4, 5}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			ref := testRefs("focus", 1)[0]
			m.eng.Provider = episodesStub(testEpisodes(5))
			seedWatchedTitle(t, &m, ref, &library.Entry{}, 5, tc.completed...)
			m = openTestTitle(t, m, ref)
			if got := selectedRow(t, m).payload; got != (payloadEp{num: tc.want}) {
				t.Errorf("курсор на %+v, очікував серію %d", got, tc.want)
			}
		})
	}
}

func TestNextSeasonRow(t *testing.T) {
	m := newTestModel(t)
	refs := testRefs("season", 2)
	calls := 0
	m.eng.Provider = informerStub{Stub: episodesStub(testEpisodes(3)), calls: &calls, info: func(ref provider.TitleRef) (provider.TitleInfo, error) {
		if ref.Same(refs[0]) {
			return provider.TitleInfo{Next: &refs[1]}, nil
		}
		return provider.TitleInfo{}, nil
	}}
	m, _ = updateTestModel(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	seedWatchedTitle(t, &m, refs[0], &library.Entry{}, 3, 1, 2)
	m = openTestTitle(t, m, refs[0])
	if calls != 0 {
		t.Fatalf("недодивлений тайтл спитав продовження: %d запитів", calls)
	}

	// Остання серія переглянута → рядок «Далі» перший, курсор лишився на серії.
	m, cmd := pressTestKey(t, m, 'x', "x")
	m = drain(t, m, cmd)
	first := homeItems(t, m)[0]
	if first.title != fmt.Sprintf(i18n.TuiNextSeason, refs[1].Name) {
		t.Fatalf("перший рядок %q, очікував продовження", first.title)
	}
	if got := selectedRow(t, m).payload; got != (payloadEp{num: 3}) {
		t.Errorf("курсор поїхав на %+v", got)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), refs[1].Name) {
		t.Error("рядок не видно на екрані")
	}

	// Зняли позначку — тайтл не завершено, рядка немає, курсор на місці.
	m, cmd = pressTestKey(t, m, 'x', "x")
	m = drain(t, m, cmd)
	if len(homeItems(t, m)) != 3 || selectedRow(t, m).payload != (payloadEp{num: 3}) {
		t.Errorf("після зняття позначки: %d рядків, курсор %+v", len(homeItems(t, m)), selectedRow(t, m).payload)
	}
	m, cmd = pressTestKey(t, m, 'x', "x")
	m = drain(t, m, cmd)
	if calls != 1 {
		t.Errorf("сторінку тайтлу спитали %d разів, очікував 1 за сесію", calls)
	}

	// Enter відкриває продовження, Esc повертає назад.
	m.list.Select(0)
	m, cmd = pressTestKey(t, m, tea.KeyEnter, "")
	m = drain(t, m, cmd)
	mustScreen(t, m, screenEpisodes)
	if !m.ref.Same(refs[1]) {
		t.Fatalf("відкрито %+v, очікував %+v", m.ref, refs[1])
	}
	m, _ = pressTestKey(t, m, tea.KeyEsc, "")
	if !m.ref.Same(refs[0]) {
		t.Errorf("Esc повернув на %+v", m.ref)
	}
}

func TestNextSeasonFailureIsSilentAndRetriedOnReopen(t *testing.T) {
	m := newTestModel(t)
	ref := testRefs("fail", 1)[0]
	calls := 0
	m.eng.Provider = informerStub{Stub: episodesStub(testEpisodes(1)), calls: &calls, info: func(provider.TitleRef) (provider.TitleInfo, error) {
		return provider.TitleInfo{}, errors.New("сайт лежить")
	}}
	seedWatchedTitle(t, &m, ref, &library.Entry{}, 1, 1)
	m = openTestTitle(t, m, ref)
	if m.errText != "" || calls != 1 || len(homeItems(t, m)) != 1 {
		t.Fatalf("errText %q, запитів %d, рядків %d", m.errText, calls, len(homeItems(t, m)))
	}
	m, _ = pressTestKey(t, m, tea.KeyEsc, "")
	_ = openTestTitle(t, m, ref)
	if calls != 2 {
		t.Errorf("повторне відкриття: запитів %d, очікував 2", calls)
	}
}

func TestStatsScreen(t *testing.T) {
	m := newTestModel(t)
	if len(homeItems(t, m)) == 0 {
		t.Fatal("порожня домівка")
	}
	for _, it := range homeItems(t, m) {
		if _, ok := it.payload.(payloadStats); ok {
			t.Fatal("статистика без жодного перегляду")
		}
	}
	ref := testRefs("stats", 1)[0]
	m.eng.Provider = episodesStub(testEpisodes(2))
	seedWatchedTitle(t, &m, ref, &library.Entry{StudioPin: "Beta"}, 2, 1)
	m.eng.Lib.Progress = append(m.eng.Lib.Progress, &library.Progress{
		TitleID: ref.Slug, Episode: 2, PositionSec: 1440, DurationSec: 1440, Completed: true, WatchedAt: time.Now()})
	m, _ = updateTestModel(t, m, tea.WindowSizeMsg{Width: 80, Height: 40})
	selectTestItem(t, &m, func(it item) bool { _, ok := it.payload.(payloadStats); return ok })
	m, _ = pressTestKey(t, m, tea.KeyEnter, "")
	mustScreen(t, m, screenStats)
	plain := ansi.Strip(m.View().Content)
	for _, want := range []string{"24 хв", i18n.Episodes(2), "Beta", ref.Name, i18n.MonthYear(time.Now())} {
		if !strings.Contains(plain, want) {
			t.Errorf("немає %q на екрані:\n%s", want, plain)
		}
	}
	selectTestItem(t, &m, func(it item) bool { _, ok := it.payload.(payloadTitle); return ok })
	m, cmd := pressTestKey(t, m, tea.KeyEnter, "")
	m = drain(t, m, cmd)
	mustScreen(t, m, screenEpisodes)
	m, _ = pressTestKey(t, m, tea.KeyEsc, "")
	mustScreen(t, m, screenStats)
	m, _ = pressTestKey(t, m, tea.KeyEsc, "")
	mustScreen(t, m, screenHome)
}
