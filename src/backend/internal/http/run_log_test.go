package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/fredrik/quintus/internal/config"
	"github.com/fredrik/quintus/internal/db"
	"github.com/google/uuid"
)

// Needs a disposable Postgres database, see internal/executor.
func TestRunLog(t *testing.T) {
	dsn := os.Getenv("QUINTUS_TEST_DSN")
	if dsn == "" {
		t.Skip("QUINTUS_TEST_DSN is not set")
	}
	database, err := db.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	router := NewRouter(&config.Config{
		ProxySharedSecret: "s", HeaderSub: "Sub", HeaderEmail: "Email", HeaderGroups: "Groups", GroupSeparator: ",",
		RoleMapping: map[string]string{"admins": "admin", "editors": "editor", "viewers": "viewer"},
		AdhocGroups: []string{"admins"}, DSNEncryptionKey: strings.Repeat("ab", 32),
	}, NewDeps(&config.Config{AdhocGroups: []string{"admins"}, DSNEncryptionKey: strings.Repeat("ab", 32)}, database))

	call := func(user, groups, method, path, body string, out any) int {
		t.Helper()
		r := httptest.NewRequest(method, "/api"+path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.1"
		r.Header.Set("X-Auth-Proxy-Secret", "s")
		r.Header.Set("Sub", user)
		r.Header.Set("Email", user+"@example.com")
		r.Header.Set("Groups", groups)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
			}
		}
		return w.Code
	}

	tag := uuid.NewString()[:8]
	anna, carin := "anna-"+tag, "carin-"+tag
	var conn, query struct{ ID string }
	call(anna, "admins", "POST", "/connections/", fmt.Sprintf(`{"name":"c","driver":"postgres","dsn":%q,"read_only":true}`, dsn), &conn)
	call(anna, "admins", "POST", "/queries", fmt.Sprintf(`{"name":"q","connection_id":%q,
		"sql":"SELECT 'x' AS personnummer","column_masks":[{"column":"personnummer","visible_to_groups":["pii"],"mask":"redacted"}]}`, conn.ID), &query)

	saved := fmt.Sprintf(`{"connection_id":%q,"query_id":%q}`, conn.ID, query.ID)
	for _, run := range [][3]string{
		{carin, "viewers", saved},   // masked
		{anna, "admins,pii", saved}, // shown in clear
		{anna, "admins", fmt.Sprintf(`{"connection_id":%q,"sql":"SELECT 1"}`, conn.ID)}, // ad-hoc
	} {
		if code := call(run[0], run[1], "POST", "/runs", run[2], nil); code != http.StatusOK {
			t.Fatalf("run failed: %d", code)
		}
	}

	type page struct {
		Runs []runResponse
		More bool
	}
	list := func(user, groups, path string) []runResponse {
		t.Helper()
		var p page
		if code := call(user, groups, "GET", path, "", &p); code != http.StatusOK {
			t.Fatalf("%s: %d", path, code)
		}
		return p.Runs
	}

	own := list(carin, "viewers", "/runs?email="+anna)
	if len(own) != 0 {
		t.Fatalf("viewer sees other people's runs: %+v", own)
	}
	own = list(carin, "viewers", "/runs")
	if len(own) != 1 || string(own[0].RevealedColumns) != "[]" || !strings.Contains(string(own[0].MaskedColumns), "personnummer") {
		t.Fatalf("viewer's own runs: %+v", own)
	}

	all := list(anna, "admins", "/audit/runs?email="+strings.ToUpper(tag))
	if len(all) != 3 || all[0].QueryID != nil || *all[1].QueryName != "q" || string(all[1].RevealedColumns) != `["personnummer"]` {
		t.Fatalf("audit: %+v", all)
	}
	if got := list(anna, "admins", "/audit/runs?protected=true&email="+tag); len(got) != 2 {
		t.Fatalf("protected: want the clear and the ad-hoc run, got %+v", got)
	}
	if got := list(anna, "admins", "/audit/runs?email="+tag+"&before="+all[0].ID.String()); len(got) != 2 {
		t.Fatalf("paging: got %d runs", len(got))
	}
	if got := list(anna, "admins", "/audit/runs?email="+tag+"&to=2020-01-01T00:00:00Z"); len(got) != 0 {
		t.Fatalf("dates: got %d runs", len(got))
	}

	for _, tc := range []struct {
		user, groups, path string
		want               int
	}{
		{carin, "viewers", "/audit/runs", http.StatusForbidden},
		{carin, "editors", "/audit/runs", http.StatusForbidden},
		{carin, "viewers", "/runs/" + all[1].ID.String(), http.StatusNotFound},
		{carin, "viewers", "/runs/" + own[0].ID.String(), http.StatusOK},
		{anna, "admins", "/runs/" + own[0].ID.String(), http.StatusOK},
		{anna, "admins", "/audit/runs?from=yesterday", http.StatusBadRequest},
	} {
		if got := call(tc.user, tc.groups, "GET", tc.path, "", nil); got != tc.want {
			t.Errorf("%s as %s: got %d, want %d", tc.path, tc.groups, got, tc.want)
		}
	}
}
