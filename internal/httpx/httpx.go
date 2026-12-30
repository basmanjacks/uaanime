// Package httpx — спільний HTTP-клієнт застосунку.
//
// Ідентичність клієнта наскрізна: той самий User-Agent використовується провайдерами,
// екстракторами і передається плеєру. Розбіжність UA між екстракцією і відтворенням —
// типова причина відмови відеохостів.
package httpx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/basmanjacks/uaanime/internal/errs"
)

const UserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7; rv:128.0) Gecko/20100101 Firefox/128.0"

// MaxBody — стеля читання тіла відповіді. Найбільша реальна сторінка (тайтл
// anitube) — 184 КБ, embed відеохоста — до 50 КБ; усе, що більше за 4 МБ, це
// або не той документ, або спроба вичерпати пам'ять недовіреним хостом.
const MaxBody = 4 << 20

func NewClient(rt http.RoundTripper) *http.Client {
	if rt == nil {
		// Бейджі домівки ходять чотирма воркерами на один хост; дефолтні
		// MaxIdleConnsPerHost=2 змушували б їх щоразу робити зайвий TLS-handshake.
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.MaxIdleConnsPerHost = 8
		rt = tr
	}
	return &http.Client{
		Timeout:   20 * time.Second,
		Transport: rt,
		// Недовірені сайти не можуть скерувати клієнт на інший хост або незахищений HTTP.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if req.URL.Scheme != "https" || req.URL.Host != via[0].URL.Host {
				return fmt.Errorf("httpx: редирект на %s заборонено: %w", req.URL.Redacted(), errs.ErrProvider)
			}
			return nil
		},
	}
}

// Classify — єдина таблиця «мережева помилка → клас застосунку». Dial, DNS і
// тайм-аути дають errs.ErrOffline, решта — errs.ErrProvider; UI показує на них
// різні тексти. Живе тут, а не в кожного викликача, бо і Do, і Fetcher
// (fetch.go) мусять класифікувати однаково: інакше той самий обрив мережі в
// плеєрі й у завантажувачі виглядав би для людини по-різному.
//
// what — коротка дія українською для контексту («читання відповіді»); порожній
// рядок опускається. err == nil повертає nil, щоб виклик писався одним рядком.
func Classify(u, what string, err error) error {
	if err == nil {
		return nil
	}
	class := errs.ErrProvider
	if errs.Offline(err) {
		class = errs.ErrOffline
	}
	if what == "" {
		return fmt.Errorf("%s: %w: %w", u, class, err)
	}
	return fmt.Errorf("%s: %s: %w: %w", u, what, class, err)
}

// Do виконує запит і повертає тіло, класифікуючи збої на три класи, які
// розрізняє UI: офлайн, зламане джерело, відсутність потоку (останній —
// справа викликача). Єдина точка читання HTTP-відповіді в застосунку:
// провайдери й екстрактори не мають дублювати цю класифікацію.
func Do(client *http.Client, req *http.Request) ([]byte, error) {
	res, err := client.Do(req)
	if err != nil {
		return nil, Classify(req.URL.String(), "", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		status := &StatusError{
			URL:        req.URL.String(),
			Code:       res.StatusCode,
			RetryAfter: ParseRetryAfter(res.Header.Get("Retry-After"), time.Now()),
		}
		return nil, fmt.Errorf("%w: %w", status, errs.ErrProvider)
	}
	// +1 байт понад ліміт: рівно MaxBody не відрізнити від обрізаного більшого тіла.
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxBody+1))
	if err != nil {
		return nil, Classify(req.URL.String(), "читання відповіді", err)
	}
	if len(body) > MaxBody {
		return nil, fmt.Errorf("%s: відповідь завелика (> %d байт): %w", req.URL, MaxBody, errs.ErrProvider)
	}
	return body, nil
}

// SiteErr додає до помилки сайту-каталогу машинозчитувану причину (errs.SiteError):
// статус відповіді або тайм-аут. Решта помилок і nil лишаються як є.
func SiteErr(err error) error {
	if err == nil {
		return nil
	}
	var status *StatusError
	if errors.As(err, &status) {
		return &errs.SiteError{Reason: errs.ReasonForStatus(status.Code), RetryAfter: status.RetryAfter, Err: err}
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return &errs.SiteError{Reason: errs.ReasonTimeout, Err: err}
	}
	return err
}

// ParseRetryAfter читає кількість секунд або HTTP-дату й обмежує затримку добою.
func ParseRetryAfter(v string, now time.Time) time.Duration {
	const limit = 24 * time.Hour
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if strings.Trim(v, "0123456789") == "" {
		seconds, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			// Рядок містить лише цифри, тому помилка означає переповнення.
			return limit
		}
		return time.Duration(min(seconds, uint64(limit/time.Second))) * time.Second
	}
	when, err := http.ParseTime(v)
	if err != nil {
		return 0
	}
	return min(max(when.Sub(now), 0), limit)
}

// ErrSkip повертає фікстурний RoundTripper, якщо запит не з його домену —
// MultiTransport тоді пробує наступний.
var ErrSkip = errors.New("httpx: транспорт не обробляє цей запит")

// FileResponse — відповідь 200 із вмістом файла: спільне тіло всіх фікстурних транспортів.
func FileResponse(path string) (*http.Response, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("фікстура %s: %w", filepath.Base(path), err)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(b)),
		Header:     http.Header{},
	}, nil
}

// MultiTransport перебирає транспорти по черзі; жодного мережевого fallback немає —
// у фікстурному режимі невідомий запит є помилкою, а не приводом піти в мережу.
type MultiTransport []http.RoundTripper

func (m MultiTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	for _, rt := range m {
		res, err := rt.RoundTrip(req)
		if errors.Is(err, ErrSkip) {
			continue
		}
		return res, err
	}
	return nil, errors.New("httpx: жоден фікстурний транспорт не обробив " + req.URL.String())
}
