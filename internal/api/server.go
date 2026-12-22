package api

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/NextGenContributions/blogwatcher/internal/rss"
	"github.com/NextGenContributions/blogwatcher/internal/storage"
)

// DefaultWorkers is the number of concurrent scan workers used when the
// request does not specify a workers parameter.
const DefaultWorkers = 8

// Config holds the server runtime configuration.
type Config struct {
	// UnsafeClient disables SSRF protection for outbound HTTP requests.
	UnsafeClient bool
	// DefaultWorkers is used when the scan endpoint does not receive a
	// workers query parameter. Non-positive values fall back to DefaultWorkers.
	DefaultWorkers int
	// StoreDescriptions and StoreKeywords set the server-wide defaults for
	// optional article metadata collection during scans. They can be overridden
	// per scan request.
	StoreDescriptions bool
	StoreKeywords     bool
	// DescriptionMaxChars is the default description limit when description
	// storage is enabled; zero means unlimited. DescriptionMaxCharsConfigured
	// records whether the value was explicitly configured (via environment) so
	// that a limit supplied while descriptions are disabled is rejected.
	DescriptionMaxChars           int
	DescriptionMaxCharsConfigured bool
	// Datasets is the allowlist of dataset names accepted in the `dataset`
	// query parameter (and the add-blog body field). Empty means any dataset
	// (including the unassigned '' bucket) is accepted.
	Datasets []string
	// DefaultDataset is applied when a request does not specify a dataset.
	// Empty means unscoped (all datasets).
	DefaultDataset string
	// Logger receives request and error logs. Nil uses slog.Default().
	Logger *slog.Logger
}

// Server serves the BlogWatcher HTTP API on top of a single database.
type Server struct {
	db     *storage.Database
	cfg    Config
	logger *slog.Logger
	mux    *http.ServeMux
}

// New builds a Server bound to db.
func New(db *storage.Database, cfg Config) *Server {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.DefaultWorkers <= 0 {
		cfg.DefaultWorkers = DefaultWorkers
	}
	if cfg.DescriptionMaxChars == 0 && !cfg.DescriptionMaxCharsConfigured {
		cfg.DescriptionMaxChars = rss.DefaultDescriptionMaxChars
	}
	s := &Server{
		db:     db,
		cfg:    cfg,
		logger: cfg.Logger,
		mux:    http.NewServeMux(),
	}
	s.routes()
	return s
}

// Handler returns the HTTP handler including middleware.
func (s *Server) Handler() http.Handler {
	return s.recoverMiddleware(s.logMiddleware(s.mux))
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /openapi.json", s.handleOpenAPI)
	s.mux.HandleFunc("GET /api/v1/version", s.handleVersion)

	s.mux.HandleFunc("GET /api/v1/datasets", s.handleListDatasets)
	s.mux.HandleFunc("GET /api/v1/blogs", s.handleListBlogs)
	s.mux.HandleFunc("POST /api/v1/blogs", s.handleAddBlog)
	s.mux.HandleFunc("DELETE /api/v1/blogs/{name}", s.handleRemoveBlog)

	s.mux.HandleFunc("POST /api/v1/scan", s.handleScan)

	s.mux.HandleFunc("GET /api/v1/articles", s.handleListArticles)
	s.mux.HandleFunc("POST /api/v1/articles/read-all", s.handleReadAll)
	s.mux.HandleFunc("PUT /api/v1/articles/{id}/read", s.handleMarkRead)
	s.mux.HandleFunc("DELETE /api/v1/articles/{id}/read", s.handleMarkUnread)

	s.mux.HandleFunc("POST /api/v1/import", s.handleImport)

	s.mux.HandleFunc("/", s.handleNotFound)
}

// statusRecorder captures the response status for request logging.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (s *Server) logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		s.logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("panic in request handler", "panic", rec, "method", r.Method, "path", r.URL.Path)
				writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "no endpoint matches "+r.Method+" "+r.URL.Path)
}
