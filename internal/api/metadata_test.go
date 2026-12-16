package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/NextGenContributions/blogwatcher/internal/api"
	"github.com/NextGenContributions/blogwatcher/internal/storage"
)

const metadataFeed = `<?xml version="1.0"?><rss version="2.0"><channel>
<title>Metadata</title><item>
<title>Metadata article</title><link>https://example.com/metadata</link>
<description><![CDATA[<p>First &amp; useful paragraph.</p><p>Ignored.</p>]]></description>
<keyword>alpha</keyword><keyword> beta </keyword><keyword> </keyword>
<category>News</category>
</item></channel></rss>`

func serveMetadataFeed(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(metadataFeed))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (e *testEnv) addMetadataBlog() {
	e.t.Helper()
	status, body := e.doJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "meta-blog", "url": "https://example.com/meta/", "feed_url": serveMetadataFeed(e.t),
	})
	require.Equal(e.t, http.StatusCreated, status, string(body))
}

func firstArticleMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var payload struct {
		Articles []map[string]any `json:"articles"`
	}
	require.NoError(t, json.Unmarshal(data, &payload), "body: %s", string(data))
	require.NotEmpty(t, payload.Articles, "body: %s", string(data))
	return payload.Articles[0]
}

func TestScanMetadataDisabledByDefault(t *testing.T) {
	env := newTestEnv(t, true)
	env.addMetadataBlog()

	status, body := env.doJSON(http.MethodPost, "/api/v1/scan", nil)
	require.Equal(t, http.StatusOK, status, string(body))

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?show-descriptions=true&show-keywords=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	article := firstArticleMap(t, body)
	assert.NotContains(t, article, "description")
	assert.NotContains(t, article, "keywords")
	assert.Equal(t, []any{"News"}, article["categories"])
}

