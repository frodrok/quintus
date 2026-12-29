package executor

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/fredrik/quintus/internal/mask"
)

func runLimited(t *testing.T, db *sql.DB, query string, lim limits) error {
	t.Helper()
	p, err := mask.NewPolicy(nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = runMasked(context.Background(), db, query, nil, p, lim)
	return err
}

func cities(t *testing.T, db *sql.DB) (n int) {
	t.Helper()
	if err := db.QueryRow("SELECT count(*) FROM quintus_test.people WHERE city = 'changed'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReadOnlyConnectionCannotWrite(t *testing.T) {
	db := testDB(t)
	db.SetMaxOpenConns(1) // every query shares one session
	if _, err := db.Exec(`CREATE FUNCTION quintus_test.sneaky() RETURNS int LANGUAGE sql AS
		$$ UPDATE quintus_test.people SET city = 'changed' RETURNING 1 $$`); err != nil {
		t.Fatal(err)
	}
	const update = "UPDATE quintus_test.people SET city = 'changed'"
	for _, q := range []string{
		update,
		"WITH u AS (" + update + " RETURNING id) SELECT id FROM u",
		"SELECT quintus_test.sneaky()",
		"CREATE TABLE quintus_test.t (i int)",
		"SET TRANSACTION READ WRITE",
		"SELECT set_config('transaction_read_only', 'off', true), quintus_test.sneaky()",
	} {
		if err := runLimited(t, db, q, limits{readOnly: true}); err == nil {
			t.Errorf("allowed: %s", q)
		}
	}
	// Session settings left behind by one query must not affect the next.
	_ = runLimited(t, db, "SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE", limits{readOnly: true})
	_ = runLimited(t, db, "COMMIT", limits{readOnly: true})
	if err := runLimited(t, db, update, limits{readOnly: true}); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("want read-only error, got %v", err)
	}
	if n := cities(t, db); n != 0 {
		t.Fatalf("%d rows changed", n)
	}
}

func TestWritableConnectionCommits(t *testing.T) {
	db := testDB(t)
	if err := runLimited(t, db, "UPDATE quintus_test.people SET city = 'changed'", limits{}); err != nil {
		t.Fatal(err)
	}
	if n := cities(t, db); n != 2 {
		t.Fatalf("want 2 changed rows, got %d", n)
	}
}

func TestTimeout(t *testing.T) {
	db := testDB(t)
	start := time.Now()
	err := runLimited(t, db, "SELECT pg_sleep(5)", limits{readOnly: true, timeoutMs: 100})
	if err == nil || !strings.Contains(err.Error(), "time limit") || time.Since(start) > 3*time.Second {
		t.Fatalf("got %v after %s", err, time.Since(start))
	}
}
