package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DataDog/go-secure-sdk/net/httpclient"

	"github.com/NextGenContributions/blogwatcher/internal/controller"
	"github.com/NextGenContributions/blogwatcher/internal/model"
	"github.com/NextGenContributions/blogwatcher/internal/opml"
	"github.com/NextGenContributions/blogwatcher/internal/rss"
	"github.com/NextGenContributions/blogwatcher/internal/scanner"
	"github.com/NextGenContributions/blogwatcher/internal/scraper"
	"github.com/NextGenContributions/blogwatcher/internal/version"
)

const (
	httpTimeout    = 30 * time.Second
	maxJSONBody    = 1 << 20  // 1 MiB
	maxImportBody  = 10 << 20 // 10 MiB
	maxWorkers     = 1024
	scanStatusDone = "done"
)

func (s *Server) newHTTPClient() *http.Client {
	if s.cfg.UnsafeClient {
		return httpclient.UnSafe(httpclient.WithTimeout(httpTimeout))
	}
	return httpclient.Safe(httpclient.WithTimeout(httpTimeout))
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, VersionResponse{Version: version.Version})
}

type addBlogRequest struct {
	Name           string `json:"name"`
	URL            string `json:"url"`
	FeedURL        string `json:"feed_url"`
	ScrapeSelector string `json:"scrape_selector"`
	Dataset        string `json:"dataset"`
}

func (s *Server) handleAddBlog(w http.ResponseWriter, r *http.Request) {
	var req addBlogRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		writeBodyError(w, err)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "name is required")
		return
	}
	dataset := strings.TrimSpace(req.Dataset)
	if queryDataset := strings.TrimSpace(r.URL.Query().Get("dataset")); queryDataset != "" {
		if dataset != "" && dataset != queryDataset {
			writeError(w, http.StatusBadRequest, "invalid_parameter", fmt.Sprintf("conflicting dataset values: body %q, query %q", dataset, queryDataset))
			return
		}
		dataset = queryDataset
	}
	if dataset == "" {
		dataset = s.cfg.DefaultDataset
	}
	if !s.datasetAllowed(dataset) {
		writeError(w, http.StatusBadRequest, "invalid_parameter", fmt.Sprintf("unknown dataset %q", dataset))
		return
	}
	blog, err := controller.AddBlogInDataset(r.Context(), s.db, req.Name, req.URL, req.FeedURL, req.ScrapeSelector, dataset)
	if err != nil {
		s.writeControllerError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, BlogResponse{Blog: blog})
}

func (s *Server) handleRemoveBlog(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	yes, err := queryBool(r.URL.Query(), "yes")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	if !yes {
		writeError(w, http.StatusBadRequest, "confirmation_required",
			fmt.Sprintf("confirmation required: pass yes=true to remove blog '%s'", name))
		return
	}
	dataset, ok := s.datasetForRequest(w, r)
	if !ok {
		return
	}
	if err := controller.RemoveBlogInDataset(r.Context(), s.db, name, dataset); err != nil {
		s.writeControllerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, RemoveBlogResponse{Name: name, Removed: true})
}

