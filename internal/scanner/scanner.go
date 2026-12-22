package scanner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/cenkalti/backoff/v5"
	"golang.org/x/sync/errgroup"

	"github.com/NextGenContributions/blogwatcher/internal/model"
	"github.com/NextGenContributions/blogwatcher/internal/rss"
	"github.com/NextGenContributions/blogwatcher/internal/scraper"
	"github.com/NextGenContributions/blogwatcher/internal/storage"
)

const (
	retryMaxTries       = 3
	retryInitialBackoff = 500 * time.Millisecond
)

type ScanResult struct {
	BlogName    string
	Dataset     string
	NewArticles int
	TotalFound  int
	Source      string
	Error       string
}

// Options controls optional metadata collection during scanning.
// Metadata is disabled by default.
type Options struct {
	StoreDescriptions   bool
	StoreKeywords       bool
	DescriptionMaxChars int
}

// DefaultOptions returns the default scan options with metadata disabled and
// the default description length limit applied when descriptions are enabled.
func DefaultOptions() Options {
	return Options{
		StoreDescriptions:   false,
		StoreKeywords:       false,
		DescriptionMaxChars: rss.DefaultDescriptionMaxChars,
	}
}

// Scanner orchestrates blog scanning using a Fetcher and Scraper.
type Scanner struct {
	fetcher *rss.Fetcher
	scraper *scraper.Scraper
}

// NewScanner creates a Scanner with the given fetcher and scraper.
func NewScanner(fetcher *rss.Fetcher, scraper *scraper.Scraper) *Scanner {
	return &Scanner{fetcher: fetcher, scraper: scraper}
}

// isFatalScanError returns true for errors that should abort the entire scan
// (context cancellation, DB errors) rather than being recorded as per-blog failures.
func isFatalScanError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	// Feed/scrape errors are recoverable — everything else (DB errors) is fatal.
	if rss.IsFeedError(err) || scraper.IsScrapeError(err) {
		return false
	}
	return true
}

// retryHTTP retries a transient HTTP operation with exponential backoff.
func retryHTTP[T any](ctx context.Context, op func() (T, error)) (T, error) {
	b := &backoff.ExponentialBackOff{
		InitialInterval:     retryInitialBackoff,
		RandomizationFactor: backoff.DefaultRandomizationFactor,
		Multiplier:          backoff.DefaultMultiplier,
		MaxInterval:         backoff.DefaultMaxInterval,
	}
	return backoff.Retry(ctx, op, backoff.WithBackOff(b), backoff.WithMaxTries(retryMaxTries))
}

func (s *Scanner) ScanBlog(ctx context.Context, db *storage.Database, blog model.Blog) (ScanResult, error) {
	return s.ScanBlogWithOptions(ctx, db, blog, DefaultOptions())
}

