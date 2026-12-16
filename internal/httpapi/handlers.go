// Package httpapi exposes the in-memory log store over HTTP.
package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/joet18/signalcasket/internal/store"
)

const maxQueryLimit = 10_000

// NewHandler builds the HTTP routes for querying logs and checking status.
func NewHandler(logs *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		limit, ok := parseLimit(w, r)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(logs.RecentRecords(limit))
	})
	mux.HandleFunc("GET /logs", func(w http.ResponseWriter, r *http.Request) {
		limit, ok := parseLimit(w, r)
		if !ok {
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(logs.Recent(limit))
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Signalcasket is running"))
	})
	return mux
}

func parseLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit < 0 || limit > maxQueryLimit {
			http.Error(w, "limit must be an integer from 0 to 10000", http.StatusBadRequest)
			return 0, false
		}
		return limit, true
	}
	return 0, true
}
