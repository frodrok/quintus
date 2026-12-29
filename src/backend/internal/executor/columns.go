package executor

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/fredrik/quintus/internal/mask"
	"github.com/jackc/pgx/v5/stdlib"
)

// outputColumns asks Postgres which table column each output column is read
// from, without running the query. Postgres follows aliases, subqueries and
// CTEs. Computed values have no source, and neither do view columns here,
// since a view can rename or compute what it shows.
func outputColumns(ctx context.Context, conn *sql.Conn, query string) ([]mask.OutputColumn, error) {
	var cols []mask.OutputColumn
	err := conn.Raw(func(driverConn any) error {
		c, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("unsupported driver %T", driverConn)
		}
		pg := c.Conn()

		desc, err := pg.Prepare(ctx, "", query)
		if err != nil {
			return err
		}
		cols = make([]mask.OutputColumn, len(desc.Fields))
		tables := make([]uint32, len(desc.Fields))
		numbers := make([]int16, len(desc.Fields))
		for i, f := range desc.Fields {
			cols[i].Name = f.Name
			tables[i] = f.TableOID
			numbers[i] = int16(f.TableAttributeNumber)
		}

		rows, err := pg.Query(ctx, `
			SELECT f.i, a.attname::text
			FROM unnest($1::oid[], $2::int2[]) WITH ORDINALITY AS f(tbl, num, i)
			JOIN pg_catalog.pg_class c ON c.oid = f.tbl AND c.relkind IN ('r', 'p', 'f')
			JOIN pg_catalog.pg_attribute a ON a.attrelid = f.tbl AND a.attnum = f.num
			WHERE f.num > 0`, tables, numbers)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var i int64
			var name string
			if err := rows.Scan(&i, &name); err != nil {
				return err
			}
			cols[i-1].Source = name
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("resolve output columns: %w", err)
	}
	return cols, nil
}
