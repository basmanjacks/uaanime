package ui

import (
	"github.com/basmanjacks/uaanime/internal/i18n"
)

// showStats — підсумок перегляду: той самий зміст, що й у `uaanime stats`.
func (m *Model) showStats() {
	m.setScreen(screenStats)
	_ = m.setItems(m.statsRows(), 0)
}

// statsRows: рядки з числами вибираються, хоч Enter на них нічого не робить, —
// інакше на низькому екрані до нижніх розділів не догортати.
func (m *Model) statsRows() []item {
	var items []item
	for _, section := range i18n.StatsText(m.eng.Stats(m.now())) {
		if section.Title != "" {
			items = append(items, item{header: true, spacer: true}, item{header: true, title: section.Title})
		}
		for _, row := range section.Rows {
			it := item{title: row.Label, meta: row.Value}
			if row.Title != nil && len(row.Title.Sources) > 0 {
				// Число — у бейджі: він переживає обрізання довгої назви, а мета ні.
				it.meta, it.badge = "", row.Value
				it.role, it.payload = "stats", payloadTitle{ref: row.Title.Sources[0]}
			}
			items = append(items, it)
		}
	}
	return items
}
