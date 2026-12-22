package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"time"

	"github.com/basmanjacks/uaanime/internal/errs"
)

// MediaInfo — справжні висота кадру і тривалість файла; 0 — невідомо.
type MediaInfo struct {
	Height      int
	DurationSec float64
}

// ProbeFunc читає медіафайл. ErrFileDamaged — файл не читається як відео; будь-яка
// інша помилка означає лише «перевірити не вдалося».
type ProbeFunc func(ctx context.Context, path string) (MediaInfo, error)

const probeTimeout = 30 * time.Second

// FFProbe — ProbeFunc поверх ffprobe з PATH або nil, коли його немає.
func FFProbe() ProbeFunc {
	bin, err := exec.LookPath("ffprobe")
	if err != nil {
		return nil
	}
	return func(ctx context.Context, path string) (MediaInfo, error) {
		ctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		out, err := exec.CommandContext(ctx, bin, "-v", "error", "-select_streams", "v:0",
			"-show_entries", "format=duration:stream=height", "-of", "json", path).Output()
		if err != nil {
			var exit *exec.ExitError
			if ctx.Err() == nil && errors.As(err, &exit) {
				return MediaInfo{}, fmt.Errorf("ffprobe %s: %w", path, errs.ErrFileDamaged)
			}
			return MediaInfo{}, fmt.Errorf("ffprobe %s: %w", path, err)
		}
		return parseProbe(out)
	}
}

func parseProbe(out []byte) (MediaInfo, error) {
	var doc struct {
		Streams []struct {
			Height int `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return MediaInfo{}, fmt.Errorf("відповідь ffprobe: %w", err)
	}
	if len(doc.Streams) == 0 {
		return MediaInfo{}, fmt.Errorf("у файлі немає відео: %w", errs.ErrFileDamaged)
	}
	info := MediaInfo{Height: doc.Streams[0].Height}
	info.DurationSec, _ = strconv.ParseFloat(doc.Format.Duration, 64)
	return info, nil
}
