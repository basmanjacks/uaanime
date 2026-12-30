package ui

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/basmanjacks/uaanime/internal/download"
	"github.com/basmanjacks/uaanime/internal/downloadtest"
	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/player"
	"github.com/basmanjacks/uaanime/internal/playertest"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/provider/eneyida"
	"github.com/basmanjacks/uaanime/internal/provider/kinovezha"
	"github.com/basmanjacks/uaanime/internal/providertest"
)

var filmRef = provider.TitleRef{Provider: "films", Slug: "307-home", Name: "Сам удома (1990)"}

// mixedProvider — спільний пошук: до журнейного аніме додано один фільм.
type mixedProvider struct{ providertest.Stub }

func (mixedProvider) IsFilm(ref provider.TitleRef) bool { return ref.Provider == filmRef.Provider }

func newMixedProvider() mixedProvider {
	anime := journeyProvider()
	mixed := anime
	mixed.SearchFn = func(ctx context.Context, q string, page int) (provider.Page, error) {
		p, err := anime.SearchFn(ctx, q, page)
		p.Titles = append(p.Titles, provider.TitleCard{TitleRef: filmRef, Year: 1990, EpAired: 1, EpTotal: 1, Rating: 7.6})
		return p, err
	}
	mixed.EpisodesFn = func(ctx context.Context, ref provider.TitleRef) ([]provider.Episode, error) {
		if ref.Provider != filmRef.Provider {
			return anime.EpisodesFn(ctx, ref)
		}
		return []provider.Episode{{Number: 1, Releases: []provider.Release{{Kind: provider.KindMulti}}}}, nil
	}
	mixed.SourcesFn = func(ctx context.Context, ref provider.TitleRef, ep int) ([]provider.Source, error) {
		if ref.Provider != filmRef.Provider {
			return anime.SourcesFn(ctx, ref, ep)
		}
		return []provider.Source{{Episode: 1, Kind: provider.KindMulti, Embed: "https://host-a.invalid/vod/1"}}, nil
	}
	return mixedProvider{mixed}
}

// newFilmsModel — модель зі спільним пошуком і окремою папкою фільмів.
func newFilmsModel(t *testing.T, sessions ...*playertest.Session) (h *dlHarness, films string) {
	t.Helper()
	h = newDownloadModel(t, downloadtest.HLSOptions{Segments: 3}, sessions...)
	films = t.TempDir()
	h.m.eng.Provider = newMixedProvider()
	h.m.eng.FilmsDir, h.m.cfg.FilmsDir = films, films
	return h, films
}

func isSavedFile(it item) bool { _, ok := it.payload.(payloadSavedFile); return ok }

