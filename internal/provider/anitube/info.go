package anitube

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/basmanjacks/uaanime/internal/provider"
)

// Info читає назву й метадані одним запитом до сторінки тайтлу.
// Перевірено 2026-11-30: мітки лежать у div.rcol div.story_c_r,
// рейтинг — у div.lexington-box, у форматі «9.4/10 (1173)».
func (c *Client) Info(ctx context.Context, ref provider.TitleRef) (provider.TitleInfo, error) {
	page, pageURL, err := c.titlePage(ctx, ref.Slug)
	if err != nil {
		return provider.TitleInfo{}, err
	}
	doc, name, err := parseNamedTitlePage(page, pageURL)
	if err != nil {
		return provider.TitleInfo{}, err
	}

	info := provider.TitleInfo{
		TitleRef:     provider.TitleRef{Provider: c.ID(), Slug: ref.Slug, URL: pageURL, Name: name},
		OriginalName: originalTitleName(doc),
	}
	labels := doc.Find("div.rcol div.story_c_r > strong")
	if year, err := strconv.Atoi(fieldAfterStrong(labels, "Рік виходу аніме:")); err == nil {
		info.Year = year
	}
	if genres := fieldAfterStrong(labels, "Жанр:"); genres != "" {
		info.Genres = strings.Split(genres, ",")
	}
	info.EpAired, info.EpTotal = parseTitleEpisodes(fieldAfterStrong(labels, "Серій:"))
	rating := provider.CleanText(doc.Find("div.lexington-box").First().Text())
	if match := reRating.FindStringSubmatch(rating); match != nil {
		if value, err := strconv.ParseFloat(strings.ReplaceAll(match[1], ",", "."), 64); err == nil {
			info.Rating = value
		}
		if votes, err := strconv.Atoi(match[2]); err == nil {
			info.Votes = votes
		}
	}
	base, _ := url.Parse(baseURL)
	info.Poster = titlePoster(doc, base)
	info.Related = relatedTitles(doc, base, ref.Slug)
	return provider.CleanInfo(info), nil
}

// Перевірено 2026-11-30: після <strong> ідуть текстові вузли та посилання;
// значення закінчується перед <hr> або наступним <strong>.
func fieldAfterStrong(labels *goquery.Selection, label string) string {
	var value strings.Builder
	stop := goquery.Single("hr, strong")
	labels.EachWithBreak(func(_ int, strong *goquery.Selection) bool {
		if provider.CleanText(strong.Text()) != label {
			return true
		}
		empty := strong.Slice(0, 0)
		for node := strong.Nodes[0].NextSibling; node != nil; node = node.NextSibling {
			if stop.Match(node) {
				break
			}
			value.WriteString(empty.AddNodes(node).Text())
		}
		return false
	})
	return provider.CleanText(value.String())
}

// Перевірено 2026-11-30: поле «Серій» містить кількість або «N з M»,
// іноді з тривалістю чи приміткою. Нечисловий M означає невідому кількість.
func parseTitleEpisodes(value string) (int, int) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return 0, 0
	}
	aired, err := strconv.ParseUint(fields[0], 10, strconv.IntSize-1)
	if err != nil {
		return 0, 0
	}
	if len(fields) < 2 || fields[1] != "з" {
		return int(aired), int(aired)
	}
	if len(fields) >= 3 {
		if total, err := strconv.ParseUint(fields[2], 10, strconv.IntSize-1); err == nil {
			return int(aired), int(total)
		}
	}
	return int(aired), 0
}

// Перевірено 2026-11-30: twitter-link передає дві назви в параметрі text
// і додає URL сторінки, email-link передає назви в subject.
func originalTitleName(doc *goquery.Document) string {
	text := shareValue(doc.Find("a.twitter-link[href]"), "text")
	if text == "" {
		text = shareValue(doc.Find("a.email-link[href]"), "subject")
	}
	if end := strings.LastIndexByte(text, ' '); end >= 0 {
		link, err := url.Parse(text[end+1:])
		if err == nil && link.Host != "" && (link.Scheme == "https" || link.Scheme == "http") {
			text = text[:end]
		}
	}
	_, original, _ := strings.Cut(text, " / ")
	return original
}

func shareValue(links *goquery.Selection, key string) string {
	href, _ := links.First().Attr("href")
	_, query, _ := strings.Cut(href, "?")
	for param := range strings.SplitSeq(query, "&") {
		name, raw, _ := strings.Cut(param, "=")
		if name == key {
			if value, err := url.QueryUnescape(raw); err == nil {
				return provider.CleanText(value)
			}
		}
	}
	return ""
}

// Перевірено 2026-11-30: постер у span.story_post img[src], запасне
// джерело — meta[property="og:image"] з адресою в content.
func titlePoster(doc *goquery.Document, base *url.URL) string {
	src, _ := doc.Find("span.story_post img[src]").First().Attr("src")
	og, _ := doc.Find(`meta[property="og:image"]`).First().Attr("content")
	for _, raw := range []string{src, og} {
		if link := sameHostURL(base, raw); link != nil && link.Scheme == "https" {
			return link.String()
		}
	}
	return ""
}

// Перевірено 2026-11-30: посилання обгортає article.news.fran, назва в
// span.link або, якщо підпису немає, в alt зображення.
func relatedTitles(doc *goquery.Document, base *url.URL, current string) []provider.TitleRef {
	seen := map[string]bool{current: true}
	var related []provider.TitleRef
	doc.Find("a[href] > article.news.fran").Each(func(_ int, article *goquery.Selection) {
		href, _ := article.Parent().Attr("href")
		link := sameHostURL(base, href)
		if link == nil {
			return
		}
		slug, ok := strings.CutSuffix(strings.TrimPrefix(link.Path, "/"), ".html")
		if !ok || seen[slug] {
			return
		}
		ref, err := RefFromSlug(slug)
		if err != nil {
			return
		}
		ref.Name = provider.CleanText(article.Find("span.link").First().Text())
		if ref.Name == "" {
			ref.Name, _ = article.Find("img[alt]").First().Attr("alt")
		}
		seen[slug] = true
		related = append(related, ref)
	})
	return related
}

func sameHostURL(base *url.URL, raw string) *url.URL {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	link, err := base.Parse(raw)
	if err != nil || link.User != nil || !strings.EqualFold(link.Host, base.Host) {
		return nil
	}
	if link.Scheme != "https" && link.Scheme != "http" {
		return nil
	}
	return link
}
