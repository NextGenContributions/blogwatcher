package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/NextGenContributions/blogwatcher/internal/model"
	"github.com/NextGenContributions/blogwatcher/internal/opml"
	"github.com/NextGenContributions/blogwatcher/internal/storage"
)

type BlogNotFoundError struct {
	Name string
}

func (e BlogNotFoundError) Error() string {
	return fmt.Sprintf("Blog '%s' not found", e.Name)
}

type BlogAlreadyExistsError struct {
	Field string
	Value string
}

func (e BlogAlreadyExistsError) Error() string {
	return fmt.Sprintf("Blog with %s '%s' already exists", e.Field, e.Value)
}

type ArticleNotFoundError struct {
	ID int64
}

func (e ArticleNotFoundError) Error() string {
	return fmt.Sprintf("Article %d not found", e.ID)
}

type InvalidURLError struct {
	URL string
}

func (e InvalidURLError) Error() string {
	return fmt.Sprintf("Invalid URL: %s", e.URL)
}

// validateHTTPURL returns an InvalidURLError unless s parses as an absolute
// http or https URL with a non-empty host. A bare scheme like "https://" is
// rejected because url.Parse accepts it with an empty Host.
func validateHTTPURL(s string) error {
	parsed, err := url.Parse(s)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return InvalidURLError{URL: s}
	}
	return nil
}

func AddBlog(ctx context.Context, db *storage.Database, name string, urlStr string, feedURL string, scrapeSelector string) (model.Blog, error) {
	return AddBlogInDataset(ctx, db, name, urlStr, feedURL, scrapeSelector, "")
}

// AddBlogInDataset is AddBlog assigning the new blog to dataset. Name
// uniqueness is checked within the dataset; URL uniqueness stays global so
// the same feed cannot be tracked twice under different datasets.
func AddBlogInDataset(ctx context.Context, db *storage.Database, name string, urlStr string, feedURL string, scrapeSelector string, dataset string) (model.Blog, error) {
	if err := validateHTTPURL(urlStr); err != nil {
		return model.Blog{}, err
	}
	if feedURL != "" {
		if err := validateHTTPURL(feedURL); err != nil {
			return model.Blog{}, err
		}
	}

	if existing, err := db.GetBlogByNameInDataset(ctx, name, dataset); err != nil {
		return model.Blog{}, err
	} else if existing != nil {
		return model.Blog{}, BlogAlreadyExistsError{Field: "name", Value: name}
	}
	if existing, err := db.GetBlogByURL(ctx, urlStr); err != nil {
		return model.Blog{}, err
	} else if existing != nil {
		return model.Blog{}, BlogAlreadyExistsError{Field: "URL", Value: urlStr}
	}

	blog := model.Blog{
		Name:           name,
		URL:            urlStr,
		FeedURL:        feedURL,
		ScrapeSelector: scrapeSelector,
		Dataset:        dataset,
	}
	return db.AddBlog(ctx, blog)
}

func RemoveBlog(ctx context.Context, db *storage.Database, name string) error {
	return RemoveBlogInDataset(ctx, db, name, "")
}

// RemoveBlogInDataset removes the named blog, restricted to dataset when set.
func RemoveBlogInDataset(ctx context.Context, db *storage.Database, name string, dataset string) error {
	blog, err := db.GetBlogByNameInDataset(ctx, name, dataset)
	if err != nil {
		return err
	}
	if blog == nil {
		return BlogNotFoundError{Name: name}
	}
	_, err = db.RemoveBlog(ctx, blog.ID)
	return err
}

func GetArticles(ctx context.Context, db *storage.Database, showAll bool, blogName string, category string, since *time.Time, before *time.Time) ([]model.Article, map[int64]string, error) {
	return GetArticlesInDataset(ctx, db, showAll, blogName, category, since, before, "")
}

