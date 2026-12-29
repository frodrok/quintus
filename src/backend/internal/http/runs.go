package http

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/fredrik/quintus/internal/db"
	"github.com/fredrik/quintus/internal/executor"
	"github.com/fredrik/quintus/internal/identity"
	"github.com/fredrik/quintus/internal/mask"
	"github.com/fredrik/quintus/internal/param"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type createRunRequest struct {
	ConnectionID  uuid.UUID          `json:"connection_id"`
	QueryID       *uuid.UUID         `json:"query_id"`
	SQL           string             `json:"sql"`
	Parameters    map[string]any     `json:"parameters"`
	ParameterDefs []param.Definition `json:"parameter_defs"`
	ExportFormat  *string            `json:"export_format"`
}

func (d *Deps) decryptDSN() func([]byte) (string, error) {
	return func(encrypted []byte) (string, error) {
		key, err := d.cryptoKey()
		if err != nil {
			return "", err
		}
		plain, err := d.cryptoDecrypt(key, encrypted)
		if err != nil {
			return "", err
		}
		return string(plain), nil
	}
}

func (d *Deps) CreateRun(w http.ResponseWriter, r *http.Request) {
	var req createRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if req.ConnectionID == uuid.Nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "connection_id is required"})
		return
	}
	if req.SQL == "" && req.QueryID == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sql or query_id is required"})
		return
	}

	id := identity.FromContext(r.Context())
	sql := req.SQL
	connectionID := req.ConnectionID
	var paramDefs []param.Definition
	var columnMasks, rowMask json.RawMessage

	if req.QueryID == nil {
		if !id.HasAnyGroup(d.Cfg.AdhocGroups) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "ad-hoc queries not allowed"})
			return
		}
		paramDefs = req.ParameterDefs
	} else {
		q, err := d.DB.GetQuery(r.Context(), *req.QueryID)
		if err != nil || q == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "query not found"})
			return
		}
		if sql == "" {
			sql = q.SQL
		}
		if !mayRun(id, d.Cfg.AdhocGroups, q, sql, connectionID) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "the SQL or connection differs from the saved query"})
			return
		}
		columnMasks = q.ColumnMasks
		rowMask = q.RowMask
		paramDefs, err = param.ParseDefinitions(q.Parameters)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}

	// Serialise raw params for audit log.
	rawParams, _ := json.Marshal(req.Parameters)

	result, err := d.Executor.Run(r.Context(), executor.Request{
		ConnectionID: connectionID,
		QueryID:      req.QueryID,
		SQL:          sql,
		ParamDefs:    paramDefs,
		ParamValues:  req.Parameters,
		RawParams:    rawParams,
		ExportFormat: req.ExportFormat,
		ColumnMasks:  columnMasks,
		RowMask:      rowMask,
		MaxRows:      d.Cfg.MaxUIRows,
		Identity:     id,
		ClientIP:     executor.ClientIP(r),
		UserAgent:    executor.StrPtr(r.UserAgent()),
		DecryptDSN:   d.decryptDSN(),
	})
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, mask.ErrPolicy) {
			status = http.StatusUnprocessableEntity
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// mayRun reports whether the caller may run this SQL as the saved query. The
// saved text is open to everyone. Unsaved edits need the editor role or ad-hoc
// access, otherwise a viewer could run any SQL by adding a query_id.
func mayRun(id *identity.Identity, adhocGroups []string, q *db.Query, sql string, connectionID uuid.UUID) bool {
	if sql == q.SQL && connectionID == q.ConnectionID {
		return true
	}
	return id.Role == "editor" || id.Role == "admin" || id.HasAnyGroup(adhocGroups)
}

func (d *Deps) GetRun(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	run, err := d.DB.GetRun(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if run == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (d *Deps) StreamRun(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "not implemented"})
}
