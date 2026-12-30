package i18n

import (
	"errors"
	"fmt"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// ErrorText — єдине відображення класу помилки в текст для людини.
// І CLI, і TUI показують помилки лише через нього: інакше кожен шар мав би
// власну (розбіжну) таблицю класів, а правило «offline / провайдер / немає
// потоку — три різні повідомлення» трималося б на дисципліні.
//
// Результат проходить через provider.CleanText, бо помилки цитують недовірені
// рядки: embed-URL, адресу потоку, тіло відповіді сайту. Це остання точка
// перед терміналом, тому саме тут ESC-послідовність із чужої сторінки
// перестає бути здатною перемалювати чужий екран.
func ErrorText(err error) string {
	return provider.CleanText(classify(err).text)
}

// ErrorCode — машинний код того самого класу помилки для `--json`. Коди —
// контракт для скриптів: їх не перекладають і не перейменовують.
func ErrorCode(err error) string {
	return classify(err).code
}

// ErrorRetryable визначає, чи варто повторити операцію за класом або причиною збою.
func ErrorRetryable(err error) bool {
	if classify(err).retryable {
		return true
	}
	reason, _ := errs.ReasonOf(err)
	switch reason {
	case errs.ReasonRateLimited, errs.ReasonSiteDown, errs.ReasonTimeout:
		return true
	default:
		return false
	}
}

// Коди помилок headless-команд під --json. Частина з них не має сентинела:
// CodeUsage, CodeInternal і CodeNothingToContinue ставить сам CLI.
const (
	CodeUsage              = "usage"
	CodeInternal           = "internal"
	CodeOffline            = "offline"
	CodeProvider           = "provider"
	CodeNoStream           = "no_stream"
	CodeSeriesUnsupported  = "series_unsupported"
	CodeHostUnsupported    = "host_unsupported"
	CodeReleaseUnavailable = "release_unavailable"
	CodeQualityMissing     = "quality_missing"
	CodeCancelled          = "cancelled"
	CodeLayoutConflict     = "layout_conflict"
	CodeStalled            = "stalled"
	CodeNothingToContinue  = "nothing_to_continue"
	CodePlaying            = "playing"
	CodeOtherFilesystem    = "other_filesystem"
	CodeFileDamaged        = "file_damaged"
	CodeDurationMismatch   = "duration_mismatch"
	CodeVoiceLoss          = "voice_loss"
	CodeNoBetterQuality    = "no_better_quality"
	CodeNotNeeded          = "not_needed"
	CodeTrashMissing       = "trash_missing"
	CodeTrashDamaged       = "trash_damaged"
	CodeRestoreConflict    = "restore_conflict"
)

type errorClass struct {
	sentinel  error
	code      string
	text      string
	retryable bool
}

// errorClasses — єдина впорядкована таблиця класів, повідомлень і можливості повтору.
// Порядок важливий: перший збіг перемагає, тому підкласи (ErrHostUnsupported
// всередині ErrNoStream) стоять перед своїм загальним класом.
var errorClasses = []errorClass{
	{errs.ErrStoreBusy, "store_busy", MsgStoreBusy, true},
	{errs.ErrOffline, CodeOffline, MsgOffline, true},
	{errs.ErrSeries, CodeSeriesUnsupported, MsgSeriesUnsupported, false},
	{errs.ErrHostUnsupported, CodeHostUnsupported, MsgNoPlayableHost, false},
	{errs.ErrNoStream, CodeNoStream, MsgNoStream, false},
	{errs.ErrNoPlayer, "no_player", MsgNoPlayer, false},
	{errs.ErrPlayer, "player", MsgPlayerUnavailable, false},
	{errs.ErrDiskFull, "disk_full", MsgDiskFull, false},
	{errs.ErrNoWriteAccess, "no_write_access", MsgNoWriteAccess, false},
	{errs.ErrCancelled, CodeCancelled, MsgDownloadCancelled, false},
	{errs.ErrEncryptedStream, "stream_encrypted", MsgStreamEncrypted, false},
	{errs.ErrUnsupportedStream, "stream_unsupported", MsgStreamUnsupported, false},
	{errs.ErrStreamExpired, "stream_expired", MsgStreamExpired, true},
	{errs.ErrStalled, CodeStalled, MsgDownloadStalled, true},
	{errs.ErrAlreadySaved, "already_saved", MsgAlreadySaved, false},
	{errs.ErrSavedFileMissing, "saved_file_missing", MsgSavedFileMissing, false},
	{errs.ErrDownloadBusy, "download_busy", MsgDownloadBusy, true},
	{errs.ErrReleaseUnavailable, CodeReleaseUnavailable, MsgReleaseUnavailable, false},
	{errs.ErrQualityMissing, CodeQualityMissing, MsgQualityMissing, false},
	{errs.ErrLayoutConflict, CodeLayoutConflict, MsgLayoutConflict, false},
	{errs.ErrPlaying, CodePlaying, MsgEpisodePlaying, true},
	{errs.ErrOtherFilesystem, CodeOtherFilesystem, MsgOtherFilesystem, false},
	{errs.ErrFileDamaged, CodeFileDamaged, MsgFileDamaged, true},
	{errs.ErrDurationMismatch, CodeDurationMismatch, MsgDurationMismatch, false},
	{errs.ErrVoiceLoss, CodeVoiceLoss, MsgVoiceLoss, false},
	{errs.ErrNoBetterQuality, CodeNoBetterQuality, MsgNoBetterQuality, false},
	{errs.ErrNotNeeded, CodeNotNeeded, MsgNotNeeded, false},
	{errs.ErrTrashMissing, CodeTrashMissing, MsgTrashMissing, false},
	{errs.ErrTrashDamaged, CodeTrashDamaged, MsgTrashDamaged, false},
	{errs.ErrRestoreConflict, CodeRestoreConflict, MsgRestoreConflict, false},
	{errs.ErrSearchDown, CodeProvider, MsgSearchDown, true},
	{errs.ErrProvider, CodeProvider, MsgSourceUnavailable, false},
}

func classify(err error) errorClass {
	for _, c := range errorClasses {
		if errors.Is(err, c.sentinel) {
			return c
		}
	}
	return errorClass{code: CodeInternal, text: MsgOperationFailed}
}

// ErrorTextWithDebug keeps detailed causes opt-in and terminal-safe.
func ErrorTextWithDebug(err error, debug bool) string {
	text := ErrorText(err)
	if debug && err != nil {
		text += fmt.Sprintf("\n%s", provider.CleanText(err.Error()))
	}
	return text
}