func (s *Server) handleListBlogs(w http.ResponseWriter, r *http.Request) {
	dataset, ok := s.datasetForRequest(w, r)
	if !ok {
		return
	}
	blogs, err := s.db.ListBlogsInDataset(r.Context(), dataset)
	if err != nil {
		s.writeControllerError(w, err)
		return
	}
	if blogs == nil {
		blogs = []model.Blog{}
	}
	writeJSON(w, http.StatusOK, BlogListResponse{Blogs: blogs, Count: len(blogs)})
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	silent, err := queryBool(q, "silent")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	workers := s.cfg.DefaultWorkers
	if raw := q.Get("workers"); raw != "" {
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil || parsed < 1 || parsed > maxWorkers {
			writeError(w, http.StatusBadRequest, "invalid_parameter",
				fmt.Sprintf("invalid value for \"workers\": %q (expected an integer between 1 and %d)", raw, maxWorkers))
			return
		}
		workers = parsed
	}
	scanOptions, optionErr := s.resolveScanOptions(q)
	if optionErr != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", optionErr.Error())
		return
	}
	blogName := q.Get("blog")
	dataset, datasetOK := s.datasetForRequest(w, r)
	if !datasetOK {
		return
	}
	client := s.newHTTPClient()
	sc := scanner.NewScanner(rss.NewFetcher(client), scraper.NewScraper(client))

	if blogName != "" {
		result, scanErr := sc.ScanBlogByNameWithOptionsInDataset(r.Context(), s.db, blogName, scanOptions, dataset)
		if scanErr != nil {
			s.writeScanError(w, scanErr)
			return
		}
		if result == nil {
			s.writeControllerError(w, controller.BlogNotFoundError{Name: blogName})
			return
		}
		if silent {
			writeJSON(w, http.StatusOK, ScanSilentResponse{Status: scanStatusDone})
			return
		}
		sr := scanResultFromScanner(*result)
		resp := ScanResponse{Results: []ScanResult{sr}, TotalNew: sr.NewArticles, Succeeded: 1}
		if sr.Error != "" {
			resp.Succeeded = 0
			resp.Failed = 1
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	blogs, err := s.db.ListBlogsInDataset(r.Context(), dataset)
	if err != nil {
		s.writeControllerError(w, err)
		return
	}
	if len(blogs) == 0 {
		if silent {
			writeJSON(w, http.StatusOK, ScanSilentResponse{Status: scanStatusDone})
			return
		}
		writeJSON(w, http.StatusOK, ScanResponse{Results: []ScanResult{}})
		return
	}

	results, err := sc.ScanAllBlogsWithOptionsInDataset(r.Context(), s.db, workers, scanOptions, dataset)
	if err != nil {
		s.writeScanError(w, err)
		return
	}
	resp := ScanResponse{Results: make([]ScanResult, 0, len(results))}
	for _, result := range results {
		sr := scanResultFromScanner(result)
		resp.Results = append(resp.Results, sr)
		if sr.Error != "" {
			resp.Failed++
		} else {
			resp.Succeeded++
			resp.TotalNew += sr.NewArticles
		}
	}
	if silent {
		if resp.Failed > 0 {
			s.logger.Warn("scan completed with failures", "failed", resp.Failed, "total", len(results))
		}
		if resp.Failed == len(results) {
			writeError(w, http.StatusBadGateway, "scan_failed",
				fmt.Sprintf("scan failed: all %d blog(s) failed", resp.Failed))
			return
		}
		writeJSON(w, http.StatusOK, ScanSilentResponse{Status: scanStatusDone})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) writeScanError(w http.ResponseWriter, err error) {
	s.logger.Warn("scan failed", "error", err)
	writeError(w, http.StatusBadGateway, "scan_failed", err.Error())
}

func scanResultFromScanner(result scanner.ScanResult) ScanResult {
	return ScanResult{
		BlogName:    result.BlogName,
		Dataset:     result.Dataset,
		NewArticles: result.NewArticles,
		TotalFound:  result.TotalFound,
		Source:      result.Source,
		Error:       result.Error,
	}
}

func (s *Server) handleListArticles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	showAll, err := queryBool(q, "all")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	since, before, err := parseDateRange(q.Get("since"), q.Get("before"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_date", err.Error())
		return
	}
	showDescriptions, err := queryBoolDefault(q, "show-descriptions", false)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	showKeywords, err := queryBoolDefault(q, "show-keywords", false)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	dataset, datasetOK := s.datasetForRequest(w, r)
	if !datasetOK {
		return
	}
	articles, blogNames, err := controller.GetArticlesInDataset(r.Context(), s.db, showAll, q.Get("blog"), q.Get("category"), since, before, dataset)
	if err != nil {
		s.writeControllerError(w, err)
		return
	}
	resp := ArticleListResponse{Articles: make([]ArticleResponse, 0, len(articles)), Count: len(articles)}
	for _, article := range articles {
		resp.Articles = append(resp.Articles, newArticleResponse(article, blogNames[article.BlogID], showDescriptions, showKeywords))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	s.setArticleRead(w, r, true)
}

func (s *Server) handleMarkUnread(w http.ResponseWriter, r *http.Request) {
	s.setArticleRead(w, r, false)
}

func (s *Server) setArticleRead(w http.ResponseWriter, r *http.Request, read bool) {
	articleID, err := parseArticleID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_article_id", err.Error())
		return
	}
	var article model.Article
	if read {
		article, err = controller.MarkArticleRead(r.Context(), s.db, articleID)
	} else {
		article, err = controller.MarkArticleUnread(r.Context(), s.db, articleID)
	}
	if err != nil {
		s.writeControllerError(w, err)
		return
	}

	already := article.IsRead == read
	blogName := s.blogName(r.Context(), article.BlogID)
	if blog, err := s.db.GetBlog(r.Context(), article.BlogID); err == nil && blog != nil {
		article.Dataset = blog.Dataset
	}
	article.IsRead = read
	status := "marked"
	if read {
		if already {
			status = "already_read"
		}
	} else {
		status = "marked_unread"
		if already {
			status = "already_unread"
		}
	}
	writeJSON(w, http.StatusOK, ArticleStatusResponse{
		Article: newArticleResponse(article, blogName, false, false),
		Status:  status,
		Changed: !already,
	})
}

func (s *Server) handleReadAll(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	yes, err := queryBool(q, "yes")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	blogName := q.Get("blog")
	dataset, datasetOK := s.datasetForRequest(w, r)
	if !datasetOK {
		return
	}
	articles, blogNames, err := controller.GetArticlesInDataset(r.Context(), s.db, false, blogName, "", nil, nil, dataset)
	if err != nil {
		s.writeControllerError(w, err)
		return
	}
	if len(articles) == 0 {
		writeJSON(w, http.StatusOK, ReadAllResponse{MarkedCount: 0, Articles: []ArticleResponse{}})
		return
	}
	if !yes {
		writeError(w, http.StatusBadRequest, "confirmation_required",
			fmt.Sprintf("confirmation required: pass yes=true to mark %d article(s) as read", len(articles)))
		return
	}
	marked, err := controller.MarkAllArticlesReadInDataset(r.Context(), s.db, blogName, dataset)
	if err != nil {
		s.writeControllerError(w, err)
		return
	}
	resp := ReadAllResponse{MarkedCount: len(marked), Articles: make([]ArticleResponse, 0, len(marked))}
	for _, article := range marked {
		article.IsRead = true
		resp.Articles = append(resp.Articles, newArticleResponse(article, blogNames[article.BlogID], false, false))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	data, err := readImportBody(w, r)
	if err != nil {
		writeBodyError(w, err)
		return
	}
	if _, err := opml.Parse(bytes.NewReader(data)); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_opml", fmt.Sprintf("parse OPML: %v", err))
		return
	}
	dataset, datasetOK := s.datasetForRequest(w, r)
	if !datasetOK {
		return
	}
	added, skipped, err := controller.ImportOPMLInDataset(r.Context(), s.db, bytes.NewReader(data), dataset)
	if err != nil {
		s.writeControllerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ImportResponse{Imported: added, Skipped: skipped})
}

func readImportBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, maxImportBody)
		if err := r.ParseMultipartForm(maxImportBody); err != nil {
			return nil, err
		}
		if r.MultipartForm != nil {
			defer func() {
				if err := r.MultipartForm.RemoveAll(); err != nil {
					slog.Error("remove multipart temp files", "error", err)
				}
			}()
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			return nil, fmt.Errorf("missing multipart file field \"file\": %w", err)
		}
		defer func() {
			if err := file.Close(); err != nil {
				slog.Error("close uploaded file", "error", err)
			}
		}()
		return io.ReadAll(file)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBody)
	return io.ReadAll(r.Body)
}

