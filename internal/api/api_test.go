package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/NextGenContributions/blogwatcher/internal/api"
	"github.com/NextGenContributions/blogwatcher/internal/storage"
)

type testEnv struct {
	t       *testing.T
	srv     *httptest.Server
	feedURL string
}

func newTestEnv(t *testing.T, unsafeClient bool) *testEnv {
	t.Helper()

	atomFeed, err := os.ReadFile(filepath.Join("..", "..", "e2e", "testdata", "go_blog.atom"))
	require.NoError(t, err)
	rssFeed, err := os.ReadFile(filepath.Join("..", "..", "e2e", "testdata", "github_blog.rss"))
	require.NoError(t, err)

	feedMux := http.NewServeMux()
	feedMux.HandleFunc("/go/feed.atom", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		_, _ = w.Write(atomFeed)
	})
	feedMux.HandleFunc("/github/feed/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write(rssFeed)
	})
	feedMux.HandleFunc("/broken/feed/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	feedSrv := httptest.NewServer(feedMux)
	t.Cleanup(feedSrv.Close)

	db, err := storage.OpenDatabase(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	handler := api.New(db, api.Config{UnsafeClient: unsafeClient}).Handler()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &testEnv{t: t, srv: srv, feedURL: feedSrv.URL + "/go/feed.atom"}
}

func (e *testEnv) do(method, path string, body io.Reader, contentType string) (int, []byte) {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.t.Context(), method, e.srv.URL+path, body)
	require.NoError(e.t, err)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer func() {
		require.NoError(e.t, resp.Body.Close())
	}()
	data, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	assert.Contains(e.t, resp.Header.Get("Content-Type"), "application/json")
	return resp.StatusCode, data
}

func (e *testEnv) doJSON(method, path string, body any) (int, []byte) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(e.t, err)
		reader = bytes.NewReader(raw)
	}
	return e.do(method, path, reader, "application/json")
}

func decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var out T
	require.NoError(t, json.Unmarshal(data, &out), "body: %s", string(data))
	return out
}

func errorCode(t *testing.T, data []byte) string {
	t.Helper()
	env := decode[struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}](t, data)
	require.NotEmpty(t, env.Error.Code, "body: %s", string(data))
	return env.Error.Code
}

func TestHealthVersionAndOpenAPI(t *testing.T) {
	env := newTestEnv(t, true)

	status, body := env.do(http.MethodGet, "/healthz", nil, "")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "ok", decode[map[string]string](t, body)["status"])

	status, body = env.do(http.MethodGet, "/api/v1/version", nil, "")
	require.Equal(t, http.StatusOK, status)
	assert.NotEmpty(t, decode[map[string]string](t, body)["version"])

	status, body = env.do(http.MethodGet, "/openapi.json", nil, "")
	require.Equal(t, http.StatusOK, status)
	var spec struct {
		OpenAPI string `json:"openapi"`
		Info    struct {
			Version string `json:"version"`
		} `json:"info"`
		Paths map[string]map[string]any `json:"paths"`
	}
	require.NoError(t, json.Unmarshal(body, &spec))
	assert.True(t, strings.HasPrefix(spec.OpenAPI, "3.1"))
	assert.NotEmpty(t, spec.Info.Version)

	expected := map[string][]string{
		"/healthz":                   {"get"},
		"/openapi.json":              {"get"},
		"/api/v1/version":            {"get"},
		"/api/v1/blogs":              {"get", "post"},
		"/api/v1/blogs/{name}":       {"delete"},
		"/api/v1/scan":               {"post"},
		"/api/v1/articles":           {"get"},
		"/api/v1/articles/read-all":  {"post"},
		"/api/v1/articles/{id}/read": {"put", "delete"},
		"/api/v1/import":             {"post"},
		"/api/v1/datasets":           {"get"},
	}
	for path, methods := range expected {
		ops, ok := spec.Paths[path]
		require.True(t, ok, "missing path %s in OpenAPI spec", path)
		for _, method := range methods {
			assert.Contains(t, ops, method, "missing %s %s in OpenAPI spec", strings.ToUpper(method), path)
		}
	}
	assert.Len(t, spec.Paths, len(expected))
}