// Фільм проходить той самий шлях, що й серія: пошук → картка → D → якість →
// папка фільмів → відтворення з диска. Номера серії ніде не видно.
func TestFilmJourney(t *testing.T) {
	h, films := newFilmsModel(t, playertest.NewSession(player.EndQuit, []float64{30}, []float64{6170}))
	tr := &trace{}
	h.m = press(t, h.m, tr, '/', "/")
	h.m.input.SetValue("фрірен")
	h.m = press(t, h.m, tr, tea.KeyEnter, "")
	rows := homeItems(t, h.m)
	if len(rows) != 2 || rows[0].title != journeyRef.Name || rows[1].title != filmRef.Name {
		t.Fatalf("видача = %+v, очікував аніме, потім фільм", rows)
	}
	if !strings.Contains(rows[1].meta, i18n.TuiFilm) || strings.Contains(rows[0].meta, i18n.TuiFilm) {
		t.Fatalf("підписи: аніме %q, фільм %q", rows[0].meta, rows[1].meta)
	}

	h.m.list.Select(1)
	h.m = press(t, h.m, tr, tea.KeyEnter, "")
	mustScreen(t, h.m, screenEpisodes)
	noEpisodeNumbers(t, h.m)

	h.pressPlan(t)
	if h.m.dlTitle == "" || strings.Contains(h.m.dlTitle, "Серія") {
		t.Errorf("заголовок екрана якості = %q", h.m.dlTitle)
	}
	noEpisodeNumbers(t, h.m)
	h.m, _ = pressTestKey(t, h.m, tea.KeyEnter, "")
	done := h.waitState(t, 1, download.StateDone)
	h.sync(t)
	want := filepath.Join(films, filmRef.Name, filmRef.Name+" [1080p].ts")
	if done.Path != want {
		t.Fatalf("збережено в %q, очікував %q", done.Path, want)
	}

	h.m, _ = pressTestKey(t, h.m, tea.KeyEsc, "")
	h.m, _ = pressTestKey(t, h.m, tea.KeyEsc, "")
	h.m, _ = pressTestKey(t, h.m, 'D', "D")
	mustScreen(t, h.m, screenDownloads)
	noEpisodeNumbers(t, h.m)
	selectTestItem(t, &h.m, isSavedFile)
	h.m = press(t, h.m, tr, tea.KeyEnter, "")
	starts := h.player.Starts()
	if len(starts) != 1 || starts[0].URL != want || starts[0].MediaTitle != filmRef.Name {
		t.Fatalf("запуски плеєра = %+v", starts)
	}
	for _, s := range tr.statuses {
		if strings.Contains(s, "Серія") {
			t.Errorf("статус про серію: %q", s)
		}
	}
}

// waitSaved чекає на перший збережений файл у папці: у менеджера обидва
// завдання мають номер серії 1.
func (h *dlHarness) waitSaved(t *testing.T, dir string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for len(download.SavedAll(dir)) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("у %s нічого не збереглося; знімок = %+v", dir, h.mgr.Snapshot())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func noEpisodeNumbers(t *testing.T, m Model) {
	t.Helper()
	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, i18n.TuiFilm) || strings.Contains(plain, "Серія") {
		t.Errorf("екран %d показує фільм як серію:\n%s", m.screen, plain)
	}
}

// Список збереженого збирає обидві папки, а однакову читає один раз.
func TestSavedListMergesBothFolders(t *testing.T) {
	h, films := newFilmsModel(t)
	for _, step := range []struct {
		row  int
		root string
	}{{0, h.dlDir}, {1, films}} {
		tr := &trace{}
		h.m = press(t, h.m, tr, '/', "/")
		h.m.input.SetValue("фрірен")
		h.m = press(t, h.m, tr, tea.KeyEnter, "")
		h.m.list.Select(step.row)
		h.m = press(t, h.m, tr, tea.KeyEnter, "")
		selectTestItem(t, &h.m, func(it item) bool { p, ok := it.payload.(payloadEp); return ok && p.num == 1 })
		h.pressPlan(t)
		h.m, _ = pressTestKey(t, h.m, tea.KeyEnter, "")
		h.waitSaved(t, step.root)
		h.sync(t)
		h.m, _ = pressTestKey(t, h.m, tea.KeyEsc, "")
		h.m, _ = pressTestKey(t, h.m, tea.KeyEsc, "")
		mustScreen(t, h.m, screenHome)
		if got := download.SavedAll(step.root); len(got) != 1 {
			t.Fatalf("%s: збережено %+v", step.root, got)
		}
	}
	count := func() (n int) {
		for _, it := range h.m.savedRows() {
			if isSavedFile(it) {
				n++
			}
		}
		return n
	}
	if got := count(); got != 2 {
		t.Errorf("обидві папки: %d файлів, очікував 2", got)
	}
	h.m.cfg.DownloadDir = films
	if got := count(); got != 1 {
		t.Errorf("спільна папка: %d файлів, очікував 1", got)
	}
}

// Одне джерело не відповіло: знайдене показано, але з попередженням.
func TestSearchPartialWarns(t *testing.T) {
	m := openTestSearch(t, newTestModel(t))
	m, req := launchTestSearch(t, m, "фрірен")
	m, _ = updateTestModel(t, m, searchDoneMsg{req: req, page: 1, cards: testCards("a", 2), partial: true})
	if m.status != i18n.TuiSearchPartial || m.statusKind != statusWarning {
		t.Fatalf("статус = %q (%d)", m.status, m.statusKind)
	}
	if len(homeItems(t, m)) != 2 {
		t.Fatal("знайдене зникло")
	}
}

