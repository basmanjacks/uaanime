package ui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/library"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// nextSeason — що відомо про продовження тайтлу. Запис без ref і без failed —
// запит у польоті або продовження немає: в обох випадках рядка немає і питати
// вдруге не треба.
type nextSeason struct {
	ref    *provider.TitleRef
	failed bool
}

// nextSeasonCmd питає сторінку тайтлу, коли на екрані серій переглянуто все.
// Раніше це знання марне, а запит — зайвий; nil — питати нічого або вже питали.
func (m *Model) nextSeasonCmd() tea.Cmd {
	if m.screen != screenEpisodes || m.quitting || m.eng == nil || m.isFilm(m.ref) || !m.finishedTitle() {
		return nil
	}
	informer, ok := m.eng.Provider.(provider.Informer)
	if !ok {
		return nil
	}
	key := refKey(m.ref)
	if _, asked := m.nextSeasons[key]; asked {
		return nil
	}
	m.nextSeasons[key] = nextSeason{}
	ref := m.ref
	return asyncCmd(20*time.Second, func(ctx context.Context) tea.Msg {
		info, err := informer.Info(ctx, ref)
		return nextSeasonMsg{ref: ref, next: info.Next, err: err}
	})
}

// finishedTitle — чи переглянуто все, що вийшло, у відкритому тайтлі.
func (m *Model) finishedTitle() bool {
	title := m.eng.Lib.TitleByRef(m.ref)
	episodes, ok := m.currentEpisodes()
	return ok && title != nil && m.eng.Lib.StatusOf(title.ID, episodes).Kind == library.StatusDone
}

// updateNextSeason: помилка мовчазна — людина нічого не просила, а рядок
// з'явиться під час наступного відкриття.
func (m Model) updateNextSeason(msg nextSeasonMsg) (tea.Model, tea.Cmd) {
	m.nextSeasons[refKey(msg.ref)] = nextSeason{ref: msg.next, failed: msg.err != nil}
	if msg.next == nil || m.screen != screenEpisodes || m.overlay != overlayNone || !m.ref.Same(msg.ref) {
		return m, nil
	}
	return m, m.rebuildEpisodes()
}

// forgetFailedNextSeason — новий вхід на екран має право перепитати те, що не
// відповіло минулого разу.
func (m *Model) forgetFailedNextSeason() {
	if key := refKey(m.ref); m.nextSeasons[key].failed {
		delete(m.nextSeasons, key)
	}
}

// nextSeasonRow — перший рядок завершеного тайтлу. Стан продовження береться з
// бібліотеки, якщо воно там уже є.
func (m *Model) nextSeasonRow() (item, bool) {
	next := m.nextSeasons[refKey(m.ref)].ref
	if next == nil || !m.finishedTitle() {
		return item{}, false
	}
	it := item{
		icon: m.ic.Play, iconAccent: true, role: "next",
		title:   fmt.Sprintf(i18n.TuiNextSeason, next.Name),
		payload: payloadTitle{ref: *next},
	}
	if t := m.eng.Lib.TitleByRef(*next); t != nil {
		it.meta, it.badge, it.badgeWarn = statusMeta(m.titleStatus(t))
	}
	return it, true
}