func TestScanMetadataOptInAndDisplayFlags(t *testing.T) {
	env := newTestEnv(t, true)
	env.addMetadataBlog()

	status, body := env.doJSON(http.MethodPost,
		"/api/v1/scan?store-descriptions=true&store-keywords=true&description-max-chars=1000", nil)
	require.Equal(t, http.StatusOK, status, string(body))

	// Stored metadata stays hidden unless the matching display flag is set.
	status, body = env.doJSON(http.MethodGet, "/api/v1/articles", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	article := firstArticleMap(t, body)
	assert.NotContains(t, article, "description")
	assert.NotContains(t, article, "keywords")

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?show-descriptions=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	article = firstArticleMap(t, body)
	assert.Equal(t, "First & useful paragraph.", article["description"])
	assert.NotContains(t, article, "keywords")

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?show-keywords=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	article = firstArticleMap(t, body)
	assert.Equal(t, "alpha,beta", article["keywords"])
	assert.NotContains(t, article, "description")

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?show-descriptions=true&show-keywords=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	article = firstArticleMap(t, body)
	assert.Equal(t, "First & useful paragraph.", article["description"])
	assert.Equal(t, "alpha,beta", article["keywords"])

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?show-descriptions=maybe", nil)
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_parameter", errorCode(t, body))
}

func TestScanMetadataDescriptionLimit(t *testing.T) {
	env := newTestEnv(t, true)
	env.addMetadataBlog()

	status, body := env.doJSON(http.MethodPost,
		"/api/v1/scan?store-descriptions=true&description-max-chars=10", nil)
	require.Equal(t, http.StatusOK, status, string(body))

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?show-descriptions=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	article := firstArticleMap(t, body)
	description, ok := article["description"].(string)
	require.True(t, ok, "expected description in %v", article)
	assert.LessOrEqual(t, len([]rune(description)), 10)
	assert.True(t, strings.HasSuffix(description, "…"), "expected truncated description, got %q", description)

	// Zero removes the limit.
	status, body = env.doJSON(http.MethodDelete, "/api/v1/blogs/meta-blog?yes=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	env.addMetadataBlog()
	status, body = env.doJSON(http.MethodPost,
		"/api/v1/scan?store-descriptions=true&description-max-chars=0", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?show-descriptions=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	article = firstArticleMap(t, body)
	assert.Equal(t, "First & useful paragraph.", article["description"])
}

func TestScanMetadataFlagValidation(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		message string
	}{
		{name: "invalid store descriptions", query: "store-descriptions=maybe", message: "expected true or false"},
		{name: "invalid store keywords", query: "store-keywords=maybe", message: "expected true or false"},
		{name: "invalid description max", query: "store-descriptions=true&description-max-chars=abc", message: "expected an integer"},
		{name: "negative description max", query: "store-descriptions=true&description-max-chars=-1", message: "zero or greater"},
		{name: "limit without descriptions", query: "description-max-chars=10", message: "requires description storage to be enabled"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			env := newTestEnv(t, true)
			status, body := env.doJSON(http.MethodPost, "/api/v1/scan?"+test.query, nil)
			require.Equal(t, http.StatusBadRequest, status, string(body))
			assert.Equal(t, "invalid_parameter", errorCode(t, body))
			assert.Contains(t, string(body), test.message)
		})
	}
}

func newConfiguredEnv(t *testing.T, cfg api.Config) *testEnv {
	t.Helper()
	db, err := storage.OpenDatabase(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	srv := httptest.NewServer(api.New(db, cfg).Handler())
	t.Cleanup(srv.Close)
	return &testEnv{t: t, srv: srv, feedURL: serveMetadataFeed(t)}
}

func TestScanMetadataServerDefaults(t *testing.T) {
	env := newConfiguredEnv(t, api.Config{
		UnsafeClient: true, StoreDescriptions: true, StoreKeywords: true,
		DescriptionMaxChars: 20, DescriptionMaxCharsConfigured: true,
	})
	env.addMetadataBlog()

	status, body := env.doJSON(http.MethodPost, "/api/v1/scan", nil)
	require.Equal(t, http.StatusOK, status, string(body))

	status, body = env.doJSON(http.MethodGet, "/api/v1/articles?show-descriptions=true&show-keywords=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	article := firstArticleMap(t, body)
	assert.Equal(t, "alpha,beta", article["keywords"])
	assert.LessOrEqual(t, len([]rune(article["description"].(string))), 20)

	// Per-request flags override server defaults.
	env2 := newConfiguredEnv(t, api.Config{
		UnsafeClient: true, StoreDescriptions: true, StoreKeywords: true,
		DescriptionMaxChars: 20, DescriptionMaxCharsConfigured: true,
	})
	env2.addMetadataBlog()
	status, body = env2.doJSON(http.MethodPost, "/api/v1/scan?store-descriptions=false&store-keywords=false", nil)
	require.Equal(t, http.StatusBadRequest, status, string(body))
	assert.Equal(t, "invalid_parameter", errorCode(t, body))

	env3 := newConfiguredEnv(t, api.Config{UnsafeClient: true, StoreDescriptions: true, StoreKeywords: true})
	env3.addMetadataBlog()
	status, body = env3.doJSON(http.MethodPost, "/api/v1/scan?store-descriptions=false&store-keywords=false", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env3.doJSON(http.MethodGet, "/api/v1/articles?show-descriptions=true&show-keywords=true", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	article = firstArticleMap(t, body)
	assert.NotContains(t, article, "description")
	assert.NotContains(t, article, "keywords")
}

func TestOpenAPIDocumentsMetadataOptions(t *testing.T) {
	env := newTestEnv(t, true)
	status, body := env.doJSON(http.MethodGet, "/openapi.json", nil)
	require.Equal(t, http.StatusOK, status)

	var spec struct {
		Paths map[string]struct {
			Get struct {
				Parameters []struct {
					Name string `json:"name"`
				} `json:"parameters"`
			} `json:"get"`
			Post struct {
				Parameters []struct {
					Name string `json:"name"`
				} `json:"parameters"`
			} `json:"post"`
		} `json:"paths"`
		Components struct {
			Schemas struct {
				Article struct {
					Properties map[string]any `json:"properties"`
				} `json:"Article"`
			} `json:"schemas"`
		} `json:"components"`
	}
	require.NoError(t, json.Unmarshal(body, &spec))

	scanParams := map[string]bool{}
	for _, p := range spec.Paths["/api/v1/scan"].Post.Parameters {
		scanParams[p.Name] = true
	}
	assert.True(t, scanParams["store-descriptions"])
	assert.True(t, scanParams["store-keywords"])
	assert.True(t, scanParams["description-max-chars"])

	articleParams := map[string]bool{}
	for _, p := range spec.Paths["/api/v1/articles"].Get.Parameters {
		articleParams[p.Name] = true
	}
	assert.True(t, articleParams["show-descriptions"])
	assert.True(t, articleParams["show-keywords"])
	assert.Contains(t, spec.Components.Schemas.Article.Properties, "keywords")
	assert.Contains(t, spec.Components.Schemas.Article.Properties, "description")
}
