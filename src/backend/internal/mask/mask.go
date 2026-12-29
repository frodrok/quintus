// Package mask implements column and row masking.
//
// It fails closed: when it cannot tell whether a value is protected, it returns
// an error wrapping ErrPolicy and the query must not return any rows.
package mask

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const redacted = "***REDACTED***"

// ErrPolicy marks masking rules that are invalid or cannot be enforced.
var ErrPolicy = errors.New("masking stopped the query")

func policyError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrPolicy, fmt.Sprintf(format, args...))
}

// strength orders the mask types, so the strictest wins when several rules
// apply to one column. "none" declares a computed column safe to show.
var strength = map[string]int{"none": 0, "partial": 1, "hash": 2, "redacted": 3, "null": 4}

// Rule declares masking for a single column.
type Rule struct {
	Column          string   `json:"column"`
	VisibleToGroups []string `json:"visible_to_groups"`
	Mask            string   `json:"mask"` // redacted | partial | null | hash | none
}

// RowMask declares a row-level mask driven by a boolean condition column.
type RowMask struct {
	ConditionColumn string   `json:"condition_column"`
	VisibleToGroups []string `json:"visible_to_groups"`
}

// ParseRules parses and validates a JSONB column_masks value.
func ParseRules(raw json.RawMessage) ([]Rule, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var rules []Rule
	if err := json.Unmarshal(raw, &rules); err != nil {
		return nil, policyError("column masks are not valid: %v", err)
	}
	for i, r := range rules {
		if strings.TrimSpace(r.Column) == "" {
			return nil, policyError("column mask %d has no column", i+1)
		}
		if _, ok := strength[r.Mask]; !ok {
			return nil, policyError("column mask for %q has unknown type %q", r.Column, r.Mask)
		}
	}
	return rules, nil
}

// ParseRowMask parses and validates a row_mask object. JSON null means no mask.
func ParseRowMask(raw json.RawMessage) (*RowMask, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var rm RowMask
	if err := json.Unmarshal(raw, &rm); err != nil {
		return nil, policyError("row mask is not valid: %v", err)
	}
	if strings.TrimSpace(rm.ConditionColumn) == "" {
		return nil, policyError("row mask has no condition column")
	}
	return &rm, nil
}

// ActiveMasks returns the rules that hide values from a user with the given
// groups: those where the user is in none of visible_to_groups.
func ActiveMasks(rules []Rule, userGroups []string) []Rule {
	var active []Rule
	for _, r := range rules {
		if r.Mask != "none" && !inAny(userGroups, r.VisibleToGroups) {
			active = append(active, r)
		}
	}
	return active
}

func inAny(userGroups, allowed []string) bool {
	for _, a := range allowed {
		for _, g := range userGroups {
			if a == g {
				return true
			}
		}
	}
	return false
}

// Policy is the masking that applies to one user running one query.
type Policy struct {
	rules     []Rule
	revealed  []string
	active    map[string]Rule
	declared  map[string]bool
	condition string
	rowActive bool
}

// NewPolicy parses the rules and works out which apply to the user.
func NewPolicy(columnMasks, rowMask json.RawMessage, userGroups []string) (*Policy, error) {
	rules, err := ParseRules(columnMasks)
	if err != nil {
		return nil, err
	}
	rm, err := ParseRowMask(rowMask)
	if err != nil {
		return nil, err
	}
	p := &Policy{
		rules:    ActiveMasks(rules, userGroups),
		active:   map[string]Rule{},
		declared: map[string]bool{},
	}
	for _, r := range rules {
		if r.Mask == "none" {
			p.declared[key(r.Column)] = true
		}
	}
	for _, r := range p.rules {
		k := key(r.Column)
		if old, ok := p.active[k]; !ok || strength[r.Mask] > strength[old.Mask] {
			p.active[k] = r
		}
	}
	for _, r := range rules {
		k := key(r.Column)
		if _, masked := p.active[k]; !masked && r.Mask != "none" && !slices.Contains(p.revealed, k) {
			p.revealed = append(p.revealed, k)
		}
	}
	if rm != nil {
		p.condition = key(rm.ConditionColumn)
		p.rowActive = !inAny(userGroups, rm.VisibleToGroups)
	}
	return p, nil
}

func key(column string) string { return strings.ToLower(strings.TrimSpace(column)) }

// Active reports whether any value can be hidden from this user.
func (p *Policy) Active() bool { return len(p.active) > 0 || p.rowActive }

