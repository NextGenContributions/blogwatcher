package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/NextGenContributions/blogwatcher/internal/controller"
)

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorResponse struct {
	Error errorDetail `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("encode response", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{Error: errorDetail{Code: code, Message: message}})
}

// writeControllerError maps domain errors from the controller package to HTTP
// status codes and stable error codes. Unknown errors are logged and reported
// as generic 500 responses so internal details do not leak to clients.
func (s *Server) writeControllerError(w http.ResponseWriter, err error) {
	var blogNotFound controller.BlogNotFoundError
	if errors.As(err, &blogNotFound) {
		writeError(w, http.StatusNotFound, "blog_not_found", blogNotFound.Error())
		return
	}
	var blogExists controller.BlogAlreadyExistsError
	if errors.As(err, &blogExists) {
		writeError(w, http.StatusConflict, "blog_already_exists", blogExists.Error())
		return
	}
	var articleNotFound controller.ArticleNotFoundError
	if errors.As(err, &articleNotFound) {
		writeError(w, http.StatusNotFound, "article_not_found", articleNotFound.Error())
		return
	}
	var invalidURL controller.InvalidURLError
	if errors.As(err, &invalidURL) {
		writeError(w, http.StatusBadRequest, "invalid_url", invalidURL.Error())
		return
	}
	s.logger.Error("request failed", "error", err)
	writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
}
