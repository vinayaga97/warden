// Package policy is the policy-as-code layer: which rules run, at what
// severity, with which parameters, and which findings are waived.
package policy

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/vinayaga97/warden/analyzer/internal/rules"
)

//go:embed default.yaml
var defaultYAML []byte

// Policy is the parsed policy file.
type Policy struct {
	Name    string                `yaml:"name" json:"name"`
	Version int                   `yaml:"version" json:"version"`
	Exclude []string              `yaml:"exclude" json:"exclude,omitempty"`
	Rules   map[string]RuleConfig `yaml:"rules" json:"rules"`
}

// RuleConfig configures one rule. Rules absent from the policy do not run:
// the policy is an allowlist so that shipping a new rule in the binary never
// silently changes what gates a merge.
type RuleConfig struct {
	Enabled  *bool          `yaml:"enabled" json:"enabled,omitempty"`
	Severity rules.Severity `yaml:"severity" json:"severity,omitempty"`
	Params   rules.Params   `yaml:"params" json:"params,omitempty"`
	Exclude  []string       `yaml:"exclude" json:"exclude,omitempty"`
	// Waivable=false means no exception is ever accepted (e.g. leaked
	// credentials must be rotated, not waived). Defaults to true.
	Waivable *bool `yaml:"waivable" json:"waivable,omitempty"`
}

// IsWaivable defaults to true.
func (c RuleConfig) IsWaivable() bool { return c.Waivable == nil || *c.Waivable }

// IsEnabled defaults to true.
func (c RuleConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// Waiver is an approved, time-boxed exception.
type Waiver struct {
	ID         string     `json:"id" yaml:"id"`
	RuleID     string     `json:"ruleId" yaml:"ruleId"`
	Path       string     `json:"path" yaml:"path"` // glob; "" or "**" = whole repo
	Reason     string     `json:"reason" yaml:"reason"`
	ApprovedBy string     `json:"approvedBy,omitempty" yaml:"approvedBy"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty" yaml:"expiresAt"`
}

// Active reports whether w applies at time now.
func (w Waiver) Active(now time.Time) bool { return w.ExpiresAt == nil || now.Before(*w.ExpiresAt) }

// Matches reports whether w covers finding f.
func (w Waiver) Matches(f rules.Finding) bool {
	if w.RuleID != f.RuleID {
		return false
	}
	if w.Path == "" || w.Path == "**" {
		return true
	}
	return MatchGlob(w.Path, f.Path)
}

// Default returns a fresh copy of the embedded default policy.
func Default() *Policy { return mustParse(defaultYAML) }

// mustParse is only used for embedded, test-covered policy data: a failure
// is a build defect, not a runtime condition.
func mustParse(data []byte) *Policy {
	p, err := Parse(data)
	if err != nil {
		panic(fmt.Sprintf("policy: embedded default is invalid: %v", err))
	}
	return p
}

// Load reads and validates a policy file.
func Load(path string) (*Policy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse decodes and validates policy YAML (JSON is valid YAML).
func Parse(data []byte) (*Policy, error) {
	var p Policy
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("policy: decode: %w", err)
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

// Validate rejects unknown rules and bad severities. A typo in a policy file
// must fail loudly; silently skipping a rule is a compliance hole.
func (p *Policy) Validate() error {
	var errs []error
	if p.Name == "" {
		errs = append(errs, errors.New("policy: name is required"))
	}
	if p.Version <= 0 {
		errs = append(errs, errors.New("policy: version must be > 0"))
	}
	ids := make([]string, 0, len(p.Rules))
	for id := range p.Rules {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		cfg := p.Rules[id]
		if _, ok := rules.Get(id); !ok {
			errs = append(errs, fmt.Errorf("policy: unknown rule %q", id))
		}
		if cfg.Severity != "" && !cfg.Severity.Valid() {
			errs = append(errs, fmt.Errorf("policy: rule %q: invalid severity %q", id, cfg.Severity))
		}
	}
	return errors.Join(errs...)
}

// ValidateWaivers checks waiver shape and the policy's waivability; the agent
// also enforces this, but the engine must not trust its callers.
func (p *Policy) ValidateWaivers(ws []Waiver) error {
	var errs []error
	for i, w := range ws {
		if _, ok := rules.Get(w.RuleID); !ok {
			errs = append(errs, fmt.Errorf("waiver %d: unknown rule %q", i, w.RuleID))
		}
		if cfg, ok := p.Rules[w.RuleID]; ok && !cfg.IsWaivable() {
			errs = append(errs, fmt.Errorf("waiver %d: rule %q is not waivable under policy %s", i, w.RuleID, p.Name))
		}
		if strings.TrimSpace(w.Reason) == "" {
			errs = append(errs, fmt.Errorf("waiver %d: reason is required", i))
		}
	}
	return errors.Join(errs...)
}

// MatchGlob matches slash-separated paths with `*` (within a segment), `?`
// and `**` (any number of segments).
func MatchGlob(pattern, name string) bool {
	return matchSegs(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegs(pat, name []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			rest := pat[1:]
			for i := 0; i <= len(name); i++ {
				if matchSegs(rest, name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 || !segMatch(pat[0], name[0]) {
			return false
		}
		pat, name = pat[1:], name[1:]
	}
	return len(name) == 0
}

func segMatch(p, s string) bool {
	// Small iterative wildcard matcher; path.Match would also work but
	// returns an error for malformed patterns that we would rather treat
	// as "no match".
	pi, si, star, mark := 0, 0, -1, 0
	for si < len(s) {
		switch {
		case pi < len(p) && (p[pi] == '?' || p[pi] == s[si]):
			pi++
			si++
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, si
			pi++
		case star >= 0:
			pi = star + 1
			mark++
			si = mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}
