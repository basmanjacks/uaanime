package errs

import (
	"errors"
	"time"
)

// Reason — машинозчитувана причина збою: відповідь сайту каталогу або ReasonPlaying.
type Reason string

const (
	ReasonRateLimited Reason = "rate_limited"
	ReasonSiteDown    Reason = "site_down"
	ReasonBlocked     Reason = "blocked"
	ReasonTimeout     Reason = "timeout"
	// ReasonSearchDown — сайт відповідає, але пошук на ньому не виконується
	// (ErrSearchDown). Не ReasonSiteDown: сторінки тайтлів і відео працюють.
	ReasonSearchDown Reason = "search_down"
	// ReasonPlaying — не про сайт: серію саме дивляться (ErrPlaying).
	ReasonPlaying Reason = "playing"
	ReasonUnknown Reason = "unknown"
)

// ReasonForStatus визначає причину збою за кодом відповіді сайту.
func ReasonForStatus(code int) Reason {
	switch code {
	case 429:
		return ReasonRateLimited
	case 500, 502, 503, 504, 520, 521, 522, 523, 524, 525, 526, 527, 528, 529, 530:
		return ReasonSiteDown
	case 401, 403, 407, 451:
		return ReasonBlocked
	default:
		return ReasonUnknown
	}
}

// SiteError додає причину і затримку повтору, зберігаючи текст і клас помилки.
type SiteError struct {
	Reason     Reason
	RetryAfter time.Duration
	Err        error
}

func (e *SiteError) Error() string { return e.Err.Error() }
func (e *SiteError) Unwrap() error { return e.Err }

// ReasonOf повертає найпріоритетнішу причину і найбільшу затримку з дерева помилок.
func ReasonOf(err error) (Reason, time.Duration) {
	reason := ReasonUnknown
	var delay time.Duration
	var visit func(error)
	visit = func(err error) {
		if site, ok := err.(*SiteError); ok { //nolint:errorlint // обхід дерева вручну: кожен вузол перевіряється сам
			if reasonPriority(site.Reason) > reasonPriority(reason) {
				reason = site.Reason
			}
			delay = max(delay, site.RetryAfter)
		}
		switch e := err.(type) { //nolint:errorlint // те саме: розгортаємо по одному рівню
		case *classified:
			visit(e.cause)
			visit(e.Unwrap())
		case interface{ Unwrap() []error }:
			for _, child := range e.Unwrap() {
				visit(child)
			}
		case interface{ Unwrap() error }:
			visit(e.Unwrap())
		}
	}
	visit(err)
	if reason == ReasonUnknown {
		switch {
		case errors.Is(err, ErrPlaying):
			reason = ReasonPlaying
		case errors.Is(err, ErrSearchDown):
			reason = ReasonSearchDown
		}
	}
	return reason, delay
}

func reasonPriority(reason Reason) int {
	switch reason {
	case ReasonRateLimited:
		return 4
	case ReasonSiteDown:
		return 3
	case ReasonBlocked:
		return 2
	case ReasonTimeout:
		return 1
	default:
		return 0
	}
}
