// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"net/http"

	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Error codes of the pool endpoints.
const (
	CodeInvalidPoolName = "invalid_pool_name"
	CodePoolNotFound    = "pool_not_found"
	CodeUnavailable     = "zfs_unavailable"
	CodeCommandFailed   = "zfs_command_failed"
)

// unavailableResponse is the body of a 503, e.g. from GET /api/pools/{name}.
type unavailableResponse struct {
	Error  string `json:"error"`
	Reason string `json:"reason"`
}

// Routes registers the pool endpoints on mux. The mux must sit behind the
// session middleware. Only GET (and HEAD) is served.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/pools", s.HandleList)
	mux.HandleFunc("GET /api/pools/{name}", s.HandleDetail)
	mux.HandleFunc("GET /api/datasets", s.HandleDatasets)
	mux.HandleFunc("GET /api/datasets/{name...}", s.HandleDataset)
	mux.HandleFunc("GET /api/snapshots", s.HandleSnapshots)
}

// writeUnread answers a request for data that could not be read, and reports
// whether it could.
func writeUnread(w http.ResponseWriter, available bool, reason, err string) bool {
	switch {
	case !available:
		httpjson.Write(w, http.StatusServiceUnavailable, unavailableResponse{Error: CodeUnavailable, Reason: reason})
	case err != "":
		httpjson.Error(w, http.StatusInternalServerError, CodeCommandFailed)
	default:
		return true
	}
	return false
}

// HandleList serves GET /api/pools: all pools without the vdev tree. If
// ZFS is not available, the answer is still 200 with available=false and
// a reason, so that the UI can show it instead of an error. If reading
// failed, error is set and the pools are the last result (stale_since)
// or empty.
func (s *Service) HandleList(w http.ResponseWriter, r *http.Request) {
	st := s.Status(r.Context())
	for i := range st.Pools {
		st.Pools[i].VdevGroups = nil
	}
	httpjson.Write(w, http.StatusOK, st)
}

// HandleDetail serves GET /api/pools/{name}: one pool with its vdev tree.
func (s *Service) HandleDetail(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !ValidPoolName(name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidPoolName)
		return
	}
	st := s.Status(r.Context())
	if !writeUnread(w, st.Available, st.Reason, st.Error) {
		return
	}
	for _, p := range st.Pools {
		if p.Name == name {
			p.RootPoolStatus = st.RootPoolStatus
			httpjson.Write(w, http.StatusOK, p)
			return
		}
	}
	httpjson.Error(w, http.StatusNotFound, CodePoolNotFound)
}
