package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var binaryPath string

func TestMain(m *testing.M) {
	tmp, err := os.MkdirTemp("", "blogwatcher-e2e-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	binaryPath = filepath.Join(tmp, "blogwatcher-server")
	cmd := exec.CommandContext(context.Background(), "go", "build", "-o", binaryPath, "../cmd/blogwatcher-server")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "build failed: %v\n", err)
		os.Exit(1)
	}

	code := m.Run()
	if err := os.RemoveAll(tmp); err != nil {
		fmt.Fprintf(os.Stderr, "cleanup temp dir: %v\n", err)
	}
	os.Exit(code)
}

// startTestServer serves real RSS/Atom/HTML fixtures from testdata/.
func startTestServer(t *testing.T) string {
	t.Helper()

	atomFeed, err := os.ReadFile("testdata/go_blog.atom")
	require.NoError(t, err)
	rssFeed, err := os.ReadFile("testdata/github_blog.rss")
	require.NoError(t, err)
	rustHTML, err := os.ReadFile("testdata/rust_blog.html")
	require.NoError(t, err)
	goHTMLTemplate, err := os.ReadFile("testdata/go_blog.html")
	require.NoError(t, err)

	lc := net.ListenConfig{}
	listener, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	baseURL := "http://" + listener.Addr().String()

	goHTML := []byte(strings.ReplaceAll(string(goHTMLTemplate), "{{FEED_URL}}", baseURL+"/go/feed.atom"))

	mux := http.NewServeMux()
	writeOrFail := func(w http.ResponseWriter, data []byte) {
		_, err := w.Write(data)
		assert.NoError(t, err, "write response")
	}
	mux.HandleFunc("/go/feed.atom", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		writeOrFail(w, atomFeed)
	})
	mux.HandleFunc("/go/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/go/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		writeOrFail(w, goHTML)
	})
	mux.HandleFunc("/github/feed/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		writeOrFail(w, rssFeed)
	})
	mux.HandleFunc("/github/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/github/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		writeOrFail(w, []byte(`<!DOCTYPE html><html><head>
<link type="application/rss+xml" rel="alternate" href="/github/feed/" title="GitHub Blog" />
</head><body><h1>GitHub Blog</h1></body></html>`))
	})
	mux.HandleFunc("/rust/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rust/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		writeOrFail(w, rustHTML)
	})

	srv := httptest.NewUnstartedServer(mux)
	srv.Listener = listener
	srv.Start()
	t.Cleanup(srv.Close)
	return baseURL
}

type apiClient struct {
	t       *testing.T
	baseURL string
}

func (c *apiClient) request(method, path string, body io.Reader, contentType string) (int, []byte) {
	c.t.Helper()
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.baseURL+path, body)
	require.NoError(c.t, err)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(c.t, err)
	defer func() {
		require.NoError(c.t, resp.Body.Close())
	}()
	data, err := io.ReadAll(resp.Body)
	require.NoError(c.t, err)
	return resp.StatusCode, data
}

func (c *apiClient) json(method, path string, body any) (int, []byte) {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(c.t, err)
		reader = bytes.NewReader(raw)
	}
	return c.request(method, path, reader, "application/json")
}

func (c *apiClient) okJSON(method, path string, body any, out any) {
	c.t.Helper()
	status, data := c.json(method, path, body)
	require.Contains(c.t, []int{http.StatusOK, http.StatusCreated}, status, "method=%s path=%s body=%s", method, path, data)
	if out != nil {
		require.NoError(c.t, json.Unmarshal(data, out), "body: %s", data)
	}
}

type server struct {
	baseURL string
	dbPath  string
}

func startServer(t *testing.T, unsafeClient bool) *server {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")

	lc := net.ListenConfig{}
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	args := []string{"--listen", addr, "--db", dbPath}
	if unsafeClient {
		args = append(args, "--unsafe-client")
	}
	cleanEnv := filterEnv(os.Environ(), "BLOGWATCHER_UNSAFE_CLIENT", "BLOGWATCHER_DB", "BLOGWATCHER_LISTEN")
	cmd := exec.CommandContext(context.Background(), binaryPath, args...)
	cmd.Env = cleanEnv
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	require.NoError(t, cmd.Start())

	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(os.Interrupt)
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				assert.NoError(t, err, "server output:\n%s", outBuf.String())
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
			}
		}
	})

	baseURL := "http://" + addr
	deadline := time.Now().Add(10 * time.Second)
	for {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+"/healthz", nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not become healthy\noutput:\n%s", outBuf.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	return &server{baseURL: baseURL, dbPath: dbPath}
}

func TestE2EAPIFlow(t *testing.T) {
	feeds := startTestServer(t)
	srv := startServer(t, true)
	c := &apiClient{t: t, baseURL: srv.baseURL}

	// Health, version, OpenAPI.
	c.okJSON(http.MethodGet, "/healthz", nil, nil)
	var version struct {
		Version string `json:"version"`
	}
	c.okJSON(http.MethodGet, "/api/v1/version", nil, &version)
	assert.NotEmpty(t, version.Version)
	status, specData := c.json(http.MethodGet, "/openapi.json", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, string(specData), `"/api/v1/scan"`)

	// Add blogs: explicit feed, auto-discovery, and scraping selector.
	c.okJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "go-blog", "url": feeds + "/go/", "feed_url": feeds + "/go/feed.atom",
	}, nil)
	c.okJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "github-blog", "url": feeds + "/github/",
	}, nil)
	c.okJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "rust-blog", "url": feeds + "/rust/", "scrape_selector": ".post-list td a[href]",
	}, nil)

	// Duplicates conflict.
	status, data := c.json(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "go-blog", "url": "http://other.example.com",
	})
	require.Equal(t, http.StatusConflict, status, string(data))
	status, data = c.json(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "other-name", "url": feeds + "/go/",
	})
	require.Equal(t, http.StatusConflict, status, string(data))

	// List blogs.
	var blogs struct {
		Blogs []struct {
			Name string `json:"name"`
		} `json:"blogs"`
		Count int `json:"count"`
	}
	c.okJSON(http.MethodGet, "/api/v1/blogs", nil, &blogs)
	require.Equal(t, 3, blogs.Count)

	// Scan all (RSS + discovered feed + HTML scraper).
	var scan struct {
		Results []struct {
			BlogName    string `json:"blog_name"`
			NewArticles int    `json:"new_articles"`
			TotalFound  int    `json:"total_found"`
			Source      string `json:"source"`
			Error       string `json:"error"`
		} `json:"results"`
		TotalNew  int `json:"total_new"`
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	}
	c.okJSON(http.MethodPost, "/api/v1/scan", nil, &scan)
	assert.Equal(t, 3, scan.Succeeded)
	assert.Equal(t, 0, scan.Failed)
	assert.Equal(t, 11, scan.TotalNew)
	sources := map[string]string{}
	for _, r := range scan.Results {
		sources[r.BlogName] = r.Source
		assert.Empty(t, r.Error)
	}
	assert.Equal(t, "rss", sources["go-blog"])
	assert.Equal(t, "scraper", sources["rust-blog"])

	// Scan single (no new), nonexistent, silent, workers=1.
	c.okJSON(http.MethodPost, "/api/v1/scan?blog=go-blog", nil, &scan)
	require.Len(t, scan.Results, 1)
	assert.Equal(t, 0, scan.Results[0].NewArticles)

	status, data = c.json(http.MethodPost, "/api/v1/scan?blog=nope", nil)
	require.Equal(t, http.StatusNotFound, status, string(data))

	var silent struct {
		Status string `json:"status"`
	}
	c.okJSON(http.MethodPost, "/api/v1/scan?silent=true", nil, &silent)
	assert.Equal(t, "done", silent.Status)
	c.okJSON(http.MethodPost, "/api/v1/scan?workers=1", nil, nil)

	// List unread articles and filters.
	var articles struct {
		Articles []struct {
			ID         int64    `json:"id"`
			BlogName   string   `json:"blog_name"`
			Categories []string `json:"categories"`
		} `json:"articles"`
		Count int `json:"count"`
	}
	c.okJSON(http.MethodGet, "/api/v1/articles", nil, &articles)
	require.NotZero(t, articles.Count)
	require.NotEmpty(t, articles.Articles)

	c.okJSON(http.MethodGet, "/api/v1/articles?blog=go-blog", nil, &articles)
	assert.Equal(t, 3, articles.Count)
	c.okJSON(http.MethodGet, "/api/v1/articles?category=Engineering", nil, &articles)
	assert.Equal(t, 2, articles.Count)
	c.okJSON(http.MethodGet, "/api/v1/articles?since=2026-03-14&before=2026-03-24", nil, &articles)
	assert.Equal(t, 1, articles.Count)

	// Read / unread cycle.
	c.okJSON(http.MethodGet, "/api/v1/articles", nil, &articles)
	articleID := articles.Articles[0].ID

	var readResp struct {
		Article struct {
			IsRead bool `json:"is_read"`
		} `json:"article"`
		Status  string `json:"status"`
		Changed bool   `json:"changed"`
	}
	c.okJSON(http.MethodPut, fmt.Sprintf("/api/v1/articles/%d/read", articleID), nil, &readResp)
	assert.True(t, readResp.Article.IsRead)
	assert.Equal(t, "marked", readResp.Status)
	assert.True(t, readResp.Changed)

	c.okJSON(http.MethodPut, fmt.Sprintf("/api/v1/articles/%d/read", articleID), nil, &readResp)
	assert.Equal(t, "already_read", readResp.Status)
	assert.False(t, readResp.Changed)

	c.okJSON(http.MethodDelete, fmt.Sprintf("/api/v1/articles/%d/read", articleID), nil, &readResp)
	assert.False(t, readResp.Article.IsRead)
	assert.Equal(t, "marked_unread", readResp.Status)

	c.okJSON(http.MethodDelete, fmt.Sprintf("/api/v1/articles/%d/read", articleID), nil, &readResp)
	assert.Equal(t, "already_unread", readResp.Status)

	status, data = c.json(http.MethodPut, "/api/v1/articles/abc/read", nil)
	require.Equal(t, http.StatusBadRequest, status, string(data))
	status, data = c.json(http.MethodPut, "/api/v1/articles/99999/read", nil)
	require.Equal(t, http.StatusNotFound, status, string(data))

	// Read-all requires confirmation.
	status, data = c.json(http.MethodPost, "/api/v1/articles/read-all", nil)
	require.Equal(t, http.StatusBadRequest, status, string(data))

	var readAll struct {
		MarkedCount int `json:"marked_count"`
	}
	c.okJSON(http.MethodPost, "/api/v1/articles/read-all?yes=true", nil, &readAll)
	assert.NotZero(t, readAll.MarkedCount)

	c.okJSON(http.MethodGet, "/api/v1/articles", nil, &articles)
	assert.Equal(t, 0, articles.Count)
	c.okJSON(http.MethodGet, "/api/v1/articles?all=true", nil, &articles)
	assert.NotZero(t, articles.Count)

	// Remove blog requires yes=true; nonexistent removal returns 404.
	status, data = c.json(http.MethodDelete, "/api/v1/blogs/rust-blog", nil)
	require.Equal(t, http.StatusBadRequest, status, string(data))
	c.okJSON(http.MethodDelete, "/api/v1/blogs/rust-blog?yes=true", nil, nil)
	c.okJSON(http.MethodGet, "/api/v1/blogs", nil, &blogs)
	assert.Equal(t, 2, blogs.Count)
	status, data = c.json(http.MethodDelete, "/api/v1/blogs/nope?yes=true", nil)
	require.Equal(t, http.StatusNotFound, status, string(data))
}

func TestE2EOpenAPIImport(t *testing.T) {
	feeds := startTestServer(t)
	srv := startServer(t, true)
	c := &apiClient{t: t, baseURL: srv.baseURL}

	opmlDoc := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<opml version="1.0">
  <head><title>Test Subscriptions</title></head>
  <body>
    <outline text="Tech" title="Tech">
      <outline type="rss" text="Go Blog" title="Go Blog" xmlUrl="%s/go/feed.atom" htmlUrl="%s/go/"/>
      <outline type="rss" text="GitHub Blog" title="GitHub Blog" xmlUrl="%s/github/feed/" htmlUrl="%s/github/"/>
    </outline>
  </body>
</opml>`, feeds, feeds, feeds, feeds)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "subs.opml")
	require.NoError(t, err)
	_, err = io.WriteString(fw, opmlDoc)
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	status, data := c.request(http.MethodPost, "/api/v1/import", &buf, mw.FormDataContentType())
	require.Equal(t, http.StatusOK, status, string(data))
	var imp struct {
		Imported int `json:"imported"`
		Skipped  int `json:"skipped"`
	}
	require.NoError(t, json.Unmarshal(data, &imp))
	assert.Equal(t, 2, imp.Imported)
	assert.Equal(t, 0, imp.Skipped)

	status, data = c.request(http.MethodPost, "/api/v1/import", strings.NewReader(opmlDoc), "application/xml")
	require.Equal(t, http.StatusOK, status, string(data))
	require.NoError(t, json.Unmarshal(data, &imp))
	assert.Equal(t, 0, imp.Imported)
	assert.Equal(t, 2, imp.Skipped)

	status, data = c.request(http.MethodPost, "/api/v1/import", strings.NewReader("<opml"), "application/xml")
	require.Equal(t, http.StatusBadRequest, status, string(data))
}

func TestE2ESSRFProtection(t *testing.T) {
	feeds := startTestServer(t)
	srv := startServer(t, false)
	c := &apiClient{t: t, baseURL: srv.baseURL}

	c.okJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "local", "url": feeds + "/go/", "feed_url": feeds + "/go/feed.atom",
	}, nil)

	var scan struct {
		Results []struct {
			Error string `json:"error"`
		} `json:"results"`
		Failed int `json:"failed"`
	}
	c.okJSON(http.MethodPost, "/api/v1/scan", nil, &scan)
	require.Equal(t, 1, scan.Failed)
	require.Len(t, scan.Results, 1)
	assert.Contains(t, scan.Results[0].Error, "failed to fetch feed:")
}

func filterEnv(env []string, keys ...string) []string {
	filtered := make([]string, 0, len(env))
	for _, e := range env {
		skip := false
		for _, key := range keys {
			if strings.HasPrefix(e, key+"=") {
				skip = true
				break
			}
		}
		if !skip {
			filtered = append(filtered, e)
		}
	}
	return filtered
}
