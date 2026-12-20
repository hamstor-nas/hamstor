// SPDX-License-Identifier: AGPL-3.0-only

// Package httpjson writes JSON responses for the API.
package httpjson

import (
	"encoding/json"
	"net/http"
)

// Write sends v as JSON with the given status. API responses are never
// cached.
func Write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ErrorBody is the body of every API error. Code is a stable machine-readable
// identifier that the frontend translates; it never contains details that
// could leak information (e.g. whether a user exists).
type ErrorBody struct {
	Error string `json:"error"`
}

// Error sends an ErrorBody with the given status and code.
func Error(w http.ResponseWriter, status int, code string) {
	Write(w, status, ErrorBody{Error: code})
}

// Error codes shared by several handlers.
const (
	CodeNotFound         = "not_found"
	CodeMethodNotAllowed = "method_not_allowed"
	CodeBadRequest       = "bad_request"
	CodeUnauthorized     = "unauthorized"
	CodeForbidden        = "forbidden"
)
