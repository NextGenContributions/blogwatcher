package model

import "time"

type Blog struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	URL            string     `json:"url"`
	FeedURL        string     `json:"feed_url"`
	ScrapeSelector string     `json:"scrape_selector"`
	LastScanned    *time.Time `json:"last_scanned"`
}

type Article struct {
	ID             int64      `json:"id"`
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
