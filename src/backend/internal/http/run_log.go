package http

import (
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/fredrik/quintus/internal/db"
	"github.com/fredrik/quintus/internal/identity"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const runPageSize = 50

type runResponse struct {
	ID              uuid.UUID       `json:"id"`
	UserEmail       string          `json:"user_email"`
	UserRole        string          `json:"user_role"`
	UserGroups      string          `json:"user_groups"`
	ConnectionName  string          `json:"connection_name"`
	QueryID         *uuid.UUID      `json:"query_id"`
	QueryName       *string         `json:"query_name"`
	SQL             string          `json:"sql"`
	Parameters      json.RawMessage `json:"parameters"`
	MaskedColumns   json.RawMessage `json:"masked_columns"`
	RevealedColumns json.RawMessage `json:"revealed_columns"` // null when not recorded
	RowMask         *string         `json:"row_mask"`
	StartedAt       time.Time       `json:"started_at"`
	DurationMs      *int            `json:"duration_ms"`
	RowCount        *int            `json:"row_count"`
	Status          string          `json:"status"`
	ErrorMessage    *string         `json:"error_message"`
	ClientIP        *string         `json:"client_ip"`
}

func toRunResponse(e *db.RunLogEntry) runResponse {
	return runResponse{
		ID:              e.ID,
		UserEmail:       e.UserEmail,
		UserRole:        e.UserRole,
		UserGroups:      e.UserGroups,
		ConnectionName:  e.ConnectionName,
		QueryID:         e.QueryID,
		QueryName:       e.QueryName,
		SQL:             e.SQL,
		Parameters:      e.Parameters,
		MaskedColumns:   e.MaskedColumns,
		RevealedColumns: e.RevealedColumns,
		RowMask:         e.RowMask,
		StartedAt:       e.StartedAt,
		DurationMs:      e.DurationMs,
		RowCount:        e.RowCount,
		Status:          e.Status,
		ErrorMessage:    e.ErrorMessage,
		ClientIP:        e.ClientIP,
	}
}

// ListOwnRuns returns the caller's own runs.
func (d *Deps) ListOwnRuns(w http.ResponseWriter, r *http.Request) {
	d.listRuns(w, r, &identity.FromContext(r.Context()).Sub)
}

// ListAuditRuns returns everyone's runs. The route requires the admin role.
func (d *Deps) ListAuditRuns(w http.ResponseWriter, r *http.Request) {
	d.listRuns(w, r, nil)
}

func (d *Deps) listRuns(w http.ResponseWriter, r *http.Request, userSub *string) {
	f, err := parseRunFilter(r.URL.Query())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid filter"})
		return
	}
	f.UserSub = userSub
	f.Limit = runPageSize + 1 // one extra shows whether there are more

	entries, err := d.DB.ListRuns(r.Context(), f)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	more := len(entries) > runPageSize
	if more {
		entries = entries[:runPageSize]
	}
	runs := make([]runResponse, len(entries))
	for i, e := range entries {
		runs[i] = toRunResponse(e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "more": more})
}

func parseRunFilter(q url.Values) (db.RunFilter, error) {
	f := db.RunFilter{Email: q.Get("email"), Protected: q.Get("protected") == "true"}
	for name, dst := range map[string]**time.Time{"from": &f.From, "to": &f.To} {
		if v := q.Get(name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, err
			}
			*dst = &t
		}
	}
	if v := q.Get("before"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return f, err
		}
		f.Before = &id
	}
	return f, nil
}

// GetRun returns one run. Only its owner and admins can see it.
func (d *Deps) GetRun(w http.ResponseWriter, r *http.Request) {
	runID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	f := db.RunFilter{ID: &runID, Limit: 1}
	if caller := identity.FromContext(r.Context()); caller.Role != "admin" {
		f.UserSub = &caller.Sub
	}
	entries, err := d.DB.ListRuns(r.Context(), f)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if len(entries) == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	writeJSON(w, http.StatusOK, toRunResponse(entries[0]))
}
