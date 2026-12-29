package executor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/fredrik/quintus/internal/mask"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const secret = "19850312-0131"

// Needs a disposable Postgres database:
// QUINTUS_TEST_DSN=postgres://... go test ./internal/executor
func testDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("QUINTUS_TEST_DSN")
	if dsn == "" {
		t.Skip("QUINTUS_TEST_DSN is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`
		DROP SCHEMA IF EXISTS quintus_test CASCADE;
		CREATE SCHEMA quintus_test;
		CREATE TABLE quintus_test.people (id int, city text, personnummer text, hide bool);
		INSERT INTO quintus_test.people VALUES (1, 'Lund', '` + secret + `', false), (2, 'Kiruna', '` + secret + `', true);
		CREATE VIEW quintus_test.people_view AS SELECT id, personnummer AS code FROM quintus_test.people;`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(`DROP SCHEMA quintus_test CASCADE`) })
	return db
}

func run(t *testing.T, db *sql.DB, query, columns, row string, args ...any) (*Result, error) {
	t.Helper()
	p, err := mask.NewPolicy(json.RawMessage(columns), json.RawMessage(row), []string{"viewers"})
	if err != nil {
		t.Fatal(err)
	}
	return runMasked(context.Background(), db, query, args, p, limits{})
}

const rules = `[{"column":"personnummer","visible_to_groups":["pii"],"mask":"redacted"}]`

func TestProtectedColumnNeverLeaks(t *testing.T) {
	db := testDB(t)
	const p = "quintus_test.people"
	for _, tc := range []struct {
		query string
		stop  bool
	}{
		{"SELECT personnummer FROM " + p, false},
		{"SELECT * FROM " + p, false},
		{"SELECT personnummer AS x FROM " + p, false},
		{`SELECT personnummer AS "City" FROM ` + p, false},
		{"SELECT x FROM (SELECT personnummer AS x FROM " + p + ") s", false},
		{"WITH c AS (SELECT personnummer AS x FROM " + p + ") SELECT x FROM c", false},
		{"SELECT b.x FROM " + p + " a JOIN (SELECT id, personnummer x FROM " + p + ") b USING (id)", false},
		{"SELECT upper(personnummer) AS x FROM " + p, true},
		{"SELECT personnummer || '' AS x FROM " + p, true},
		{"SELECT (SELECT personnummer FROM " + p + " LIMIT 1) AS x", true},
		{"SELECT string_agg(personnummer, ',') AS x FROM " + p, true},
		{"SELECT row_to_json(q) AS x FROM " + p + " q", true},
		{"SELECT q FROM " + p + " q", true},
		{"SELECT city AS x FROM " + p + " UNION SELECT personnummer FROM " + p, true},
		{"SELECT x FROM (SELECT city AS x FROM " + p + " UNION ALL SELECT personnummer FROM " + p + ") s", true},
		{"SELECT code FROM quintus_test.people_view", true},
		{"WITH RECURSIVE r AS (SELECT city AS x, 1 AS n FROM " + p + " UNION ALL SELECT personnummer, 2 FROM " + p + ", r WHERE n < 2) SELECT x FROM r", true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			res, err := run(t, db, tc.query, rules, `null`)
			if tc.stop {
				if !errors.Is(err, mask.ErrPolicy) {
					t.Fatalf("want ErrPolicy, got result %v, error %v", res, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			out := fmt.Sprint(res.Rows)
			if strings.Contains(out, secret) || !strings.Contains(out, "***REDACTED***") {
				t.Fatalf("leaked: %s", out)
			}
		})
	}
}

func TestStoppedQueryIsNotExecuted(t *testing.T) {
	db := testDB(t)
	_, err := run(t, db, "UPDATE quintus_test.people SET city = 'changed' RETURNING upper(personnummer) AS x", rules, `null`)
	if !errors.Is(err, mask.ErrPolicy) {
		t.Fatalf("want ErrPolicy, got %v", err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM quintus_test.people WHERE city = 'changed'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("query ran: %d rows changed, error %v", n, err)
	}
}

func TestDatabaseErrorsDoNotQuoteValues(t *testing.T) {
	db := testDB(t)
	for _, q := range []string{
		"SELECT city FROM quintus_test.people WHERE personnummer::int > 0",
		"SELECT city FROM quintus_test.people WHERE personnummer::regclass IS NOT NULL",
	} {
		_, err := run(t, db, q, rules, `null`)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("got %v", err)
		}
	}
}

func TestRowMaskAgainstPostgres(t *testing.T) {
	db := testDB(t)
	row := `{"condition_column":"hide","visible_to_groups":["pii"]}`
	res, err := run(t, db, "SELECT city, hide FROM quintus_test.people WHERE id > $1 ORDER BY id", `[]`, row, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(res.Columns, res.Rows); got != "[{city TEXT}] [[Lund] [***REDACTED***]]" {
		t.Fatalf("got %s", got)
	}
	if _, err := run(t, db, "SELECT city FROM quintus_test.people", `[]`, row); !errors.Is(err, mask.ErrPolicy) {
		t.Fatalf("missing condition: want ErrPolicy, got %v", err)
	}
}
