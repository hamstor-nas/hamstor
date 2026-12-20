// SPDX-License-Identifier: AGPL-3.0-only

// Package server contains the HTTP handlers of hamstor: the JSON API under
// /api/ and the embedded single-page application for everything else.
package server

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Status values of the health endpoint.
const StatusOK = "ok"

// HealthResponse is the body of GET /api/health.
type HealthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
}

// Options are the dependencies of the root handler.
type Options struct {
	Version string
	// SPA is the built frontend with index.html at its root.
	SPA fs.FS
	// Log is the application log.
	Log *slog.Logger
	// Auth provides login, sessions and the session middleware.
	Auth *auth.Service
	// Modules register their API routes; all of them require a session.
	Modules []Module
	// Events serves GET /api/events (server-sent events, session
	// required); may be nil.
	Events http.Handler
}

// Module is a function of hamstor (pools, later datasets, drives, ...)
// with its own API routes under /api/.
type Module interface {
	// Routes registers the module's handlers. The mux is behind the
	// session middleware (and CSRF check for state-changing requests).
	Routes(mux *http.ServeMux)
}

// New returns the root handler.
//
// Open routes: GET /api/health, POST /api/auth/login and the SPA (static
// files). Everything else under /api/ requires a valid session; state-
// changing requests additionally need the CSRF header. All responses carry
// the security headers.
func New(o Options) http.Handler {
	protected := http.NewServeMux()
	protected.HandleFunc("POST /api/auth/logout", o.Auth.HandleLogout)
	protected.HandleFunc("GET /api/auth/me", o.Auth.HandleMe)
	for _, m := range o.Modules {
		m.Routes(protected)
	}
	if o.Events != nil {
		protected.Handle("GET /api/events", o.Events)
	}
	// Unknown API paths get a JSON 404 (only after authentication, so
	// the existence of routes is not revealed).
	protected.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			httpjson.Error(w, http.StatusMethodNotAllowed, httpjson.CodeMethodNotAllowed)
			return
		}
		httpjson.Write(w, http.StatusOK, HealthResponse{Status: StatusOK, Version: o.Version})
	})
	mux.HandleFunc("POST /api/auth/login", o.Auth.HandleLogin)
	mux.Handle("/api/", o.Auth.RequireSession(protected))
	mux.Handle("/", spaHandler(o.SPA, o.Log))
	return securityHeaders(mux)
}

// spaHandler serves files from fsys. Paths that do not name an existing file
// get index.html, so that client-side routes work on reload.
func spaHandler(fsys fs.FS, log *slog.Logger) http.Handler {
	files := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if info, err := fs.Stat(fsys, name); err == nil && !info.IsDir() {
				files.ServeHTTP(w, r)
				return
			}
		}
		serveIndex(w, r, fsys, log)
	})
}

func serveIndex(w http.ResponseWriter, r *http.Request, fsys fs.FS, log *slog.Logger) {
	data, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Error("read index.html", "error", err)
		}
		http.Error(w, "frontend not available", http.StatusServiceUnavailable)
		return
	}
	// index.html references hashed asset names, so it must not be cached.
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(data))
}
