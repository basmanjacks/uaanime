package i18n

import (
	"strconv"
	"strings"
)

// Рядки кошика, прибирання й заміни збережених серій (лише headless-команди).
const (
	MsgEpisodePlaying   = "серія зараз відтворюється — спробуй, коли додивишся"
	MsgOtherFilesystem  = "тека тайтлу лежить на іншому диску, ніж папка завантажень, — файли не перенесено"
	MsgFileDamaged      = "завантажений файл пошкоджено — стару версію залишено"
	MsgDurationMismatch = "нова версія має іншу тривалість — стару залишено; якщо зіпсована саме стара, прибери її через `uaanime remove`"
	MsgVoiceLoss        = "на диску є озвучення, а новий реліз без нього — не замінюю"
	MsgNoBetterQuality  = "вищої якості, ніж на диску, немає"
	MsgNotNeeded        = "серія на диску вже така, як треба, — замінювати нічого"
	MsgTrashMissing     = "такого запису в кошику немає"
	MsgTrashDamaged     = "запис кошика пошкоджено — його не чіпаю"
	MsgRestoreConflict  = "на місці файла вже щось лежить — нічого не відновлено"

	// MsgReplaced — скільки старих файлів прибрано і id операції кошика.
	MsgReplaced = "Замінено файлів: %d; старі в кошику 7 днів: %s"
	// MsgReplaceFailed — нову версію збережено, а стару прибрати не вдалося.
	MsgReplaceFailed = "Нову версію збережено, але стара лишилась поруч: %s"
	// MsgWouldSave — рядок `upgrade --dry-run`: серія, студія, тип, якість.
	MsgWouldSave = "Серія %d: взяв би %s (%s), %s"
	// MsgWouldReplace — файл, який пішов би в кошик (--dry-run).
	MsgWouldReplace   = "  у кошик: %s"
	MsgUpgradeSkipped = "Серія %d: %s"
	MsgUpgradeNothing = "немає серій, які варто замінити"

	MsgRemoved         = "Прибрано в кошик: %s"
	MsgRemovedID       = "Повернути: uaanime trash restore %s"
	MsgWouldRemove     = "Прибрав би в кошик: %s"
	MsgRemoveKept      = "Не чіпаю (файл не від uaanime): %s"
	MsgTrashEmpty      = "кошик порожній"
	MsgRestored        = "Повернуто: %s"
	MsgWouldRestore    = "Повернув би: %s"
	MsgPurged          = "Видалено назавжди: %s (%s)"
	MsgWouldPurge      = "Видалив би назавжди: %s (%s)"
	MsgPurgeSkipped    = "Пропущено %s: %s"
	MsgPurgeNothing    = "видаляти нічого"
	MsgTrashDamagedRow = "%s\tпошкоджений запис"
)

// EpisodeList — «серія 5» або «серії 1, 2, 3»; повтори (кілька файлів однієї
// серії) зливаються.
func EpisodeList(nums []int) string {
	var parts []string
	for i, n := range nums {
		if i == 0 || nums[i-1] != n {
			parts = append(parts, strconv.Itoa(n))
		}
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return "серія " + parts[0]
	}
	return "серії " + strings.Join(parts, ", ")
}
