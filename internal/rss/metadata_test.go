package rss

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const metadataFeed = `<?xml version="1.0"?><rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel>
<title>Metadata</title><item><title>First</title><link>https://example.com/1</link>
<description><![CDATA[<p>First &amp; useful paragraph.</p><p>Ignored.</p>]]></description>
<content:encoded><![CDATA[<p>Content fallback.</p>]]></content:encoded>
<keyword>alpha</keyword><keyword> beta </keyword><keyword> </keyword>
<category>News</category></item></channel></rss>`

func serveFeed(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestParseFeedMetadataDisabledByDefault(t *testing.T) {
	server := serveFeed(t, metadataFeed)
	articles, err := newTestFetcher().ParseFeed(context.Background(), server.URL)
	require.NoError(t, err)
	require.Len(t, articles, 1)
	require.Empty(t, articles[0].Description)
	require.Empty(t, articles[0].Keywords)
	require.Equal(t, []string{"News"}, articles[0].Categories)
}

func TestParseFeedMetadataOptionsAreIndependent(t *testing.T) {
	server := serveFeed(t, metadataFeed)
	ctx := context.Background()
	tests := []struct {
		name        string
		options     ParseOptions
		description string
		keywords    string
	}{
		{name: "disabled"},
		{name: "description only", options: ParseOptions{StoreDescriptions: true, DescriptionMaxChars: 1000}, description: "First & useful paragraph."},
		{name: "keywords only", options: ParseOptions{StoreKeywords: true}, keywords: "alpha,beta"},
		{name: "combined", options: ParseOptions{StoreDescriptions: true, StoreKeywords: true, DescriptionMaxChars: 1000}, description: "First & useful paragraph.", keywords: "alpha,beta"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			articles, err := newTestFetcher().ParseFeedWithOptions(ctx, server.URL, test.options)
			require.NoError(t, err)
			require.Len(t, articles, 1)
			require.Equal(t, test.description, articles[0].Description)
			require.Equal(t, test.keywords, articles[0].Keywords)
			require.Equal(t, []string{"News"}, articles[0].Categories)
		})
	}
}

func TestParseFeedKeywordLimitKeepsArticles(t *testing.T) {
	largeDescription := strings.Repeat("x", int(maxBufferedFeedBytes)+1)
	feed := `<?xml version="1.0"?><rss version="2.0"><channel>` +
		`<title>Large feed</title><item><title>Kept</title>` +
		`<link>https://example.com/kept</link><keyword>omitted</keyword><description>` +
		largeDescription + `</description></item></channel></rss>`
	server := serveFeed(t, feed)

	articles, err := newTestFetcher().ParseFeedWithOptions(context.Background(), server.URL, ParseOptions{StoreKeywords: true})
	require.NoError(t, err)
	require.Len(t, articles, 1)
	require.Equal(t, "Kept", articles[0].Title)
	require.Empty(t, articles[0].Keywords)
}

func TestDescriptionSelectionAndNormalization(t *testing.T) {
	tests := []struct {
		name        string
		description string
		content     string
		want        string
	}{
		{name: "description wins", description: `<p>Preferred&nbsp;paragraph.</p><p>Later.</p>`, content: `<p>Fallback.</p>`, want: "Preferred paragraph."},
		{name: "markup only falls back", description: `<p><script>ignore()</script> </p><style>p{}</style>`, content: `<p>Useful <strong>content</strong>.</p>`, want: "Useful content."},
		{name: "plain text block", description: " First line\ncontinues.\n\nSecond block.", want: "First line continues."},
		{name: "empty", description: "  ", content: `<script>ignore()</script>`, want: ""},
		{name: "product hunt shaped atom content", content: `<p>Firebase for Agents</p><p>Discussion | Link</p>`, want: "Firebase for Agents"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, selectDescription(test.description, test.content, 1000))
		})
	}
}

func TestDescriptionCharacterLimit(t *testing.T) {
	tests := []struct {
		name  string
		value string
		limit int
		want  string
	}{
		{name: "unlimited", value: "one two three", limit: 0, want: "one two three"},
		{name: "under limit", value: "short", limit: 5, want: "short"},
		{name: "word boundary", value: "one two three", limit: 9, want: "one two…"},
		{name: "single rune", value: "long", limit: 1, want: "…"},
		{name: "unicode safe", value: "café crème brûlée", limit: 11, want: "café crème…"},
		{name: "long word", value: "supercalifragilistic", limit: 6, want: "super…"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := limitAtWordBoundary(test.value, test.limit)
			require.Equal(t, test.want, got)
			if test.limit > 0 {
				require.LessOrEqual(t, len([]rune(got)), test.limit)
			}
		})
	}
}

func TestDescriptionCharacterLimitCJK(t *testing.T) {
	value := strings.Repeat("汉", 1200)
	got := limitAtWordBoundary(value, 1000)
	require.Equal(t, strings.Repeat("汉", 999)+"…", got)

	require.Equal(t, "甲乙丙丁戊己，…", limitAtWordBoundary("甲乙丙丁戊己，庚辛壬", 8))

	value = "开头 " + strings.Repeat("中", 100)
	require.Equal(t, string([]rune(value)[:49])+"…", limitAtWordBoundary(value, 50))
}

func TestParseFeedKeywordAlignment(t *testing.T) {
	feed := `<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom">
<title>Alignment</title>
<entry><title>Skipped</title><keyword>first</keyword></entry>
<entry><title>Kept</title><link href="https://example.com/kept"/><keyword>second</keyword></entry>
</feed>`
	server := serveFeed(t, feed)

	articles, err := newTestFetcher().ParseFeedWithOptions(context.Background(), server.URL, ParseOptions{StoreKeywords: true})
	require.NoError(t, err)
	require.Len(t, articles, 1)
	require.Equal(t, "second", articles[0].Keywords)
}

func TestParseJSONFeedWithKeywordOption(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/feed+json")
		_, _ = w.Write([]byte(`{"version":"https://jsonfeed.org/version/1.1","title":"JSON","items":[{"id":"1","url":"https://example.com/1","title":"One"}]}`))
	}))
	t.Cleanup(server.Close)

	articles, err := newTestFetcher().ParseFeedWithOptions(context.Background(), server.URL, ParseOptions{StoreKeywords: true})
	require.NoError(t, err)
	require.Len(t, articles, 1)
	require.Empty(t, articles[0].Keywords)
}

func TestSupplementaryKeywordParserFailureIsIsolated(t *testing.T) {
	_, err := parseKeywordSets([]byte(`<rss><channel><item><keyword>broken`))
	require.Error(t, err)
}

func TestParseFeedRejectsNegativeDescriptionLimit(t *testing.T) {
	_, err := newTestFetcher().ParseFeedWithOptions(context.Background(), "https://example.com", ParseOptions{
		StoreDescriptions: true, DescriptionMaxChars: -1,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "zero or greater")
}
