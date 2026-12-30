package errs

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestReasonForStatus(t *testing.T) {
	tests := []struct {
		want  Reason
		codes []int
	}{
		{ReasonRateLimited, []int{429}},
		{ReasonSiteDown, []int{500, 502, 503, 504, 520, 521, 522, 523, 524, 525, 526, 527, 528, 529, 530}},
		{ReasonBlocked, []int{401, 403, 407, 451}},
		{ReasonUnknown, []int{0, 200, 404, 501, 505, 519, 531}},
	}
	for _, tt := range tests {
		for _, code := range tt.codes {
			if got := ReasonForStatus(code); got != tt.want {
				t.Errorf("ReasonForStatus(%d) = %q, очікував %q", code, got, tt.want)
			}
		}
	}
}

func TestReasonOf(t *testing.T) {
	blocked := &SiteError{Reason: ReasonBlocked, RetryAfter: 2 * time.Minute, Err: ErrProvider}
	limited := &SiteError{Reason: ReasonRateLimited, RetryAfter: time.Minute, Err: ErrProvider}
	down := &SiteError{Reason: ReasonSiteDown, Err: ErrProvider}
	timeout := &SiteError{Reason: ReasonTimeout, Err: ErrOffline}

	tests := []struct {
		name  string
		err   error
		want  Reason
		delay time.Duration
	}{
		{"звичайна помилка", errors.New("збій розбору"), ReasonUnknown, 0},
		{"обгортка", fmt.Errorf("запит: %w", blocked), ReasonBlocked, 2 * time.Minute},
		{"класифіковане дерево", WithClass(ErrOffline, errors.Join(limited, blocked)), ReasonRateLimited, 2 * time.Minute},
		{"збій сайту перед блокуванням", errors.Join(down, blocked), ReasonSiteDown, 2 * time.Minute},
		{"блокування після тайм-ауту", errors.Join(timeout, blocked), ReasonBlocked, 2 * time.Minute},
		{"пошук не працює", fmt.Errorf("пошук: %w", ErrSearchDown), ReasonSearchDown, 0},
		{"сайт лежить, а не лише пошук", errors.Join(ErrSearchDown, down), ReasonSiteDown, 0},
		{"серію дивляться", fmt.Errorf("заміна: %w", ErrPlaying), ReasonPlaying, 0},
		{"невідома причина із затримкою", &SiteError{Reason: ReasonUnknown, RetryAfter: time.Second, Err: ErrProvider}, ReasonUnknown, time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, delay := ReasonOf(tt.err); got != tt.want || delay != tt.delay {
				t.Fatalf("ReasonOf(%v) = (%q, %v), очікував (%q, %v)", tt.err, got, delay, tt.want, tt.delay)
			}
		})
	}
}

func TestSiteErrorPreservesCause(t *testing.T) {
	cause := fmt.Errorf("запит: %w", ErrProvider)
	err := &SiteError{Reason: ReasonBlocked, Err: cause}
	if !errors.Is(err, ErrProvider) || err.Error() != cause.Error() {
		t.Fatalf("SiteError = %q, очікував текст %q і клас ErrProvider", err, cause)
	}
}