func (s *Server) blogName(ctx context.Context, blogID int64) string {
	blog, err := s.db.GetBlog(ctx, blogID)
	if err != nil || blog == nil {
		return ""
	}
	return blog.Name
}

func parseArticleID(value string) (int64, error) {
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid article id: %s", value)
	}
	return parsed, nil
}

func parseDateFilter(dateStr string) (*time.Time, error) {
	if dateStr == "" {
		return nil, nil
	}
	parsed, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return nil, fmt.Errorf("invalid date format: %s, expected YYYY-MM-DD", dateStr)
	}
	return &parsed, nil
}

func parseDateRange(sinceStr, beforeStr string) (*time.Time, *time.Time, error) {
	since, err := parseDateFilter(sinceStr)
	if err != nil {
		return nil, nil, err
	}
	before, err := parseDateFilter(beforeStr)
	if err != nil {
		return nil, nil, err
	}
	if since != nil && before != nil && since.After(*before) {
		return nil, nil, fmt.Errorf("since (%s) must be on or before before (%s)", sinceStr, beforeStr)
	}
	return since, before, nil
}

func queryBool(q url.Values, name string) (bool, error) {
	return queryBoolDefault(q, name, false)
}

func queryBoolDefault(q url.Values, name string, defaultValue bool) (bool, error) {
	if !q.Has(name) {
		return defaultValue, nil
	}
	raw := q.Get(name)
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("invalid value for %q: %q (expected true or false)", name, raw)
	}
	return parsed, nil
}

func (s *Server) resolveScanOptions(q url.Values) (scanner.Options, error) {
	storeDescriptions, err := queryBoolDefault(q, "store-descriptions", s.cfg.StoreDescriptions)
	if err != nil {
		return scanner.Options{}, err
	}
	storeKeywords, err := queryBoolDefault(q, "store-keywords", s.cfg.StoreKeywords)
	if err != nil {
		return scanner.Options{}, err
	}

	maxQuerySet := q.Has("description-max-chars")
	if !storeDescriptions && (maxQuerySet || s.cfg.DescriptionMaxCharsConfigured) {
		return scanner.Options{}, errors.New("description maximum requires description storage to be enabled")
	}
	maxChars := s.cfg.DescriptionMaxChars
	if maxQuerySet {
		raw := q.Get("description-max-chars")
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil {
			return scanner.Options{}, fmt.Errorf("invalid value for \"description-max-chars\": %q (expected an integer)", raw)
		}
		maxChars = parsed
	}
	if storeDescriptions && maxChars < 0 {
		return scanner.Options{}, errors.New("description maximum must be zero or greater")
	}

	return scanner.Options{
		StoreDescriptions:   storeDescriptions,
		StoreKeywords:       storeKeywords,
		DescriptionMaxChars: maxChars,
	}, nil
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func writeBodyError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, "request_too_large",
			fmt.Sprintf("request body exceeds %d bytes", maxErr.Limit))
		return
	}
	writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
}