// Порожньо, але сайт мовчав: «нічого не знайдено» збрехало б.
func TestSearchPartialEmptyKeepsWarning(t *testing.T) {
	m := openTestSearch(t, newTestModel(t))
	m, req := launchTestSearch(t, m, "шрек")
	m, _ = updateTestModel(t, m, searchDoneMsg{req: req, page: 1, partial: true})
	if m.status != i18n.TuiSearchPartial || m.statusKind != statusWarning {
		t.Fatalf("статус = %q (%d)", m.status, m.statusKind)
	}
}

// Наступна сторінка не повторює фільм, уже показаний з іншого сайту, а аніме з
// тією самою назвою фільму не ховає.
func TestSearchNextPageSkipsShownFilms(t *testing.T) {
	m := newTestModel(t)
	m.eng.Provider = provider.Set{Films: provider.NewFilms(kinovezha.New(nil), eneyida.New(nil))}
	card := func(site, slug, name string) provider.TitleCard {
		return provider.TitleCard{TitleRef: provider.TitleRef{Provider: site, Slug: slug, Name: name}, Year: 2016}
	}
	m.cards = []provider.TitleCard{card("anitube", "1-a", "Моана"), card("kinovezha", "1-b", "Шрек (2016)")}
	m.appendCards([]provider.TitleCard{
		card("anitube", "2-a", "Інше"), card("eneyida", "2-b", "Шрек (2016)"), card("eneyida", "2-c", "Моана (2016)"),
	})
	var got []string
	for _, c := range m.cards {
		got = append(got, c.Slug)
	}
	if want := []string{"1-a", "1-b", "2-a", "2-c"}; !slices.Equal(got, want) {
		t.Fatalf("картки %v, очікував %v", got, want)
	}
}

// У фільму не буває нових серій: фонове оновлення його сайт не турбує.
func TestFilmsAreNotRefreshed(t *testing.T) {
	m, refs := refreshModel(t, 2)
	m.eng.Provider = newMixedProvider()
	seedTestPlanned(&m, append([]provider.TitleRef{filmRef}, refs...))
	for _, ref := range m.visibleRefs() {
		if ref.Provider == filmRef.Provider {
			t.Fatalf("фільм серед оновлюваних: %+v", ref)
		}
	}
	if len(m.visibleRefs()) != len(refs) {
		t.Fatalf("visibleRefs = %+v", m.visibleRefs())
	}
}

// Папка фільмів — окреме налаштування, і воно не чіпає папку аніме.
func TestSettingsFilmsDirSaves(t *testing.T) {
	h, _ := newFilmsModel(t)
	anime, next := h.m.cfg.DownloadDir, filepath.Join(t.TempDir(), "кіно")
	h.m, _ = pressTestKey(t, h.m, ',', ",")
	selectTestItem(t, &h.m, func(it item) bool {
		p, ok := it.payload.(payloadSetting)
		return ok && p.id == settingFilmsDir
	})
	h.m, _ = pressTestKey(t, h.m, tea.KeyEnter, "")
	mustScreen(t, h.m, screenDownloadDir)
	h.m.input.SetValue(next)
	h.m, _ = pressTestKey(t, h.m, tea.KeyEnter, "")
	mustScreen(t, h.m, screenSettings)
	saved, err := h.m.eng.Store.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if saved.FilmsDir != next || h.m.eng.FilmsDir != next {
		t.Fatalf("фільми: на диску %q, у рушії %q, очікував %q", saved.FilmsDir, h.m.eng.FilmsDir, next)
	}
	if saved.DownloadDir != anime || h.m.eng.DownloadDir != anime {
		t.Fatalf("папка аніме змінилася: %q", saved.DownloadDir)
	}
}
