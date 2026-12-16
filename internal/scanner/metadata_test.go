package scanner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/NextGenContributions/blogwatcher/internal/model"
)

const metadataFeed = `<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0"><channel><title>Metadata Feed</title><item>
<title>Metadata article</title><link>https://example.com/metadata</link>
<description><![CDATA[<p>Stored description.</p>]]></description>
<keyword>go</keyword><keyword>rss</keyword>
</item></channel></rss>`

func TestScanBlogDoesNotStoreMetadataByDefault(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(metadataFeed))
	}))
	defer server.Close()

	db := openTestDB(t)
	defer func() { require.NoError(t, db.Close()) }()
	blog, err := db.AddBlog(ctx, model.Blog{Name: "Test", URL: "https://example.com", FeedURL: server.URL})
	require.NoError(t, err)

	result, scanErr := newTestScanner().ScanBlog(ctx, db, blog)
	require.NoError(t, scanErr)
	require.Empty(t, result.Error)
	require.Equal(t, 1, result.NewArticles)

	articles, err := db.ListArticles(ctx, false, nil, nil, nil, nil)
	require.NoError(t, err)
	require.Len(t, articles, 1)
	require.Empty(t, articles[0].Description)
	require.Empty(t, articles[0].Keywords)
}

func TestScanBlogMetadataOptionsAreIndependent(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name        string
		options     Options
		description string
		keywords    string
	}{
		{name: "disabled"},
		{name: "description only", options: Options{StoreDescriptions: true, DescriptionMaxChars: 1000}, description: "Stored description."},
		{name: "keywords only", options: Options{StoreKeywords: true}, keywords: "go,rss"},
		{name: "combined", options: Options{StoreDescriptions: true, StoreKeywords: true, DescriptionMaxChars: 1000}, description: "Stored description.", keywords: "go,rss"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(metadataFeed))
			}))
			defer server.Close()

			db := openTestDB(t)
			defer func() { require.NoError(t, db.Close()) }()
			blog, err := db.AddBlog(ctx, model.Blog{Name: test.name, URL: "https://example.com/" + test.name, FeedURL: server.URL})
			require.NoError(t, err)

			result, scanErr := newTestScanner().ScanBlogWithOptions(ctx, db, blog, test.options)
			require.NoError(t, scanErr)
			require.Empty(t, result.Error)
			require.Equal(t, 1, result.NewArticles)

			articles, err := db.ListArticles(ctx, false, nil, nil, nil, nil)
			require.NoError(t, err)
			require.Len(t, articles, 1)
			require.Equal(t, test.description, articles[0].Description)
			require.Equal(t, test.keywords, articles[0].Keywords)
		})
	}
}

func TestScanDoesNotBackfillKnownArticle(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(metadataFeed))
	}))
	defer server.Close()

	db := openTestDB(t)
	defer func() { require.NoError(t, db.Close()) }()
	blog, err := db.AddBlog(ctx, model.Blog{Name: "Test", URL: "https://example.com", FeedURL: server.URL})
	require.NoError(t, err)
	article, err := db.AddArticle(ctx, model.Article{BlogID: blog.ID, Title: "Metadata article", URL: "https://example.com/metadata"})
	require.NoError(t, err)

	result, scanErr := newTestScanner().ScanBlogWithOptions(ctx, db, blog, Options{
		StoreDescriptions: true, StoreKeywords: true, DescriptionMaxChars: 1000,
	})
	require.NoError(t, scanErr)
	require.Equal(t, 0, result.NewArticles)

	stored, err := db.GetArticle(ctx, article.ID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Empty(t, stored.Description)
	require.Empty(t, stored.Keywords)
}

func TestScanBlogByNameWithOptions(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(metadataFeed))
	}))
	defer server.Close()

	db := openTestDB(t)
	defer func() { require.NoError(t, db.Close()) }()
	_, err := db.AddBlog(ctx, model.Blog{Name: "Test", URL: "https://example.com", FeedURL: server.URL})
	require.NoError(t, err)

	result, scanErr := newTestScanner().ScanBlogByNameWithOptions(ctx, db, "Test", Options{
		StoreDescriptions: true, StoreKeywords: true, DescriptionMaxChars: 1000,
	})
	require.NoError(t, scanErr)
	require.NotNil(t, result)
	require.Equal(t, 1, result.NewArticles)

	articles, err := db.ListArticles(ctx, false, nil, nil, nil, nil)
	require.NoError(t, err)
	require.Len(t, articles, 1)
	require.Equal(t, "Stored description.", articles[0].Description)
	require.Equal(t, "go,rss", articles[0].Keywords)
}
