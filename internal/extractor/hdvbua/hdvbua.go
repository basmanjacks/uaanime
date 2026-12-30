// Package hdvbua — екстрактор відеохоста hdvbua.pro (на ньому стоять плеєри
// кількох сайтів фільмів).
//
// Структура embed-сторінки, перевірена 2026-12-30: /vid/<id> і /embed/<id>[/<код
// сайту>] — HTML з new Playerjs({…}), потік у file: "https://sNN.hdvbua.pro/…/index.m3u8"
// (master-плейлист 1080/720/480, інколи H.265). У серіалу там JSON зі списком серій.
package hdvbua

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/extractor"
	"github.com/basmanjacks/uaanime/internal/httpx"
)

const host = "hdvbua.pro"

type Extractor struct {
	http *http.Client
}

func New(httpClient *http.Client) *Extractor {
	return &Extractor{http: httpClient}
}

func (e *Extractor) ID() string { return "hdvbua" }

func (e *Extractor) Handles(embed string) bool {
	return extractor.HostIs(embed, host)
}

var reFile = regexp.MustCompile(`file:\s*"(https?://[^"]+\.m3u8[^"]*)"`)

func (e *Extractor) Extract(ctx context.Context, embed, referer string) ([]extractor.Stream, error) {
	body, err := extractor.FetchEmbed(ctx, e.http, embed, referer, nil)
	if err != nil {
		return nil, fmt.Errorf("hdvbua: %w", err)
	}
	m := reFile.FindSubmatch(body)
	if m == nil {
		return nil, fmt.Errorf("hdvbua: у embed %q не знайдено file:\"…m3u8\" (хост змінив плеєр?): %w", embed, errs.ErrProvider)
	}
	streamURL := string(m[1])
	if !extractor.ValidStreamURL(streamURL) {
		return nil, fmt.Errorf("hdvbua: підозрілий URL потоку: %w", errs.ErrProvider)
	}
	return []extractor.Stream{{
		URL:     streamURL,
		Quality: 0, // master-плейлист, варіанти обирає плеєр
		Headers: map[string]string{
			// CDN наразі не перевіряє Referer; хост надсилаємо як безпечне типове значення.
			"Referer":    "https://" + host + "/",
			"User-Agent": httpx.UserAgent,
		},
	}}, nil
}

// FixtureTransport відповідає на будь-який запит до hdvbua.pro канонічною
// фікстурою embed.html. Чужі домени пропускає.
func FixtureTransport(dir string) http.RoundTripper {
	return extractor.FixtureTransport(host, dir)
}

// recordEmbedURL — embed канонічної фікстури («Сам удома», 1990, з uaserial).
const recordEmbedURL = "https://hdvbua.pro/embed/1693"

// RecordFixtures переписує embed.html з живого хоста (вручну, не в CI).
// Хост вписує в сторінку IP того, хто її відкрив, — у репозиторій він не йде.
func RecordFixtures(ctx context.Context, httpClient *http.Client, dir string) error {
	if err := extractor.RecordEmbed(ctx, httpClient, recordEmbedURL, dir, nil); err != nil {
		return err
	}
	path := filepath.Join(dir, "embed.html")
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, reVisitorIP.ReplaceAll(body, []byte(`"(ip)":"192.0.2.1"`)), 0o644)
}

var reVisitorIP = regexp.MustCompile(`"\(ip\)":\s*"[^"]*"`)
