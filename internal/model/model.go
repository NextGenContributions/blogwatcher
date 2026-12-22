package model

import "time"

type Blog struct {
	ID             int64      `json:"id"`
	Dataset        string     `json:"dataset"`
	Name           string     `json:"name"`
	URL            string     `json:"url"`
	FeedURL        string     `json:"feed_url"`
	ScrapeSelector string     `json:"scrape_selector"`
	LastScanned    *time.Time `json:"last_scanned"`
}

type Article struct {
	ID             int64      `json:"id"`
	Dataset        string     `json:"dataset,omitempty"`
	BlogID         int64      `json:"blog_id"`
	Title          string     `json:"title"`
	URL            string     `json:"url"`
	PublishedDate  *time.Time `json:"published_date"`
	DiscoveredDate *time.Time `json:"discovered_date"`
	IsRead         bool       `json:"is_read"`
	Categories     []string   `json:"categories"`
	Keywords       string     `json:"keywords,omitempty"`
	Description    string     `json:"description,omitempty"`
}

// DatasetInfo summarises one dataset (a named grouping of blogs) in the
// merged database. Dataset is the blog-level grouping, distinct from an
// article's feed categories.
type DatasetInfo struct {
	Dataset  string `json:"dataset"`
	Blogs    int    `json:"blogs"`
	Articles int    `json:"articles"`
	Unread   int    `json:"unread"`
}
