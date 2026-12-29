package http

import (
	"testing"

	"github.com/fredrik/quintus/internal/db"
	"github.com/fredrik/quintus/internal/identity"
	"github.com/google/uuid"
)

func TestMayRun(t *testing.T) {
	conn := uuid.New()
	q := &db.Query{SQL: "SELECT 1", ConnectionID: conn}
	viewer := &identity.Identity{Role: "viewer"}
	adhoc := &identity.Identity{Role: "viewer", Groups: []string{"adhoc"}}
	editor := &identity.Identity{Role: "editor"}

	for name, tc := range map[string]struct {
		id   *identity.Identity
		sql  string
		conn uuid.UUID
		want bool
	}{
		"viewer, saved query":      {viewer, "SELECT 1", conn, true},
		"viewer, other SQL":        {viewer, "SELECT 2", conn, false},
		"viewer, other connection": {viewer, "SELECT 1", uuid.New(), false},
		"ad-hoc user, other SQL":   {adhoc, "SELECT 2", conn, true},
		"editor, other SQL":        {editor, "SELECT 2", conn, true},
	} {
		if got := mayRun(tc.id, []string{"adhoc"}, q, tc.sql, tc.conn); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}
