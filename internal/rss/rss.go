package rss

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/PuerkitoBio/goquery"
	"github.com/mmcdole/gofeed"
)

// DefaultDescriptionMaxChars is the default upper bound applied to stored
// descriptions when description storage is enabled. Zero means unlimited.
const DefaultDescriptionMaxChars = 1000

const maxBufferedFeedBytes int64 = 10 << 20

type FeedArticle struct {
	Title         string
	URL           string
	PublishedDate *time.Time
	Categories    []string
	Keywords      string
	Description   string
}

// ParseOptions controls optional metadata extraction during feed parsing.
// All metadata options are opt-in and default to disabled.
type ParseOptions struct {
	StoreDescriptions   bool
	StoreKeywords       bool
	DescriptionMaxChars int
}

type FeedParseError struct {
	Message string
}

func (e FeedParseError) Error() string {
	return e.Message
}

// Fetcher fetches and parses RSS/Atom feeds.
type Fetcher struct {
	client *http.Client
}

// NewFetcher creates a Fetcher with the given HTTP client.
func NewFetcher(client *http.Client) *Fetcher {
	return &Fetcher{client: client}
}

// ParseFeed parses a feed with optional metadata collection disabled.
func (f *Fetcher) ParseFeed(ctx context.Context, feedURL string) ([]FeedArticle, error) {
	return f.ParseFeedWithOptions(ctx, feedURL, ParseOptions{
		StoreDescriptions:   false,
		StoreKeywords:       false,
		DescriptionMaxChars: DefaultDescriptionMaxChars,
	})
}

// ParseFeedWithOptions parses a feed, optionally extracting the first
// meaningful description/content paragraph and repeated <keyword> values.
func (f *Fetcher) ParseFeedWithOptions(ctx context.Context, feedURL string, options ParseOptions) ([]FeedArticle, error) {
	if options.StoreDescriptions && options.DescriptionMaxChars < 0 {
		return nil, FeedParseError{Message: "description maximum must be zero or greater"}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, FeedParseError{Message: fmt.Sprintf("failed to create request: %v", err)}
	}
	response, err := f.client.Do(req)
	if err != nil {
		return nil, FeedParseError{Message: fmt.Sprintf("failed to fetch feed: %v", err)}
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "close: %v\n", err)
		}
	}()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, FeedParseError{Message: fmt.Sprintf("failed to fetch feed: status %d", response.StatusCode)}
	}

	var (
		feed        *gofeed.Feed
		keywordSets [][]string
		keywordBody boundedKeywordFeedBuffer
	)
	parser := gofeed.NewParser()
	if options.StoreKeywords {
		feed, err = parser.Parse(io.TeeReader(response.Body, &keywordBody))
		if err == nil && !keywordBody.exceeded {
			// Keyword extraction is supplementary. A failure here must not regress
			// a feed that gofeed parsed successfully.
			keywordSets, _ = parseKeywordSets(keywordBody.Bytes())
		}
	} else {
		feed, err = parser.Parse(response.Body)
	}
	if err != nil {
		return nil, FeedParseError{Message: fmt.Sprintf("failed to parse feed: %v", err)}
	}

	var articles []FeedArticle
	for index, item := range feed.Items {
		title := strings.TrimSpace(item.Title)
		link := strings.TrimSpace(item.Link)
		if title == "" || link == "" {
			continue
		}
		article := FeedArticle{
			Title:         title,
			URL:           link,
			PublishedDate: pickPublishedDate(item),
			Categories:    item.Categories,
		}
		if options.StoreKeywords && index < len(keywordSets) {
			article.Keywords = strings.Join(keywordSets[index], ",")
		}
		if options.StoreDescriptions {
			article.Description = selectDescription(item.Description, item.Content, options.DescriptionMaxChars)
		}
		articles = append(articles, article)
	}

	return articles, nil
}

type boundedKeywordFeedBuffer struct {
	body     bytes.Buffer
	exceeded bool
}

func (buffer *boundedKeywordFeedBuffer) Write(data []byte) (int, error) {
	if buffer.exceeded {
		return len(data), nil
	}
	remaining := maxBufferedFeedBytes - int64(buffer.body.Len())
	if int64(len(data)) > remaining {
		if remaining > 0 {
			_, _ = buffer.body.Write(data[:int(remaining)])
		}
		buffer.exceeded = true
		return len(data), nil
	}
	_, err := buffer.body.Write(data)
	return len(data), err
}

func (buffer *boundedKeywordFeedBuffer) Bytes() []byte {
	return buffer.body.Bytes()
}

// parseKeywordSets extracts repeated direct child <keyword> elements from each
// top-level <item> or <entry>, preserving feed item order.
func parseKeywordSets(body []byte) ([][]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(body))
	var (
		sets           [][]string
		current        []string
		keywordText    strings.Builder
		depth          int
		containerDepth int
		keywordDepth   int
	)

	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return sets, nil
			}
			return nil, err
		}

		switch element := token.(type) {
		case xml.StartElement:
			depth++
			if containerDepth == 0 && (element.Name.Local == "item" || element.Name.Local == "entry") {
				containerDepth = depth
				current = nil
				continue
			}
			if containerDepth > 0 && depth == containerDepth+1 && element.Name.Local == "keyword" {
				keywordDepth = depth
				keywordText.Reset()
			}
		case xml.CharData:
			if keywordDepth > 0 {
				keywordText.Write([]byte(element))
			}
		case xml.EndElement:
			if keywordDepth == depth && element.Name.Local == "keyword" {
				if keyword := strings.TrimSpace(keywordText.String()); keyword != "" {
					current = append(current, keyword)
				}
				keywordDepth = 0
			}
			if containerDepth == depth && (element.Name.Local == "item" || element.Name.Local == "entry") {
				sets = append(sets, current)
				containerDepth = 0
				current = nil
			}
			depth--
		}
	}
}

