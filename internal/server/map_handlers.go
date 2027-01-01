package server

import (
	"net/http"

	"assetroom/internal/store"
)

func (s *Server) handleAdminMap(w http.ResponseWriter, r *http.Request, _, _ string) {
	m, err := s.store.AdminAssetMap(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) handleAdminSaveMapPositions(w http.ResponseWriter, r *http.Request, _, _ string) {
	var req struct {
		Positions map[string]store.MapPosition `json:"positions"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.store.SaveMapPositions(r.Context(), req.Positions); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAdminResetMapPositions(w http.ResponseWriter, r *http.Request, _, _ string) {
	if err := s.store.ResetMapPositions(r.Context()); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