func TestBlogLifecycle(t *testing.T) {
	env := newTestEnv(t, true)

	// Add with feed URL.
	status, body := env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name":     "go-blog",
		"url":      "https://example.com/go/",
		"feed_url": env.feedURL,
	})
	require.Equal(t, http.StatusCreated, status, string(body))
	created := decode[struct {
		Blog struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			FeedURL string `json:"feed_url"`
		} `json:"blog"`
	}](t, body)
	assert.Positive(t, created.Blog.ID)
	assert.Equal(t, "go-blog", created.Blog.Name)
	assert.Equal(t, env.feedURL, created.Blog.FeedURL)

	// Duplicate name and duplicate URL are conflicts.
	status, body = env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "go-blog", "url": "https://example.com/other",
	})
	require.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "blog_already_exists", errorCode(t, body))

	status, body = env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "other-name", "url": "https://example.com/go/",
	})
	require.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "blog_already_exists", errorCode(t, body))

	// Validation errors.
	status, body = env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "bad-url", "url": "https://",
	})
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_url", errorCode(t, body))

	status, body = env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]any{
		"url": "https://example.com/no-name",
	})
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_request", errorCode(t, body))

	status, body = env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]any{
		"name": "x", "url": "https://example.com/x", "unexpected": true,
	})
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_request", errorCode(t, body))

	status, body = env.do(http.MethodPost, "/api/v1/blogs", strings.NewReader("{not json"), "application/json")
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_request", errorCode(t, body))

	// List blogs.
	status, body = env.doJSON(http.MethodGet, "/api/v1/blogs", nil)
	require.Equal(t, http.StatusOK, status)
	list := decode[struct {
		Blogs []struct {
			Name string `json:"name"`
		} `json:"blogs"`
		Count int `json:"count"`
	}](t, body)
	require.Equal(t, 1, list.Count)
	require.Len(t, list.Blogs, 1)

	// Remove requires yes=true.
	status, body = env.doJSON(http.MethodDelete, "/api/v1/blogs/go-blog", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "confirmation_required", errorCode(t, body))

	status, body = env.doJSON(http.MethodDelete, "/api/v1/blogs/go-blog?yes=maybe", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_parameter", errorCode(t, body))

	status, body = env.doJSON(http.MethodDelete, "/api/v1/blogs/go-blog?yes=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	removed := decode[struct {
		Name    string `json:"name"`
		Removed bool   `json:"removed"`
	}](t, body)
	assert.True(t, removed.Removed)
	assert.Equal(t, "go-blog", removed.Name)

	status, body = env.doJSON(http.MethodDelete, "/api/v1/blogs/go-blog?yes=true", nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "blog_not_found", errorCode(t, body))
}