// AuditJSON serialises the active column masks for the runs table.
func (p *Policy) AuditJSON() json.RawMessage {
	if p == nil || len(p.rules) == 0 {
		return json.RawMessage("[]")
	}
	b, _ := json.Marshal(p.rules)
	return b
}

// RevealedJSON lists the protected columns this user may see in clear.
func (p *Policy) RevealedJSON() json.RawMessage {
	if p == nil || len(p.revealed) == 0 {
		return json.RawMessage("[]")
	}
	b, _ := json.Marshal(p.revealed)
	return b
}

// RowMaskOutcome is "applied" or "bypassed", or nil without a row mask.
func (p *Policy) RowMaskOutcome() *string {
	if p == nil || p.condition == "" {
		return nil
	}
	outcome := "bypassed"
	if p.rowActive {
		outcome = "applied"
	}
	return &outcome
}

// OutputColumn describes one column of a result set. Source is the table column
// the value is read from, or "" when it is computed or cannot be traced.
type OutputColumn struct {
	Name   string
	Source string
}

// Plan is a Policy resolved against the columns of a specific result set.
type Plan struct {
	keep      []int
	rules     map[int]Rule
	condition int // index of the row mask condition, -1 when inactive
}

// Plan decides what happens to every output column before the query runs.
func (p *Policy) Plan(cols []OutputColumn) (*Plan, error) {
	pl := &Plan{rules: map[int]Rule{}, condition: -1}
	for i, c := range cols {
		name := key(c.Name)
		if p.condition != "" && name == p.condition {
			if p.rowActive && pl.condition >= 0 {
				return nil, policyError("row mask condition column %q appears more than once in the result", c.Name)
			}
			if p.rowActive {
				pl.condition = i
			}
			continue // never shown
		}
		pl.keep = append(pl.keep, i)
		if len(p.active) == 0 {
			continue
		}
		byName, named := p.active[name]
		bySource, sourced := p.active[key(c.Source)]
		switch {
		case named && sourced && strength[bySource.Mask] > strength[byName.Mask]:
			pl.rules[i] = bySource
		case named:
			pl.rules[i] = byName
		case sourced:
			pl.rules[i] = bySource
		case c.Source == "" && !p.declared[name]:
			return nil, policyError(
				"column %q is computed, so its origin cannot be checked. Add a column mask for %q, or use the type \"none\" if it reveals nothing protected",
				c.Name, c.Name)
		}
	}
	if p.rowActive && pl.condition < 0 {
		return nil, policyError("row mask condition column %q is missing from the result", p.condition)
	}
	return pl, nil
}

// Columns returns the indexes of the columns to show, in order.
func (pl *Plan) Columns() []int { return pl.keep }

// Apply masks one row and drops the condition column.
func (pl *Plan) Apply(row []any) []any {
	hide := pl.condition >= 0 && hidesRow(row[pl.condition])
	out := make([]any, len(pl.keep))
	for j, i := range pl.keep {
		if hide {
			out[j] = redacted
		} else if rule, ok := pl.rules[i]; ok {
			out[j] = Apply(rule, row[i])
		} else {
			out[j] = row[i]
		}
	}
	return out
}

// hidesRow treats everything except a clear "false" as a reason to hide the
// row, including NULL and unexpected types.
func hidesRow(condition any) bool {
	switch v := condition.(type) {
	case bool:
		return v
	case int64:
		return v != 0
	default:
		return true
	}
}

// Apply applies the mask function to a value.
func Apply(rule Rule, val any) any {
	if val == nil {
		return nil
	}
	switch rule.Mask {
	case "null":
		return nil
	case "hash":
		sum := sha256.Sum256([]byte(fmt.Sprintf("%v", val)))
		return fmt.Sprintf("%x", sum)
	case "partial":
		return partial(val)
	default:
		return redacted
	}
}

func partial(val any) any {
	s := fmt.Sprintf("%v", val)
	// Email: f***@example.com
	if idx := strings.Index(s, "@"); idx > 0 {
		return string([]rune(s)[:1]) + "***" + s[idx:]
	}
	// Number-like: ****
	allDigits := true
	for _, c := range s {
		if c < '0' || c > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return "****"
	}
	// String: first + *** + last char
	runes := []rune(s)
	if len(runes) <= 2 {
		return "***"
	}
	return string(runes[0]) + "***" + string(runes[len(runes)-1])
}