func (s *Scanner) ScanBlogWithOptions(ctx context.Context, db *storage.Database, blog model.Blog, options Options) (ScanResult, error) {
	var (
		articles []model.Article
		source   = "none"
	)

	feedURL := blog.FeedURL
	if feedURL == "" {
		discovered, err := retryHTTP(ctx, func() (string, error) {
			return s.fetcher.DiscoverFeedURL(ctx, blog.URL)
		})
		if err != nil {
			return ScanResult{BlogName: blog.Name, Dataset: blog.Dataset}, err
		}
		if discovered != "" {
			feedURL = discovered
		}
	}

	if feedURL != "" {
		feedArticles, err := retryHTTP(ctx, func() ([]rss.FeedArticle, error) {
			return s.fetcher.ParseFeedWithOptions(ctx, feedURL, rss.ParseOptions{
				StoreDescriptions:   options.StoreDescriptions,
				StoreKeywords:       options.StoreKeywords,
				DescriptionMaxChars: options.DescriptionMaxChars,
			})
		})
		if err != nil {
			// If there's a scraper fallback, try it before giving up.
			if blog.ScrapeSelector == "" {
				return ScanResult{BlogName: blog.Name, Dataset: blog.Dataset}, err
			}
			// Try scraper as fallback.
			scrapedArticles, scrapeErr := retryHTTP(ctx, func() ([]scraper.ScrapedArticle, error) {
				return s.scraper.ScrapeBlog(ctx, blog.URL, blog.ScrapeSelector)
			})
			if scrapeErr != nil {
				return ScanResult{BlogName: blog.Name, Dataset: blog.Dataset}, fmt.Errorf("RSS: %w; Scraper: %w", err, scrapeErr)
			}
			articles = convertScrapedArticles(blog.ID, scrapedArticles)
			source = "scraper"
		} else {
			articles = convertFeedArticles(blog.ID, feedArticles)
			source = "rss"
			// Persist discovered feed URL only after successful parse.
			if blog.FeedURL != feedURL {
				blog.FeedURL = feedURL
				if err := db.UpdateBlog(ctx, blog); err != nil {
					return ScanResult{BlogName: blog.Name, Dataset: blog.Dataset}, err
				}
			}
		}
	} else if blog.ScrapeSelector != "" {
		scrapedArticles, err := retryHTTP(ctx, func() ([]scraper.ScrapedArticle, error) {
			return s.scraper.ScrapeBlog(ctx, blog.URL, blog.ScrapeSelector)
		})
		if err != nil {
			return ScanResult{BlogName: blog.Name, Dataset: blog.Dataset}, err
		}
		articles = convertScrapedArticles(blog.ID, scrapedArticles)
		source = "scraper"
	}

	seenURLs := make(map[string]struct{})
	uniqueArticles := make([]model.Article, 0, len(articles))
	for _, article := range articles {
		if _, exists := seenURLs[article.URL]; exists {
			continue
		}
		seenURLs[article.URL] = struct{}{}
		uniqueArticles = append(uniqueArticles, article)
	}

	urlList := make([]string, 0, len(seenURLs))
	for url := range seenURLs {
		urlList = append(urlList, url)
	}

	existing, err := db.GetExistingArticleURLs(ctx, urlList)
	if err != nil {
		return ScanResult{BlogName: blog.Name, Dataset: blog.Dataset}, err
	}

	discoveredAt := time.Now()
	newArticles := make([]model.Article, 0, len(uniqueArticles))
	for _, article := range uniqueArticles {
		if _, exists := existing[article.URL]; exists {
			continue
		}
		article.DiscoveredDate = &discoveredAt
		newArticles = append(newArticles, article)
	}

	newCount := 0
	if len(newArticles) > 0 {
		count, err := db.AddArticlesBulk(ctx, newArticles)
		if err != nil {
			return ScanResult{BlogName: blog.Name, Dataset: blog.Dataset}, err
		}
		newCount = count
	}

	if err := db.UpdateBlogLastScanned(ctx, blog.ID, time.Now()); err != nil {
		return ScanResult{BlogName: blog.Name, Dataset: blog.Dataset}, err
	}

	return ScanResult{
		BlogName:    blog.Name,
		Dataset:     blog.Dataset,
		NewArticles: newCount,
		TotalFound:  len(seenURLs),
		Source:      source,
	}, nil
}

func (s *Scanner) ScanAllBlogs(ctx context.Context, db *storage.Database, workers int) ([]ScanResult, error) {
	return s.ScanAllBlogsWithOptions(ctx, db, workers, DefaultOptions())
}

func (s *Scanner) ScanAllBlogsWithOptions(ctx context.Context, db *storage.Database, workers int, options Options) ([]ScanResult, error) {
	return s.ScanAllBlogsWithOptionsInDataset(ctx, db, workers, options, "")
}