var blankLinePattern = regexp.MustCompile(`\r?\n[\t ]*\r?\n+`)

func selectDescription(description string, content string, maxChars int) string {
	selected := firstMeaningfulParagraph(description)
	if selected == "" {
		selected = firstMeaningfulParagraph(content)
	}
	return limitAtWordBoundary(selected, maxChars)
}

func firstMeaningfulParagraph(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}

	if !strings.Contains(raw, "<") {
		blocks := blankLinePattern.Split(html.UnescapeString(raw), -1)
		for _, block := range blocks {
			if text := normalizeWhitespace(block); text != "" {
				return text
			}
		}
		return ""
	}

	document, err := goquery.NewDocumentFromReader(strings.NewReader(raw))
	if err != nil {
		return normalizeWhitespace(html.UnescapeString(raw))
	}
	document.Find("script, style").Remove()

	var paragraph string
	document.Find("p").EachWithBreak(func(_ int, selection *goquery.Selection) bool {
		paragraph = normalizeWhitespace(selection.Text())
		return paragraph == ""
	})
	if paragraph != "" {
		return paragraph
	}
	return normalizeWhitespace(document.Text())
}

func normalizeWhitespace(value string) string {
	return strings.Join(strings.Fields(html.UnescapeString(value)), " ")
}

func limitAtWordBoundary(value string, maxChars int) string {
	if value == "" || maxChars == 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= maxChars {
		return value
	}
	if maxChars == 1 {
		return "…"
	}

	cutoff := maxChars - 1
	boundary := cutoff
	foundBoundary := unicode.IsSpace(runes[cutoff])
	lookbackStart := max(cutoff-32, 0)
	for index := cutoff - 1; !foundBoundary && index >= lookbackStart; index-- {
		switch {
		case unicode.IsPunct(runes[index]):
			boundary = index + 1
			foundBoundary = true
		case unicode.IsSpace(runes[index]):
			boundary = index
			foundBoundary = true
		}
	}
	prefix := strings.TrimSpace(string(runes[:boundary]))
	if prefix == "" {
		prefix = string(runes[:cutoff])
	}
	return prefix + "…"
}

func (f *Fetcher) DiscoverFeedURL(ctx context.Context, blogURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, blogURL, nil)
	if err != nil {
		return "", fmt.Errorf("discover feed: %w", err)
	}
	response, err := f.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("discover feed: %w", err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "close: %v\n", err)
		}
	}()
	if response.StatusCode >= 500 {
		return "", FeedParseError{Message: fmt.Sprintf("discover feed: server error status %d", response.StatusCode)}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// Client errors (4xx) are not transient — just means no feed at this URL.
		return "", nil
	}

	// If the URL already returns a feed content-type, return it directly.
	contentType := response.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil {
		// Only accept explicit feed types, not generic XML (to avoid sitemap false positives).
		if mediaType == "application/rss+xml" || mediaType == "application/atom+xml" || mediaType == "application/feed+json" {
			return blogURL, nil
		}
	}

	base, err := url.Parse(blogURL)
	if err != nil {
		return "", fmt.Errorf("discover feed: %w", err)
	}

	doc, err := goquery.NewDocumentFromReader(response.Body)
	if err != nil {
		return "", fmt.Errorf("discover feed: parse HTML: %w", err)
	}

	feedTypes := []string{
		"application/rss+xml",
		"application/atom+xml",
		"application/feed+json",
		"application/xml",
		"text/xml",
	}

	for _, feedType := range feedTypes {
		selection := doc.Find(fmt.Sprintf("link[rel='alternate'][type='%s']", feedType)).First()
		if selection.Length() == 0 {
			// Also check rel="self" for feeds that use self-referencing links.
			selection = doc.Find(fmt.Sprintf("link[rel='self'][type='%s']", feedType)).First()
		}
		if selection.Length() == 0 {
			continue
		}
		href, exists := selection.Attr("href")
		if !exists {
			continue
		}
		resolved := resolveURL(base, href)
		if resolved != "" {
			return resolved, nil
		}
	}

	commonPaths := []string{
		"/feed",
		"/feed/",
		"/rss",
		"/rss/",
		"/feed.xml",
		"/rss.xml",
		"/atom.xml",
		"/index.xml",
	}

	for _, path := range commonPaths {
		resolved := resolveURL(base, path)
		if resolved == "" {
			continue
		}
		ok, err := f.isValidFeed(ctx, resolved)
		if err == nil && ok {
			return resolved, nil
		}
	}

	return "", nil
}

func (f *Fetcher) isValidFeed(ctx context.Context, feedURL string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return false, err
	}
	response, err := f.client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "close: %v\n", err)
		}
	}()
	if response.StatusCode != http.StatusOK {
		return false, nil
	}

	parser := gofeed.NewParser()
	feed, err := parser.Parse(response.Body)
	if err != nil {
		return false, err
	}

	return len(feed.Items) > 0 || strings.TrimSpace(feed.Title) != "", nil
}

func resolveURL(base *url.URL, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	parsed, err := url.Parse(href)
	if err != nil {
		return ""
	}
	return base.ResolveReference(parsed).String()
}

func pickPublishedDate(item *gofeed.Item) *time.Time {
	if item == nil {
		return nil
	}
	if item.PublishedParsed != nil {
		return item.PublishedParsed
	}
	if item.UpdatedParsed != nil {
		return item.UpdatedParsed
	}
	return nil
}

func IsFeedError(err error) bool {
	var parseErr FeedParseError
	return errors.As(err, &parseErr)
}
