// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"net/http"

	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Error codes of the drive endpoints.
const (
	CodeInvalidID   = "invalid_drive_id"
	CodeNotFound    = "drive_not_found"
	CodeUnavailable = "smart_unavailable"
	CodeListFailed  = "drive_list_failed"
)

type unavailableResponse struct {
	Error  string `json:"error"`
	Reason string `json:"reason"`
}

// Routes registers the drive endpoints on mux (behind the session
// middleware). Only GET (and HEAD) is served.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/drives", s.HandleList)
	mux.HandleFunc("GET /api/drives/{id}", s.HandleDetail)
}

// HandleList serves GET /api/drives: all drives without details. Without
// smartctl the answer is 200 with available=false and a reason.
func (s *Service) HandleList(w http.ResponseWriter, r *http.Request) {
	httpjson.Write(w, http.StatusOK, s.Status(r.Context()))
}

// HandleDetail serves GET /api/drives/{id}. The id is validated and only
// compared with the names from lsblk; it never reaches a command.
func (s *Service) HandleDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ValidID(id) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidID)
		return
	}
	st, d := s.Drive(r.Context(), id)
	switch {
	case !st.Available:
		httpjson.Write(w, http.StatusServiceUnavailable, unavailableResponse{Error: CodeUnavailable, Reason: st.Reason})
	case st.Error != "":
		httpjson.Error(w, http.StatusInternalServerError, CodeListFailed)
	case d == nil:
		httpjson.Error(w, http.StatusNotFound, CodeNotFound)
	default:
		httpjson.Write(w, http.StatusOK, d)
	}
}

// ValidID reports whether id looks like a kernel block device name.
func ValidID(id string) bool {
	return namePattern.MatchString(id) && !ignored(id)
}
