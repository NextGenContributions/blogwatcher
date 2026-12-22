package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/NextGenContributions/blogwatcher/internal/api"
	"github.com/NextGenContributions/blogwatcher/internal/storage"
)

type datasetTestEnv struct {
	t      *testing.T
	srv    *httptest.Server
	goFeed string
	ghFeed string
}

func newDatasetTestEnv(t *testing.T) *datasetTestEnv {
	t.Helper()

	goFeedData, err := os.ReadFile(filepath.Join("..", "..", "e2e", "testdata", "go_blog.atom"))
	require.NoError(t, err)
	ghFeedData, err := os.ReadFile(filepath.Join("..", "..", "e2e", "testdata", "github_blog.rss"))
	require.NoError(t, err)

	feedMux := http.NewServeMux()
	feedMux.HandleFunc("/go/feed.atom", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		_, _ = w.Write(goFeedData)
	})
	feedMux.HandleFunc("/github/feed/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write(ghFeedData)
	})
	feedSrv := httptest.NewServer(feedMux)
	t.Cleanup(feedSrv.Close)

	db, err := storage.OpenDatabase(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	handler := api.New(db, api.Config{
		UnsafeClient: true,
		Datasets:     []string{"hyperscalers", "rivals", "vendors"},
	}).Handler()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &datasetTestEnv{
		t:      t,
		srv:    srv,
		goFeed: feedSrv.URL + "/go/feed.atom",
		ghFeed: feedSrv.URL + "/github/feed/",
	}
}

func (e *datasetTestEnv) post(path string, body any) (int, []byte) {
	e.t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(e.t, err)
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPost, e.srv.URL+path, bytes.NewReader(raw))
	require.NoError(e.t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer func() { require.NoError(e.t, resp.Body.Close()) }()
	data, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	return resp.StatusCode, data
}

func (e *datasetTestEnv) get(path string) (int, []byte) {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodGet, e.srv.URL+path, nil)
	require.NoError(e.t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer func() { require.NoError(e.t, resp.Body.Close()) }()
	data, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	return resp.StatusCode, data
}

func TestDatasetScoping(t *testing.T) {
	env := newDatasetTestEnv(t)

	status, body := env.post("/api/v1/blogs", map[string]any{
		"name": "Rival Go", "url": "https://go.dev", "feed_url": env.goFeed, "dataset": "rivals",
	})
	require.Equal(t, http.StatusCreated, status, string(body))
	assert.Equal(t, "rivals", decode[struct {
		Blog struct {
			Dataset string `json:"dataset"`
		} `json:"blog"`
	}](t, body).Blog.Dataset)

	status, body = env.post("/api/v1/blogs?dataset=hyperscalers", map[string]any{
		"name": "Hyper GH", "url": "https://github.blog", "feed_url": env.ghFeed,
	})
	require.Equal(t, http.StatusCreated, status, string(body))

	// Unknown dataset against the allowlist is rejected.
	status, body = env.post("/api/v1/blogs", map[string]any{
		"name": "Nope", "url": "https://example.com", "dataset": "bogus",
	})
	require.Equal(t, http.StatusBadRequest, status, string(body))
	assert.Equal(t, "invalid_parameter", errorCode(t, body))

	type blogList struct {
		Blogs []struct {
			Name    string `json:"name"`
			Dataset string `json:"dataset"`
		} `json:"blogs"`
		Count int `json:"count"`
	}

	status, body = env.get("/api/v1/blogs?dataset=rivals")
	require.Equal(t, http.StatusOK, status, string(body))
	list := decode[blogList](t, body)
	require.Len(t, list.Blogs, 1)
	assert.Equal(t, "Rival Go", list.Blogs[0].Name)
	assert.Equal(t, "rivals", list.Blogs[0].Dataset)

	status, body = env.get("/api/v1/blogs")
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Len(t, decode[blogList](t, body).Blogs, 2, "unscoped lists every dataset")

	// Scoped scan only touches rivals; unscoped article list then mixes both
	// once hyperscalers is scanned too.
	status, body = env.post("/api/v1/scan?dataset=rivals&workers=1", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	resp := decode[struct {
		Results []struct {
			BlogName string `json:"blog_name"`
			Dataset  string `json:"dataset"`
		} `json:"results"`
	}](t, body)
	require.Len(t, resp.Results, 1)
	assert.Equal(t, "Rival Go", resp.Results[0].BlogName)
	assert.Equal(t, "rivals", resp.Results[0].Dataset)

	status, body = env.post("/api/v1/scan?dataset=hyperscalers&workers=1", nil)
	require.Equal(t, http.StatusOK, status, string(body))

	type articleList struct {
		Articles []struct {
			Dataset string `json:"dataset"`
		} `json:"articles"`
		Count int `json:"count"`
	}
	status, body = env.get("/api/v1/articles?dataset=rivals")
	require.Equal(t, http.StatusOK, status, string(body))
	articles := decode[articleList](t, body)
	require.Positive(t, articles.Count)
	for _, a := range articles.Articles {
		assert.Equal(t, "rivals", a.Dataset)
	}

	// Scoped read-all marks only rivals read.
	status, body = env.post("/api/v1/articles/read-all?dataset=rivals&yes=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Positive(t, decode[struct {
		MarkedCount int `json:"marked_count"`
	}](t, body).MarkedCount)

	status, body = env.get("/api/v1/articles?dataset=rivals")
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Equal(t, 0, decode[articleList](t, body).Count)

	status, body = env.get("/api/v1/articles?dataset=hyperscalers")
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Positive(t, decode[articleList](t, body).Count, "hyperscalers must stay unread")

	// Datasets endpoint reports tallies and surfaces the empty configured one.
	status, body = env.get("/api/v1/datasets")
	require.Equal(t, http.StatusOK, status, string(body))
	var datasets struct {
		Datasets []struct {
			Dataset string `json:"dataset"`
			Blogs   int    `json:"blogs"`
			Unread  int    `json:"unread"`
		} `json:"datasets"`
	}
	require.NoError(t, json.Unmarshal(body, &datasets))
	byName := map[string]struct {
		Blogs  int
		Unread int
	}{}
	for _, d := range datasets.Datasets {
		byName[d.Dataset] = struct {
			Blogs  int
			Unread int
		}{d.Blogs, d.Unread}
	}
	require.Contains(t, byName, "vendors")
	assert.Equal(t, 0, byName["vendors"].Blogs)
	assert.Equal(t, 1, byName["rivals"].Blogs)
	assert.Equal(t, 0, byName["rivals"].Unread)
	assert.Positive(t, byName["hyperscalers"].Unread)
}
