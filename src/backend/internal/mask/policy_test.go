package mask_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/fredrik/quintus/internal/mask"
)

const pnrRule = `[{"column":"personnummer","visible_to_groups":["pii"],"mask":"redacted"}]`

func policy(t *testing.T, columns, row string, groups ...string) *mask.Policy {
	t.Helper()
	p, err := mask.NewPolicy(json.RawMessage(columns), json.RawMessage(row), groups)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInvalidRulesStopTheQuery(t *testing.T) {
	for name, tc := range map[string]struct{ columns, row string }{
		"broken json":        {`[{`, `null`},
		"object, not list":   {`{}`, `null`},
		"no column":          {`[{"column":"","mask":"redacted"}]`, `null`},
		"misspelled key":     {`[{"colum":"email","mask":"redacted"}]`, `null`},
		"unknown mask":       {`[{"column":"email","mask":"redact"}]`, `null`},
		"broken row mask":    {`[]`, `"x"`},
		"row mask, no field": {`[]`, `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := mask.NewPolicy(json.RawMessage(tc.columns), json.RawMessage(tc.row), []string{"pii"})
			if !errors.Is(err, mask.ErrPolicy) {
				t.Fatalf("want ErrPolicy, got %v", err)
			}
		})
	}
}

func TestPlanFollowsTheSourceColumn(t *testing.T) {
	pl, err := policy(t, pnrRule, `null`).Plan([]mask.OutputColumn{
		{Name: "x", Source: "personnummer"},
		{Name: "city", Source: "city"},
		{Name: "Personnummer", Source: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := pl.Apply([]any{"19850312-0131", "Lund", "19850312-0131"})
	if want := []any{"***REDACTED***", "Lund", "***REDACTED***"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestComputedColumnMustBeDeclared(t *testing.T) {
	cols := []mask.OutputColumn{{Name: "n"}}
	if _, err := policy(t, pnrRule, `null`).Plan(cols); !errors.Is(err, mask.ErrPolicy) {
		t.Fatalf("want ErrPolicy, got %v", err)
	}
	if _, err := policy(t, pnrRule, `null`, "pii").Plan(cols); err != nil {
		t.Fatalf("approved user was stopped: %v", err)
	}
	declared := `[{"column":"personnummer","mask":"redacted"},{"column":"n","mask":"none"}]`
	if _, err := policy(t, declared, `null`).Plan(cols); err != nil {
		t.Fatalf("declared column was stopped: %v", err)
	}
	// "none" must not uncover a protected column.
	pl, err := policy(t, declared, `null`).Plan([]mask.OutputColumn{{Name: "n", Source: "personnummer"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := pl.Apply([]any{"secret"})[0]; got != "***REDACTED***" {
		t.Fatalf("got %v", got)
	}
}

func TestStrictestRuleWins(t *testing.T) {
	rules := `[{"column":"email","mask":"redacted"},{"column":"email","mask":"partial"}]`
	pl, err := policy(t, rules, `null`).Plan([]mask.OutputColumn{{Name: "email", Source: "email"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := pl.Apply([]any{"a@b.se"})[0]; got != "***REDACTED***" {
		t.Fatalf("got %v", got)
	}
}

func TestRowMask(t *testing.T) {
	const row = `{"condition_column":"hide","visible_to_groups":["pii"]}`
	cols := []mask.OutputColumn{{Name: "city"}, {Name: "hide"}}
	pl, err := policy(t, `[]`, row).Plan(cols)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		condition any
		want      string
	}{
		{false, "Lund"}, {int64(0), "Lund"},
		{true, "***REDACTED***"}, {int64(1), "***REDACTED***"},
		{nil, "***REDACTED***"}, {"f", "***REDACTED***"},
	} {
		got := pl.Apply([]any{"Lund", tc.condition})
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("condition %v: got %v, want [%s]", tc.condition, got, tc.want)
		}
	}

	for name, bad := range map[string][]mask.OutputColumn{
		"missing":   {{Name: "city"}},
		"duplicate": {{Name: "hide"}, {Name: "city"}, {Name: "hide"}},
	} {
		if _, err := policy(t, `[]`, row).Plan(bad); !errors.Is(err, mask.ErrPolicy) {
			t.Errorf("%s: want ErrPolicy, got %v", name, err)
		}
		if _, err := policy(t, `[]`, row, "pii").Plan(bad); err != nil {
			t.Errorf("%s: approved user was stopped: %v", name, err)
		}
	}
}

func TestDisclosureForTheLog(t *testing.T) {
	const rules = `[{"column":"Personnummer","visible_to_groups":["pii"],"mask":"redacted"},
		{"column":"email","visible_to_groups":["pii","support"],"mask":"redacted"},
		{"column":"email","visible_to_groups":["pii"],"mask":"partial"},
		{"column":"n","mask":"none"}]`
	const row = `{"condition_column":"hide","visible_to_groups":["pii"]}`
	for group, want := range map[string][2]string{
		"pii":     {`["personnummer","email"]`, "bypassed"},
		"support": {`[]`, "applied"}, // email is still partly masked
		"other":   {`[]`, "applied"},
	} {
		p := policy(t, rules, row, group)
		if got := string(p.RevealedJSON()); got != want[0] || *p.RowMaskOutcome() != want[1] {
			t.Errorf("%s: got %s, %s", group, got, *p.RowMaskOutcome())
		}
	}
	if policy(t, `[]`, `null`).RowMaskOutcome() != nil {
		t.Error("query without a row mask has an outcome")
	}
}
