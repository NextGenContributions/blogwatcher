package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/NextGenContributions/blogwatcher/internal/model"
)

// datasetForRequest resolves the effective dataset for a request: the
// `dataset` query parameter when present, otherwise the configured default
// (empty = unscoped, all datasets). An unknown dataset against a configured
// allowlist is rejected with 400 and ok=false (response already written).
func (s *Server) datasetForRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	dataset := strings.TrimSpace(r.URL.Query().Get("dataset"))
	if dataset == "" {
		dataset = s.cfg.DefaultDataset
	}
	if !s.datasetAllowed(dataset) {
		writeError(w, http.StatusBadRequest, "invalid_parameter", fmt.Sprintf("unknown dataset %q", dataset))
		return "", false
	}
	return dataset, true
}

func (s *Server) datasetAllowed(dataset string) bool {
	if dataset == "" || len(s.cfg.Datasets) == 0 {
		return true
	}
	for _, allowed := range s.cfg.Datasets {
		if allowed == dataset {
			return true
		}
	}
	return false
}

func (s *Server) handleListDatasets(w http.ResponseWriter, r *http.Request) {
	infos, err := s.db.DatasetCounts(r.Context())
	if err != nil {
		s.writeControllerError(w, err)
		return
	}
	seen := make(map[string]bool, len(infos))
	for _, info := range infos {
		seen[info.Dataset] = true
	}
	// Surface configured-but-empty datasets so clients can discover them.
	for _, name := range s.cfg.Datasets {
		if !seen[name] {
			infos = append(infos, model.DatasetInfo{Dataset: name})
		}
	}
	if infos == nil {
		infos = []model.DatasetInfo{}
	}
	writeJSON(w, http.StatusOK, DatasetListResponse{Datasets: infos, Count: len(infos)})
}
