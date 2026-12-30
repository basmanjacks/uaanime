package i18n

import "fmt"

// Рядки завантаження серій на диск. CLI — Msg*, TUI — TuiDl*/TuiSetDl*.
const (
	MsgDiskFull          = "недостатньо місця на диску"
	MsgNoWriteAccess     = "немає доступу на запис у папку завантажень"
	MsgDownloadCancelled = "Завантаження скасовано"
	MsgStreamEncrypted   = "цей потік зашифровано — зберегти його не можна, але можна дивитись онлайн"
	MsgStreamUnsupported = "формат цього потоку не підтримується для збереження"
	MsgStreamExpired     = "посилання на відео застаріло — спробуй ще раз"
	MsgAlreadySaved      = "уже збережено в цій якості"
	MsgSavedFileMissing  = "збереженого файла вже немає — онови список завантажень"
	MsgDownloadBusy      = "інше завантаження цього тайтлу триває"
	// MsgDownloadStalled — завантаження надто довго не отримувало жодного байта.
	MsgDownloadStalled = "завантаження зависло: дані надто довго не надходили — спробуй ще раз"
	// MsgDownloadEpisodeFailed — серія діапазону `download N-M`, що не вдалася.
	MsgDownloadEpisodeFailed = "%s — не завантажилось: %s"
	MsgDownloadProgress      = "%s · %s · %d%% · %s / %s · %s/с · залишилось %s"
	MsgDownloadDone          = "Збережено: %s"
	// MsgDirAnime і MsgDirFilms — чия папка в рядках MsgDownloadDir*.
	MsgDirAnime               = "завантаження"
	MsgDirFilms               = "фільми"
	MsgDownloadDirLine        = "%s: %s (вільно %s)"
	MsgDownloadDirNew         = "%s: %s (папку буде створено при першому завантаженні)"
	MsgDownloadDirNoWrite     = "%s: %s (немає доступу на запис)"
	MsgDownloadQualityMissing = "якості %dp немає; є: %s"
	MsgDownloadQualityAuto    = "авто"
	// MsgDownloadDryRunLine — рядок `download --dry-run`: якість і розмір.
	MsgDownloadDryRunLine = "%s\t%s"
	// MsgDownloadDryRunEpisode — заголовок серії в діапазоні `download N-M --dry-run`.
	MsgDownloadDryRunEpisode = "%s:"
	// MsgDownloadsEmpty — `downloads` без жодного збереженого файла.
	MsgDownloadsEmpty = "збереженого немає"
	// MsgDownloadsUnknownRelease — файл без службового файла: студія й тип
	// невідомі.
	MsgDownloadsUnknownRelease = "переклад невідомий"

	TuiDlItem           = "Завантаження"
	TuiDlTitle          = "Завантаження"
	TuiDlQualityTitle   = "Завантажити · %s"
	TuiDlSizeApprox     = "~%s"
	TuiDlSizeUnknown    = "розмір невідомий"
	TuiDlSizeNote       = "Розмір приблизний: оцінка за бітрейтом і тривалістю"
	TuiDlFolder         = "Папка: %s"
	TuiDlBlockNow       = "Зараз"
	TuiDlBadgeQueued    = "у черзі"
	TuiDlBadgePreparing = "готую"
	TuiDlBadgeActive    = "завантажую %d%%"
	TuiDlBadgeSaved     = "на диску"
	TuiDlBadgeFailed    = "не завантажилось"
	TuiDlBadgeCancelled = "скасовано"
	TuiDlMetaRate       = "%s/с · ~%s"
	TuiDlHomeBadge      = "%d з %d · %d%%"
	TuiDlPreparing      = "Готую завантаження…"
	TuiDlQueued         = "%s у черзі · %s"
	TuiDlSaved          = "%s — збережено · %s · %s"
	TuiDlFailed         = "%s — не завантажилось: %s"
	TuiDlAlready        = "%s уже на диску в цьому перекладі й якості"
	TuiDlPlayingLocal   = "Граю з диска"
	TuiDlCancelled      = "%s — завантаження скасовано"
	TuiDlQuitWarn       = "Завантаження триває · ще раз — перервати й вийти"
	TuiDlUnavailable    = "Завантаження недоступні"
	TuiDlPathBusy       = "Спершу дочекайся або скасуй завантаження"
	TuiDlPathNoWrite    = "Немає доступу на запис: %s"
	TuiDlPathNoteHome   = "~ розгортається в домашню теку"
	TuiDlPathNoteCreate = "Папку буде створено автоматично"
	TuiDlPathNoteSub    = "Для кожного тайтлу — своя підпапка"
	TuiDlFolderNote     = "Для кожного тайтлу створюється своя підпапка"
	TuiSetDlFolder      = "Папка аніме"
	TuiSetFilmsFolder   = "Папка фільмів"
	TuiBlockDownloads   = "Завантаження"
	TuiActionDownload   = "зберегти"
	TuiActionRemove     = "прибрати"
	TuiActionSave       = "зберегти"
	TuiActionCancel     = "скасувати"
	TuiActionDownloads  = "завантаження"
)

// Downloads — «3 завантаження» за українським правилом множини.
func Downloads(n int) string {
	return fmt.Sprintf("%d %s", n, plural(n, "завантаження", "завантаження", "завантажень"))
}

// ActiveDownloads — «1 активне», «2 активних».
func ActiveDownloads(n int) string {
	return fmt.Sprintf("%d %s", n, plural(n, "активне", "активних", "активних"))
}

// QueuedDownloads — «2 у черзі».
func QueuedDownloads(n int) string {
	return fmt.Sprintf("%d у черзі", n)
}

// QualitySize — розмір варіанта якості: точний, «~оцінка» або «розмір невідомий».
func QualitySize(bytes int64, exact bool) string {
	switch {
	case bytes <= 0:
		return TuiDlSizeUnknown
	case exact:
		return Bytes(bytes)
	default:
		return fmt.Sprintf(TuiDlSizeApprox, Bytes(bytes))
	}
}

// QualityLabel — «1080p» або «авто» для невідомої якості.
func QualityLabel(height int) string {
	if height <= 0 {
		return MsgDownloadQualityAuto
	}
	return fmt.Sprintf("%dp", height)
}

// Bytes — розмір словами: «1,2 ГБ», «610 МБ», «0 Б». Кома як десятковий
// роздільник, бо це український текст; один знак після коми лише до 10,
// далі цілі — точніше людина все одно не читає.
func Bytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d Б", n)
	}
	units := []string{"КБ", "МБ", "ГБ", "ТБ"}
	value := float64(n)
	idx := -1
	for value >= unit && idx < len(units)-1 {
		value /= unit
		idx++
	}
	if value < 10 {
		s := fmt.Sprintf("%.1f", value)
		if len(s) > 2 && s[len(s)-2:] == ".0" {
			s = s[:len(s)-2]
		}
		for i := range s {
			if s[i] == '.' {
				s = s[:i] + "," + s[i+1:]
				break
			}
		}
		return s + " " + units[idx]
	}
	return fmt.Sprintf("%.0f %s", value, units[idx])
}
