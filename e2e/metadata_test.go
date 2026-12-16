package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const metadataFeed = `<?xml version="1.0"?><rss version="2.0"><channel>
<title>Metadata</title><item>
<title>Metadata article</title><link>https://example.com/metadata</link>
<description><![CDATA[<p>Stored description.</p>]]></description>
<keyword>go</keyword><keyword>rss</keyword>
</item></channel></rss>`

func TestE2EMetadataFlow(t *testing.T) {
	feedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(metadataFeed))
	}))
	t.Cleanup(feedSrv.Close)

	srv := startServer(t, true)
	c := &apiClient{t: t, baseURL: srv.baseURL}

	c.okJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "meta-blog", "url": "https://example.com/meta/", "feed_url": feedSrv.URL,
	}, nil)

	// Default scan does not store metadata.
	c.okJSON(http.MethodPost, "/api/v1/scan", nil, nil)
	status, data := c.json(http.MethodGet, "/api/v1/articles?show-descriptions=true&show-keywords=true", nil)
	require.Equal(t, http.StatusOK, status, string(data))
	assert.NotContains(t, string(data), `"description"`)
	assert.NotContains(t, string(data), `"keywords"`)

	// Re-scan with metadata enabled on a fresh feed URL so the article is new.
	feedSrv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.ReplaceAll(metadataFeed, "https://example.com/metadata", "https://example.com/metadata-2")))
	}))
	t.Cleanup(feedSrv2.Close)
	c.okJSON(http.MethodDelete, "/api/v1/blogs/meta-blog?yes=true", nil, nil)
	c.okJSON(http.MethodPost, "/api/v1/blogs", map[string]string{
		"name": "meta-blog", "url": "https://example.com/meta/", "feed_url": feedSrv2.URL,
	}, nil)
	c.okJSON(http.MethodPost, "/api/v1/scan?store-descriptions=true&store-keywords=true", nil, nil)

	status, data = c.json(http.MethodGet, "/api/v1/articles?show-descriptions=true&show-keywords=true", nil)
	require.Equal(t, http.StatusOK, status, string(data))
	assert.Contains(t, string(data), `"description":"Stored description."`)
	assert.Contains(t, string(data), `"keywords":"go,rss"`)

	status, data = c.json(http.MethodGet, "/api/v1/articles", nil)
	require.Equal(t, http.StatusOK, status, string(data))
	assert.NotContains(t, string(data), `"description"`)
	assert.NotContains(t, string(data), `"keywords"`)

	status, data = c.json(http.MethodPost, "/api/v1/scan?store-descriptions=true&description-max-chars=-1", nil)
	require.Equal(t, http.StatusBadRequest, status, string(data))
}

func TestE2EInvalidMetadataEnvironmentFailsStartup(t *testing.T) {
	cmd := exec.CommandContext(context.Background(), binaryPath,
		"--listen", "127.0.0.1:0",
		"--db", filepath.Join(t.TempDir(), "test.db"),
	)
	env := filterEnv(os.Environ(),
		"BLOGWATCHER_STORE_DESCRIPTIONS", "BLOGWATCHER_DESCRIPTION_MAX_CHARS",
		"BLOGWATCHER_STORE_KEYWORDS", "BLOGWATCHER_UNSAFE_CLIENT",
	)
	cmd.Env = append(env, "BLOGWATCHER_DESCRIPTION_MAX_CHARS=10")
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "server should reject a description limit without description storage: %s", out)
	assert.Contains(t, string(out), "requires BLOGWATCHER_STORE_DESCRIPTIONS=true")
}
