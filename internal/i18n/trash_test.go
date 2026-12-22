package i18n

import (
	"fmt"
	"testing"

	"github.com/basmanjacks/uaanime/internal/errs"
)

// Коди — частина контракту: за ними бот вирішує, повторити чи відступитися.
func TestTrashErrorCodes(t *testing.T) {
	for _, c := range []struct {
		err   error
		code  string
		retry bool
	}{
		{errs.ErrPlaying, "playing", true},
		{errs.ErrOtherFilesystem, "other_filesystem", false},
		{errs.ErrFileDamaged, "file_damaged", true},
		{errs.ErrDurationMismatch, "duration_mismatch", false},
		{errs.ErrVoiceLoss, "voice_loss", false},
		{errs.ErrNoBetterQuality, "no_better_quality", false},
		{errs.ErrNotNeeded, "not_needed", false},
		{errs.ErrTrashMissing, "trash_missing", false},
		{errs.ErrTrashDamaged, "trash_damaged", false},
		{errs.ErrRestoreConflict, "restore_conflict", false},
	} {
		err := fmt.Errorf("серія 1: %w", c.err)
		if ErrorCode(err) != c.code || ErrorRetryable(err) != c.retry || ErrorText(err) == MsgOperationFailed {
			t.Errorf("%v: code=%q retryable=%v text=%q", c.err, ErrorCode(err), ErrorRetryable(err), ErrorText(err))
		}
	}
}

func TestEpisodeList(t *testing.T) {
	for want, nums := range map[string][]int{"": nil, "серія 5": {5, 5}, "серії 1, 2, 4": {1, 2, 2, 4}} {
		if got := EpisodeList(nums); got != want {
			t.Errorf("EpisodeList(%v) = %q, очікував %q", nums, got, want)
		}
	}
}