func TestScanAndArticlesFlow(t *testing.T) {
	env := newTestEnv(t, true)

	status, body := env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "go-blog", "url": "https://example.com/go/", "feed_url": env.feedURL,
	})
	require.Equal(t, http.StatusCreated, status, string(body))

	// Silent scan.
	status, body = env.doJSON(http.MethodPost, "/api/v1/scan?silent=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Equal(t, "done", decode[map[string]string](t, body)["status"])

	// Non-silent single-blog rescan reports no new articles.
	status, body = env.doJSON(http.MethodPost, "/api/v1/scan?blog=go-blog", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	scan := decode[struct {
		Results []struct {
			BlogName    string `json:"blog_name"`
			NewArticles int    `json:"new_articles"`
			TotalFound  int    `json:"total_found"`
			Source      string `json:"source"`
		} `json:"results"`
		TotalNew  int `json:"total_new"`
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	}](t, body)
	require.Len(t, scan.Results, 1)
	assert.Equal(t, "go-blog", scan.Results[0].BlogName)
	assert.Equal(t, "rss", scan.Results[0].Source)
	assert.Equal(t, 3, scan.Results[0].TotalFound)
	assert.Equal(t, 0, scan.Results[0].NewArticles)
	assert.Equal(t, 1, scan.Succeeded)
	assert.Equal(t, 0, scan.Failed)

	// Unknown blog and bad parameters.
	status, body = env.doJSON(http.MethodPost, "/api/v1/scan?blog=missing", nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "blog_not_found", errorCode(t, body))

	status, body = env.doJSON(http.MethodPost, "/api/v1/scan?workers=0", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_parameter", errorCode(t, body))

	status, body = env.doJSON(http.MethodPost, "/api/v1/scan?silent=maybe", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_parameter", errorCode(t, body))

	// List unread articles.
	status, body = env.doJSON(http.MethodGet, "/api/v1/articles", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	articleList := decode[struct {
		Articles []struct {
			ID            int64    `json:"id"`
			BlogID        int64    `json:"blog_id"`
			Title         string   `json:"title"`
			URL           string   `json:"url"`
			PublishedDate *string  `json:"published_date"`
			IsRead        bool     `json:"is_read"`
			Categories    []string `json:"categories"`
			BlogName      string   `json:"blog_name"`
		} `json:"articles"`
		Count int `json:"count"`
	}](t, body)
	require.Equal(t, 3, articleList.Count)
	require.Len(t, articleList.Articles, 3)
	first := articleList.Articles[0]
	assert.NotZero(t, first.ID)
	assert.Equal(t, "go-blog", first.BlogName)
	assert.False(t, first.IsRead)
	assert.NotNil(t, first.Categories)

	// Filter by blog.
	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?blog=go-blog", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 3, decode[struct {
		Count int `json:"count"`
	}](t, body).Count)

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?blog=missing", nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "blog_not_found", errorCode(t, body))

	// Date filters: three Go posts published 2026-03-24, 2026-03-14, 2026-02-22.
	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?since=2026-03-14&before=2026-03-24", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Equal(t, 1, decode[struct {
		Count int `json:"count"`
	}](t, body).Count)

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?since=2026-03-24", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 1, decode[struct {
		Count int `json:"count"`
	}](t, body).Count)

	// Invalid dates and inverted ranges.
	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?since=2026/03/24", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_date", errorCode(t, body))

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?since=2026-04-01&before=2026-03-01", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_date", errorCode(t, body))

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?all=maybe", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_parameter", errorCode(t, body))

	// Read / unread cycle.
	articleID := first.ID
	status, body = env.doJSON(http.MethodPut, fmt.Sprintf("/api/v1/articles/%d/read", articleID), nil)
	require.Equal(t, http.StatusOK, status, string(body))
	readResp := decode[struct {
		Article struct {
			IsRead   bool   `json:"is_read"`
			BlogName string `json:"blog_name"`
		} `json:"article"`
		Status  string `json:"status"`
		Changed bool   `json:"changed"`
	}](t, body)
	assert.True(t, readResp.Article.IsRead)
	assert.Equal(t, "go-blog", readResp.Article.BlogName)
	assert.Equal(t, "marked", readResp.Status)
	assert.True(t, readResp.Changed)

	status, body = env.doJSON(http.MethodPut, fmt.Sprintf("/api/v1/articles/%d/read", articleID), nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "already_read", decode[struct {
		Status string `json:"status"`
	}](t, body).Status)

	status, body = env.doJSON(http.MethodDelete, fmt.Sprintf("/api/v1/articles/%d/read", articleID), nil)
	require.Equal(t, http.StatusOK, status)
	unreadResp := decode[struct {
		Article struct {
			IsRead bool `json:"is_read"`
		} `json:"article"`
		Status  string `json:"status"`
		Changed bool   `json:"changed"`
	}](t, body)
	assert.False(t, unreadResp.Article.IsRead)
	assert.Equal(t, "marked_unread", unreadResp.Status)
	assert.True(t, unreadResp.Changed)

	status, body = env.doJSON(http.MethodDelete, fmt.Sprintf("/api/v1/articles/%d/read", articleID), nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "already_unread", decode[struct {
		Status string `json:"status"`
	}](t, body).Status)

	status, body = env.doJSON(http.MethodPut, "/api/v1/articles/abc/read", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_article_id", errorCode(t, body))

	status, body = env.doJSON(http.MethodPut, "/api/v1/articles/99999/read", nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "article_not_found", errorCode(t, body))

	// Read-all requires yes=true when unread articles exist.
	status, body = env.doJSON(http.MethodPost, "/api/v1/articles/read-all", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "confirmation_required", errorCode(t, body))

	status, body = env.doJSON(http.MethodPost, "/api/v1/articles/read-all?yes=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	readAll := decode[struct {
		MarkedCount int `json:"marked_count"`
		Articles    []struct {
			IsRead   bool   `json:"is_read"`
			BlogName string `json:"blog_name"`
		} `json:"articles"`
	}](t, body)
	assert.Equal(t, 3, readAll.MarkedCount)
	require.Len(t, readAll.Articles, 3)
	for _, a := range readAll.Articles {
		assert.True(t, a.IsRead)
		assert.Equal(t, "go-blog", a.BlogName)
	}

	// No unread articles left: read-all succeeds without yes.
	status, body = env.doJSON(http.MethodPost, "/api/v1/articles/read-all", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 0, decode[struct {
		MarkedCount int `json:"marked_count"`
	}](t, body).MarkedCount)

	// Default listing hides read articles; all=true shows them.
	status, body = env.doJSON(http.MethodGet, "/api/v1/articles", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 0, decode[struct {
		Count int `json:"count"`
	}](t, body).Count)

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?all=true", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 3, decode[struct {
		Count int `json:"count"`
	}](t, body).Count)
}

