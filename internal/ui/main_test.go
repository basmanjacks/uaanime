package ui

import (
	"os"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// Таймери екрана (статус гасне за 3 с, тік знімка щосекунди) у тестах у сто
// разів коротші: порядок повідомлень той самий, а пакет не чекає хвилинами.
func TestMain(m *testing.M) {
	tick = func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd { return tea.Tick(d/100, fn) }
	os.Exit(m.Run())
}
