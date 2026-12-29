// Package executor runs SQL against target connections and streams results.
package executor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fredrik/quintus/internal/db"
	"github.com/fredrik/quintus/internal/identity"
	"github.com/fredrik/quintus/internal/mask"
	"github.com/fredrik/quintus/internal/param"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

type Executor struct {
	db *db.DB
}

func New(database *db.DB) *Executor {
	return &Executor{db: database}
}

// Column describes a result-set column.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Result holds a completed preview execution.
type Result struct {
	RunID         uuid.UUID       `json:"run_id"`
	Columns       []Column        `json:"columns"`
	Rows          [][]any         `json:"rows"`
	Truncated     bool            `json:"truncated"`
	RowCount      int             `json:"row_count"`
	MaskedColumns json.RawMessage `json:"masked_columns,omitempty"`
}

// Request describes what to execute.
type Request struct {
	ConnectionID uuid.UUID
	QueryID      *uuid.UUID
	SQL          string
	ParamDefs    []param.Definition // from saved query
	ParamValues  map[string]any     // from run request
	RawParams    json.RawMessage    // stored in runs table as-is
	ExportFormat *string
	ColumnMasks  json.RawMessage
	RowMask      json.RawMessage
	MaxRows      int
	Identity     *identity.Identity
	ClientIP     *string
	UserAgent    *string
	DecryptDSN   func([]byte) (string, error)
}

func (e *Executor) Run(ctx context.Context, req Request) (*Result, error) {
	startedAt := time.Now()

	// Invalid rules stop the query, but the attempt is still logged below.
	policy, execErr := mask.NewPolicy(req.ColumnMasks, req.RowMask, req.Identity.Groups)
	maskedColumns := policy.AuditJSON()

	// Insert run row before touching the target DB.
	run, err := e.db.InsertRun(ctx, db.InsertRunParams{
		UserSub:         req.Identity.Sub,
		UserEmail:       req.Identity.Email,
		UserGroups:      strings.Join(req.Identity.Groups, ","),
		UserRole:        req.Identity.Role,
		ConnectionID:    req.ConnectionID,
		QueryID:         req.QueryID,
		SQL:             req.SQL,
		Parameters:      req.RawParams,
		ExportFormat:    req.ExportFormat,
		MaskedColumns:   maskedColumns,
		RevealedColumns: policy.RevealedJSON(),
		RowMask:         policy.RowMaskOutcome(),
		StartedAt:       startedAt,
		ClientIP:        req.ClientIP,
		UserAgent:       req.UserAgent,
	})
	if err != nil {
		return nil, fmt.Errorf("insert run: %w", err)
	}

	var result *Result
	if execErr == nil {
		result, execErr = e.execute(ctx, req, policy)
	}

	// Update run row with outcome.
	finishedAt := time.Now()
	fp := db.FinishRunParams{
		ID:         run.ID,
		FinishedAt: finishedAt,
		DurationMs: int(finishedAt.Sub(startedAt).Milliseconds()),
		Status:     "success",
	}
	if execErr != nil {
		log.Printf("run %s failed: %v", run.ID, execErr)
		fp.Status = "error"
		msg := execErr.Error()
		fp.ErrorMessage = &msg
	} else {
		fp.RowCount = result.RowCount
	}
	_ = e.db.FinishRun(ctx, fp)

	if execErr != nil {
		return nil, execErr
	}
	result.RunID = run.ID
	result.MaskedColumns = maskedColumns
	return result, nil
}

func (e *Executor) execute(ctx context.Context, req Request, policy *mask.Policy) (*Result, error) {
	pool, target, err := e.db.TargetPool(ctx, req.ConnectionID, req.DecryptDSN)
	if err != nil {
		return nil, fmt.Errorf("get target pool: %w", err)
	}
	query, args, err := param.Bind(req.SQL, req.ParamDefs, req.ParamValues)
	if err != nil {
		return nil, fmt.Errorf("bind parameters: %w", err)
	}
	return runMasked(ctx, pool, query, args, policy, limits{
		readOnly:  target.ReadOnly,
		timeoutMs: target.StatementTimeoutMs,
		maxRows:   req.MaxRows,
	})
}