func TestCategoryFilterAndScraperFallback(t *testing.T) {
	env := newTestEnv(t, true)

	// RSS blog with categories from the GitHub fixture.
	status, body := env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name":     "github-blog",
		"url":      "https://example.com/github/",
		"feed_url": strings.Replace(env.feedURL, "/go/feed.atom", "/github/feed/", 1),
	})
	require.Equal(t, http.StatusCreated, status, string(body))

	status, body = env.doJSON(http.MethodPost, "/api/v1/scan?blog=github-blog", nil)
	require.Equal(t, http.StatusOK, status, string(body))

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?category=Engineering", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	filtered := decode[struct {
		Articles []struct {
			Categories []string `json:"categories"`
		} `json:"articles"`
		Count int `json:"count"`
	}](t, body)
	assert.Equal(t, 2, filtered.Count)

	// Blog without a feed and without a selector fails the scan.
	status, _ = env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "broken", "url": "https://example.com/broken/",
		"feed_url": strings.Replace(env.feedURL, "/go/feed.atom", "/broken/feed/", 1),
	})
	require.Equal(t, http.StatusCreated, status)
	status, body = env.doJSON(http.MethodPost, "/api/v1/scan?blog=broken", nil)
	require.Equal(t, http.StatusBadGateway, status)
	assert.Equal(t, "scan_failed", errorCode(t, body))

	// Silent scan where every blog fails returns 502.
	status, _ = env.doJSON(http.MethodDelete, "/api/v1/blogs/github-blog?yes=true", nil)
	require.Equal(t, http.StatusOK, status)
	status, body = env.doJSON(http.MethodPost, "/api/v1/scan?silent=true", nil)
	require.Equal(t, http.StatusBadGateway, status)
	assert.Equal(t, "scan_failed", errorCode(t, body))
}

func TestImportOPML(t *testing.T) {
	env := newTestEnv(t, true)
	opmlDoc := `<?xml version="1.0" encoding="UTF-8"?>
<opml version="1.0">
  <head><title>Test</title></head>
  <body>
    <outline text="Tech" title="Tech">
      <outline type="rss" text="Go Blog" title="Go Blog" xmlUrl="https://example.com/go/feed.atom" htmlUrl="https://example.com/go/"/>
      <outline type="rss" text="GitHub Blog" title="GitHub Blog" xmlUrl="https://example.com/github/feed/" htmlUrl="https://example.com/github/"/>
    </outline>
  </body>
</opml>`

	// Multipart upload.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "subs.opml")
	require.NoError(t, err)
	_, err = io.WriteString(fw, opmlDoc)
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	status, body := env.do(http.MethodPost, "/api/v1/import", &buf, mw.FormDataContentType())
	require.Equal(t, http.StatusOK, status, string(body))
	imported := decode[struct {
		Imported int `json:"imported"`
		Skipped  int `json:"skipped"`
	}](t, body)
	assert.Equal(t, 2, imported.Imported)
	assert.Equal(t, 0, imported.Skipped)

	// Re-import raw XML: all duplicates skipped.
	status, body = env.do(http.MethodPost, "/api/v1/import", strings.NewReader(opmlDoc), "application/xml")
	require.Equal(t, http.StatusOK, status, string(body))
	imported = decode[struct {
		Imported int `json:"imported"`
		Skipped  int `json:"skipped"`
	}](t, body)
	assert.Equal(t, 0, imported.Imported)
	assert.Equal(t, 2, imported.Skipped)

	// Invalid XML is rejected.
	status, body = env.do(http.MethodPost, "/api/v1/import", strings.NewReader("<opml"), "application/xml")
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_opml", errorCode(t, body))

	// Multipart without the file field is rejected.
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	require.NoError(t, mw.WriteField("other", "value"))
	require.NoError(t, mw.Close())
	status, body = env.do(http.MethodPost, "/api/v1/import", &buf, mw.FormDataContentType())
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_request", errorCode(t, body))
}

func TestUnknownRouteReturnsJSONError(t *testing.T) {
	env := newTestEnv(t, true)
	status, body := env.doJSON(http.MethodGet, "/api/v1/nope", nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "not_found", errorCode(t, body))
}

func TestSSRFProtectionBlocksLoopback(t *testing.T) {
	env := newTestEnv(t, false)

	status, body := env.doJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "local", "url": "https://example.com/", "feed_url": env.feedURL,
	})
	require.Equal(t, http.StatusCreated, status, string(body))

	status, body = env.doJSON(http.MethodPost, "/api/v1/scan", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	scan := decode[struct {
		Results []struct {
			Error string `json:"error"`
		} `json:"results"`
		Failed int `json:"failed"`
	}](t, body)
	require.Equal(t, 1, scan.Failed)
	require.Len(t, scan.Results, 1)
	assert.Contains(t, scan.Results[0].Error, "failed to fetch feed:")
}
