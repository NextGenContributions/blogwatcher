package api

import "github.com/NextGenContributions/blogwatcher/internal/model"

// BlogResponse wraps a single blog.
type BlogResponse struct {
	Blog model.Blog `json:"blog"`
}

// BlogListResponse lists tracked blogs.
type BlogListResponse struct {
	Blogs []model.Blog `json:"blogs"`
	Count int          `json:"count"`
}

// RemoveBlogResponse reports a removed blog.
type RemoveBlogResponse struct {
	Name    string `json:"name"`
	Removed bool   `json:"removed"`
}

// ScanResult describes the outcome of scanning one blog.
type ScanResult struct {
	BlogName    string `json:"blog_name"`
	Dataset     string `json:"dataset"`
	NewArticles int    `json:"new_articles"`
	TotalFound  int    `json:"total_found"`
	Source      string `json:"source"`
	Error       string `json:"error,omitempty"`
}

// ScanResponse is returned by non-silent scan requests.
type ScanResponse struct {
	Results   []ScanResult `json:"results"`
	TotalNew  int          `json:"total_new"`
	Succeeded int          `json:"succeeded"`
	Failed    int          `json:"failed"`
}

// ScanSilentResponse is returned when silent=true.
type ScanSilentResponse struct {
	Status string `json:"status"`
}

// ArticleResponse is an article plus its blog name, matching what the CLI
// printed alongside each article.
type ArticleResponse struct {
	model.Article
	BlogName string `json:"blog_name"`
}

// ArticleListResponse lists articles.
type ArticleListResponse struct {
	Articles []ArticleResponse `json:"articles"`
	Count    int               `json:"count"`
}

// ArticleStatusResponse is returned by read/unread requests.
type ArticleStatusResponse struct {
	Article ArticleResponse `json:"article"`
	Status  string          `json:"status"`
	Changed bool            `json:"changed"`
}

// ReadAllResponse is returned by read-all requests.
type ReadAllResponse struct {
	MarkedCount int               `json:"marked_count"`
	Articles    []ArticleResponse `json:"articles"`
}

// ImportResponse reports how many feeds an OPML import added or skipped.
type ImportResponse struct {
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
}

// VersionResponse reports the running server version.
type VersionResponse struct {
	Version string `json:"version"`
}

func newArticleResponse(article model.Article, blogName string, showDescriptions, showKeywords bool) ArticleResponse {
	categories := article.Categories
	if categories == nil {
		categories = []string{}
	}
	article.Categories = categories
	if !showDescriptions {
		article.Description = ""
	}
	if !showKeywords {
		article.Keywords = ""
	}
	return ArticleResponse{Article: article, BlogName: blogName}
}

// DatasetListResponse lists datasets (blog groupings) with tallies.
type DatasetListResponse struct {
	Datasets []model.DatasetInfo `json:"datasets"`
	Count    int                 `json:"count"`
}