const defaultTimeoutMs = 30000

// limits are the restrictions set on the target connection and the app.
type limits struct {
	readOnly  bool
	timeoutMs int
	maxRows   int
}

// runMasked runs the query and masks the result. While masking is active the
// output columns are resolved first, so a query that cannot be masked safely
// is never executed.
func runMasked(ctx context.Context, pool *sql.DB, query string, args []any, policy *mask.Policy, lim limits) (*Result, error) {
	// One connection, so the columns are resolved with the same search_path
	// and temporary tables as the query itself.
	conn, err := pool.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer conn.Close()

	var plan *mask.Plan
	if policy.Active() {
		cols, err := outputColumns(ctx, conn, query)
		if err != nil {
			return nil, err
		}
		if plan, err = policy.Plan(cols); err != nil {
			return nil, err
		}
	}

	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: lim.readOnly})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	// This also locks the transaction mode: Postgres refuses to switch to
	// read-write once a transaction has run a query.
	timeoutMs := lim.timeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultTimeoutMs
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_catalog.set_config('statement_timeout', $1, true)", strconv.Itoa(timeoutMs)); err != nil {
		return nil, fmt.Errorf("set timeout: %w", err)
	}

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, queryError(err, policy)
	}
	defer rows.Close()

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		return nil, fmt.Errorf("column types: %w", err)
	}
	if plan == nil {
		cols := make([]mask.OutputColumn, len(colTypes))
		for i, ct := range colTypes {
			cols[i].Name = ct.Name()
		}
		if plan, err = policy.Plan(cols); err != nil {
			return nil, err
		}
	}

	columns := make([]Column, 0, len(colTypes))
	for _, i := range plan.Columns() {
		columns = append(columns, Column{Name: colTypes[i].Name(), Type: colTypes[i].DatabaseTypeName()})
	}

	maxRows := lim.maxRows
	if maxRows == 0 {
		maxRows = 10000
	}

	var resultRows [][]any
	truncated := false
	for rows.Next() {
		if len(resultRows) >= maxRows {
			truncated = true
			break
		}
		vals := make([]any, len(colTypes))
		ptrs := make([]any, len(colTypes))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, queryError(err, policy)
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		resultRows = append(resultRows, plan.Apply(vals))
	}
	if err := rows.Err(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("cancelled")
		}
		return nil, queryError(err, policy)
	}
	rows.Close()
	if err := tx.Commit(); err != nil {
		return nil, queryError(err, policy)
	}

	return &Result{
		Columns:   columns,
		Rows:      resultRows,
		Truncated: truncated,
		RowCount:  len(resultRows),
	}, nil
}

// queryError hides the database's message while masking is active, because
// errors can quote the value they failed on ('invalid input syntax for type
// integer: "19850312-0131"').
func queryError(err error, policy *mask.Policy) error {
	code := "unknown"
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		code = pgErr.Code
	}
	switch code {
	case "25006":
		return errors.New("the connection is read-only, so the query cannot change anything")
	case "57014":
		return errors.New("the query was stopped, most likely by the connection's time limit")
	}
	if !policy.Active() {
		return fmt.Errorf("query: %w", err)
	}
	return fmt.Errorf("query failed (SQLSTATE %s); the details are hidden because masking is active", code)
}

// ClientIP extracts the real IP from the request, preferring X-Real-IP.
func ClientIP(r *http.Request) *string {
	ip := r.Header.Get("X-Real-Ip")
	if ip == "" {
		ip = r.RemoteAddr
	}
	if ip == "" {
		return nil
	}
	return &ip
}

// StrPtr is a convenience helper.
func StrPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// UUIDPtr wraps a UUID pointer check.
func UUIDPtr(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}