// ScanAllBlogsWithOptionsInDataset is ScanAllBlogsWithOptions restricted to
// dataset; an empty dataset scans every blog.
func (s *Scanner) ScanAllBlogsWithOptionsInDataset(ctx context.Context, db *storage.Database, workers int, options Options, dataset string) ([]ScanResult, error) {
	blogs, err := db.ListBlogsInDataset(ctx, dataset)
	if err != nil {
		return nil, err
	}
	if workers <= 1 {
		results := make([]ScanResult, 0, len(blogs))
		for _, blog := range blogs {
			result, scanErr := s.ScanBlogWithOptions(ctx, db, blog, options)
			if scanErr != nil {
				if isFatalScanError(scanErr) {
					return nil, fmt.Errorf("scan %s: %w", blog.Name, scanErr)
				}
				result.BlogName = blog.Name
				result.Dataset = blog.Dataset
				result.Error = scanErr.Error()
			}
			results = append(results, result)
		}
		return results, nil
	}

	type job struct {
		Index int
		Blog  model.Blog
	}
	jobs := make(chan job)
	results := make([]ScanResult, len(blogs))

	g, gctx := errgroup.WithContext(ctx)

	for i := 0; i < workers; i++ {
		g.Go(func() error {
			workerDB, openErr := storage.OpenDatabase(gctx, db.Path())
			if openErr != nil {
				return openErr
			}
			defer func() {
				if closeErr := workerDB.Close(); closeErr != nil {
					fmt.Fprintf(os.Stderr, "close: %v\n", closeErr)
				}
			}()
			for item := range jobs {
				result, scanErr := s.ScanBlogWithOptions(gctx, workerDB, item.Blog, options)
				if scanErr != nil {
					if isFatalScanError(scanErr) {
						return fmt.Errorf("scan %s: %w", item.Blog.Name, scanErr)
					}
					result.BlogName = item.Blog.Name
					result.Dataset = item.Blog.Dataset
					result.Error = scanErr.Error()
				}
				results[item.Index] = result
			}
			return nil
		})
	}

	g.Go(func() error {
		defer close(jobs)
		for index, blog := range blogs {
			select {
			case jobs <- job{Index: index, Blog: blog}:
			case <-gctx.Done():
				return gctx.Err()
			}
		}
		return nil
	})

	if err := g.Wait(); err != nil {
		return nil, err
	}

	return results, nil
}

func (s *Scanner) ScanBlogByName(ctx context.Context, db *storage.Database, name string) (*ScanResult, error) {
	return s.ScanBlogByNameWithOptions(ctx, db, name, DefaultOptions())
}

func (s *Scanner) ScanBlogByNameWithOptions(ctx context.Context, db *storage.Database, name string, options Options) (*ScanResult, error) {
	return s.ScanBlogByNameWithOptionsInDataset(ctx, db, name, options, "")
}

// ScanBlogByNameWithOptionsInDataset is ScanBlogByNameWithOptions with the
// blog lookup restricted to dataset when set.
func (s *Scanner) ScanBlogByNameWithOptionsInDataset(ctx context.Context, db *storage.Database, name string, options Options, dataset string) (*ScanResult, error) {
	blog, err := db.GetBlogByNameInDataset(ctx, name, dataset)
	if err != nil {
		return nil, err
	}
	if blog == nil {
		return nil, nil
	}
	result, err := s.ScanBlogWithOptions(ctx, db, *blog, options)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func convertFeedArticles(blogID int64, articles []rss.FeedArticle) []model.Article {
	result := make([]model.Article, 0, len(articles))
	for _, article := range articles {
		result = append(result, model.Article{
			BlogID:        blogID,
			Title:         article.Title,
			URL:           article.URL,
			PublishedDate: article.PublishedDate,
			IsRead:        false,
			Categories:    article.Categories,
			Keywords:      article.Keywords,
			Description:   article.Description,
		})
	}
	return result
}

func convertScrapedArticles(blogID int64, articles []scraper.ScrapedArticle) []model.Article {
	result := make([]model.Article, 0, len(articles))
	for _, article := range articles {
		result = append(result, model.Article{
			BlogID:        blogID,
			Title:         article.Title,
			URL:           article.URL,
			PublishedDate: article.PublishedDate,
			IsRead:        false,
		})
	}
	return result
}