// GetArticlesInDataset is GetArticles optionally restricted to dataset.
// Returned articles carry their blog's Dataset.
func GetArticlesInDataset(ctx context.Context, db *storage.Database, showAll bool, blogName string, category string, since *time.Time, before *time.Time, dataset string) ([]model.Article, map[int64]string, error) {
	var blogID *int64
	if blogName != "" {
		blog, err := db.GetBlogByNameInDataset(ctx, blogName, dataset)
		if err != nil {
			return nil, nil, err
		}
		if blog == nil {
			return nil, nil, BlogNotFoundError{Name: blogName}
		}
		blogID = &blog.ID
	}

	var categoryPtr *string
	if category != "" {
		categoryPtr = &category
	}

	articles, err := db.ListArticlesInDataset(ctx, !showAll, blogID, categoryPtr, since, before, dataset)
	if err != nil {
		return nil, nil, err
	}
	blogs, err := db.ListBlogs(ctx)
	if err != nil {
		return nil, nil, err
	}
	blogNames := make(map[int64]string)
	blogDatasets := make(map[int64]string, len(blogs))
	for _, blog := range blogs {
		blogNames[blog.ID] = blog.Name
		blogDatasets[blog.ID] = blog.Dataset
	}
	for i := range articles {
		articles[i].Dataset = blogDatasets[articles[i].BlogID]
	}

	return articles, blogNames, nil
}

func MarkArticleRead(ctx context.Context, db *storage.Database, articleID int64) (model.Article, error) {
	article, err := db.GetArticle(ctx, articleID)
	if err != nil {
		return model.Article{}, err
	}
	if article == nil {
		return model.Article{}, ArticleNotFoundError{ID: articleID}
	}
	if !article.IsRead {
		_, err = db.MarkArticleRead(ctx, articleID)
		if err != nil {
			return model.Article{}, err
		}
	}
	return *article, nil
}

func MarkAllArticlesRead(ctx context.Context, db *storage.Database, blogName string) ([]model.Article, error) {
	return MarkAllArticlesReadInDataset(ctx, db, blogName, "")
}

// MarkAllArticlesReadInDataset is MarkAllArticlesRead optionally restricted
// to dataset (and to blogName when set).
func MarkAllArticlesReadInDataset(ctx context.Context, db *storage.Database, blogName string, dataset string) ([]model.Article, error) {
	var blogID *int64
	resolvedDataset := dataset
	if blogName != "" {
		blog, err := db.GetBlogByNameInDataset(ctx, blogName, dataset)
		if err != nil {
			return nil, err
		}
		if blog == nil {
			return nil, BlogNotFoundError{Name: blogName}
		}
		blogID = &blog.ID
		resolvedDataset = blog.Dataset
	}

	articles, err := db.ListArticlesInDataset(ctx, true, blogID, nil, nil, nil, dataset)
	if err != nil {
		return nil, err
	}

	for i := range articles {
		articles[i].Dataset = resolvedDataset
		_, err := db.MarkArticleRead(ctx, articles[i].ID)
		if err != nil {
			return nil, err
		}
	}

	return articles, nil
}

func ImportOPML(ctx context.Context, db *storage.Database, r io.Reader) (added int, skipped int, err error) {
	return ImportOPMLInDataset(ctx, db, r, "")
}

// ImportOPMLInDataset is ImportOPML assigning imported blogs to dataset.
func ImportOPMLInDataset(ctx context.Context, db *storage.Database, r io.Reader, dataset string) (added int, skipped int, err error) {
	feeds, err := opml.Parse(r)
	if err != nil {
		return 0, 0, err
	}
	for _, feed := range feeds {
		siteURL := feed.SiteURL
		if siteURL == "" {
			siteURL = feed.FeedURL
		}
		title := strings.TrimSpace(feed.Title)
		if title == "" {
			title = siteURL
		}
		_, err := AddBlogInDataset(ctx, db, title, siteURL, feed.FeedURL, "", dataset)
		if err != nil {
			var alreadyExists BlogAlreadyExistsError
			var invalidURL InvalidURLError
			if errors.As(err, &alreadyExists) || errors.As(err, &invalidURL) {
				skipped++
				continue
			}
			return added, skipped, err
		}
		added++
	}
	return added, skipped, nil
}

func MarkArticleUnread(ctx context.Context, db *storage.Database, articleID int64) (model.Article, error) {
	article, err := db.GetArticle(ctx, articleID)
	if err != nil {
		return model.Article{}, err
	}
	if article == nil {
		return model.Article{}, ArticleNotFoundError{ID: articleID}
	}
	if article.IsRead {
		_, err = db.MarkArticleUnread(ctx, articleID)
		if err != nil {
			return model.Article{}, err
		}
	}
	return *article, nil
}
