// Package rules defines the rule contract and the built-in rule catalog.
//
// A rule is a pure function of (snapshot, params, clock) -> findings. Rules do
// not decide severity or suppression; the engine applies policy (severity,
// excludes) and waivers uniformly so that behaviour is consistent and auditable.
package rules

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/vinayaga97/warden/analyzer/internal/snapshot"
)

// Severity is ordered: error > warning > info.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

// Valid reports whether s is a known severity.
func (s Severity) Valid() bool {
	return s == SeverityError || s == SeverityWarning || s == SeverityInfo
}

// Finding is one violation. Line is 1-based; 0 means "file or repo level".
type Finding struct {
	RuleID       string   `json:"ruleId"`
	Severity     Severity `json:"severity"`
	Path         string   `json:"path,omitempty"`
	Line         int      `json:"line,omitempty"`
	Message      string   `json:"message"`
	Snippet      string   `json:"snippet,omitempty"`
	Waived       bool     `json:"waived,omitempty"`
	WaiverReason string   `json:"waiverReason,omitempty"`
}

// Meta is the human-facing documentation of a rule. It is served by the API
// and is what the LLM uses to explain a finding, so it must be precise.
type Meta struct {
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Category        string   `json:"category"`
	DefaultSeverity Severity `json:"defaultSeverity"`
	Rationale       string   `json:"rationale"`
	Remediation     string   `json:"remediation"`
}

// Input is everything a rule may look at.
type Input struct {
	Snap   *snapshot.Snapshot
	Params Params
	Now    time.Time

	goOnce  sync.Once
	goFiles []*GoFile
}

// Rule is implemented by every check.
type Rule interface {
	Meta() Meta
	Check(ctx context.Context, in *Input) ([]Finding, error)
}

var (
	mu       sync.RWMutex
	registry = map[string]Rule{}
)

// MustRegister adds a rule to the catalog. It panics on duplicate IDs because that
// is a programming error caught at init time, never at request time.
func MustRegister(r Rule) {
	mu.Lock()
	defer mu.Unlock()
	id := r.Meta().ID
	if _, dup := registry[id]; dup {
		panic(fmt.Sprintf("rules: duplicate rule id %q", id))
	}
	registry[id] = r
}

// Get looks a rule up by ID.
func Get(id string) (Rule, bool) {
	mu.RLock()
	defer mu.RUnlock()
	r, ok := registry[id]
	return r, ok
}

// All returns the catalog sorted by ID for deterministic output.
func All() []Rule {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Rule, 0, len(registry))
	for _, r := range registry {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Meta().ID < out[j].Meta().ID })
	return out
}

// Params are rule-specific settings from the policy file. Accessors are
// lenient about YAML/JSON number and list types.
type Params map[string]any

// Strings returns a []string param or def.
func (p Params) Strings(key string, def []string) []string {
	v, ok := p[key]
	if !ok {
		return def
	}
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			out = append(out, fmt.Sprint(x))
		}
		return out
	}
	return def
}

// Int returns an int param or def.
func (p Params) Int(key string, def int) int {
	switch t := p[key].(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	}
	return def
}

// String returns a string param or def.
func (p Params) String(key, def string) string {
	if s, ok := p[key].(string); ok && s != "" {
		return s
	}
	return def
}
