// Package evals measures rule quality against labelled fixture repositories.
//
// Each case is a directory:
//
//	cases/<name>/case.yaml   labels: which rules are in scope, what must be found
//	cases/<name>/repo/...    the fixture repository
//
// Scoring is closed-world within the case's scoped rules: every finding from
// a scoped rule must match an expected label (else it is a false positive),
// and every label must be matched (else it is a false negative). This is how
// "look-alike" negatives (Must* helpers, tests, placeholders) are measured:
// they are simply present in the fixture and not labelled.
package evals

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/vinayaga97/warden/analyzer/internal/engine"
	"github.com/vinayaga97/warden/analyzer/internal/policy"
	"github.com/vinayaga97/warden/analyzer/internal/rules"
	"github.com/vinayaga97/warden/analyzer/internal/snapshot"
)

// Case is one labelled fixture.
type Case struct {
	Name        string   `yaml:"-"`
	Description string   `yaml:"description"`
	Now         string   `yaml:"now"`   // fixed clock, YYYY-MM-DD
	Rules       []string `yaml:"rules"` // rules in scope for scoring
	Expect      []Label  `yaml:"expect"`
	dir         string
}

// Label is an expected finding. Line 0 = match any line (repo-level rules).
type Label struct {
	Rule string `yaml:"rule"`
	Path string `yaml:"path"`
	Line int    `yaml:"line"`
}

// Thresholds gate CI.
type Thresholds struct {
	MinRecallErrorRules float64 // recall floor for rules whose default severity is error
	MinPrecision        float64 // precision floor for every rule
}

// DefaultThresholds match the design doc.
var DefaultThresholds = Thresholds{MinRecallErrorRules: 0.95, MinPrecision: 0.90}

// RuleScore aggregates one rule across cases.
type RuleScore struct {
	Rule      string  `json:"rule"`
	TP        int     `json:"tp"`
	FP        int     `json:"fp"`
	FN        int     `json:"fn"`
	Precision float64 `json:"precision"`
	Recall    float64 `json:"recall"`
	F1        float64 `json:"f1"`
}

// Miss explains a single scoring failure, for debugging.
type Miss struct {
	Case   string `json:"case"`
	Kind   string `json:"kind"` // "false_positive" | "false_negative"
	Rule   string `json:"rule"`
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Detail string `json:"detail,omitempty"`
}

// Result is the full eval output.
type Result struct {
	Cases    int         `json:"cases"`
	Rules    []RuleScore `json:"rules"`
	Misses   []Miss      `json:"misses"`
	Failures []string    `json:"failures"` // threshold violations
	Pass     bool        `json:"pass"`
}

// Placeholders let fixtures contain credential-shaped strings without
// committing anything that GitHub push protection (correctly) blocks.
var placeholders = map[string]string{
	"__FAKE_GH_TOKEN__":    "ghp_" + strings.Repeat("a1B2c3D4e5", 4)[:36],
	"__FAKE_PK_HEADER__":   "-----BEGIN RSA " + "PRIVATE KEY-----",
	"__FAKE_SLACK_TOKEN__": "xox" + "b-1234567890-abcdefghij",
}

// LoadCases reads every case under dir.
func LoadCases(dir string) ([]*Case, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []*Case
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name(), "case.yaml"))
		if err != nil {
			return nil, fmt.Errorf("case %s: %w", e.Name(), err)
		}
		c := &Case{Name: e.Name(), dir: filepath.Join(dir, e.Name())}
		dec := yaml.NewDecoder(strings.NewReader(string(data)))
		dec.KnownFields(true)
		if err := dec.Decode(c); err != nil {
			return nil, fmt.Errorf("case %s: %w", e.Name(), err)
		}
		for _, r := range c.Rules {
			if _, ok := rules.Get(r); !ok {
				return nil, fmt.Errorf("case %s: unknown rule %q", c.Name, r)
			}
		}
		out = append(out, c)
	}
	return out, nil
}

func (c *Case) snapshot() (*snapshot.Snapshot, error) {
	raw, err := snapshot.FromDir(filepath.Join(c.dir, "repo"), snapshot.DefaultLimits)
	if err != nil {
		return nil, err
	}
	files := make([]snapshot.File, 0, raw.Len())
	for _, f := range raw.Files() {
		s := string(f.Data)
		for k, v := range placeholders {
			s = strings.ReplaceAll(s, k, v)
		}
		files = append(files, snapshot.File{Path: f.Path, Data: []byte(s)})
	}
	return snapshot.New(files...), nil
}

// Run scores all cases with pol.
func Run(ctx context.Context, cases []*Case, pol *policy.Policy, th Thresholds) (*Result, error) {
	scores := map[string]*RuleScore{}
	score := func(id string) *RuleScore {
		if scores[id] == nil {
			scores[id] = &RuleScore{Rule: id}
		}
		return scores[id]
	}
	res := &Result{Cases: len(cases)}

	for _, c := range cases {
		snap, err := c.snapshot()
		if err != nil {
			return nil, fmt.Errorf("case %s: %w", c.Name, err)
		}
		now := time.Now().UTC()
		if c.Now != "" {
			if now, err = time.Parse("2006-01-02", c.Now); err != nil {
				return nil, fmt.Errorf("case %s: bad now: %w", c.Name, err)
			}
		}
		rep, err := engine.Run(ctx, snap, pol, nil, engine.Options{Now: now, MaxFindingsPerRule: 1000})
		if err != nil {
			return nil, fmt.Errorf("case %s: %w", c.Name, err)
		}
		for _, re := range rep.RuleErrors {
			return nil, fmt.Errorf("case %s: rule %s errored: %s", c.Name, re.RuleID, re.Error)
		}

		inScope := map[string]bool{}
		for _, r := range c.Rules {
			inScope[r] = true
			score(r) // ensure rules with zero findings are reported
		}
		matched := make([]bool, len(c.Expect))
		for _, f := range rep.Findings {
			if !inScope[f.RuleID] {
				continue
			}
			hit := false
			for i, l := range c.Expect {
				if !matched[i] && l.Rule == f.RuleID && l.Path == f.Path && (l.Line == 0 || l.Line == f.Line) {
					matched[i], hit = true, true
					break
				}
			}
			if hit {
				score(f.RuleID).TP++
			} else {
				score(f.RuleID).FP++
				res.Misses = append(res.Misses, Miss{Case: c.Name, Kind: "false_positive", Rule: f.RuleID, Path: f.Path, Line: f.Line, Detail: f.Message})
			}
		}
		for i, l := range c.Expect {
			if !matched[i] {
				score(l.Rule).FN++
				res.Misses = append(res.Misses, Miss{Case: c.Name, Kind: "false_negative", Rule: l.Rule, Path: l.Path, Line: l.Line})
			}
		}
	}

	ids := make([]string, 0, len(scores))
	for id := range scores {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s := scores[id]
		s.Precision = ratio(s.TP, s.TP+s.FP)
		s.Recall = ratio(s.TP, s.TP+s.FN)
		if s.Precision+s.Recall > 0 {
			s.F1 = 2 * s.Precision * s.Recall / (s.Precision + s.Recall)
		}
		res.Rules = append(res.Rules, *s)

		r, _ := rules.Get(id)
		if s.Precision < th.MinPrecision {
			res.Failures = append(res.Failures, fmt.Sprintf("%s: precision %.2f < %.2f", id, s.Precision, th.MinPrecision))
		}
		if r.Meta().DefaultSeverity == rules.SeverityError && s.Recall < th.MinRecallErrorRules {
			res.Failures = append(res.Failures, fmt.Sprintf("%s: recall %.2f < %.2f", id, s.Recall, th.MinRecallErrorRules))
		}
	}
	// Every registered rule must be covered by at least one case.
	for _, r := range rules.All() {
		if _, ok := scores[r.Meta().ID]; !ok {
			res.Failures = append(res.Failures, fmt.Sprintf("%s: no eval coverage", r.Meta().ID))
		}
	}
	res.Pass = len(res.Failures) == 0
	return res, nil
}

// ratio treats 0/0 as perfect: a rule with no labels and no findings has
// neither missed nor invented anything.
func ratio(a, b int) float64 {
	if b == 0 {
		return 1
	}
	return float64(a) / float64(b)
}

// WriteTable prints a human-readable scorecard.
func (r *Result) WriteTable(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RULE\tTP\tFP\tFN\tPRECISION\tRECALL\tF1")
	for _, s := range r.Rules {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%.2f\t%.2f\t%.2f\n", s.Rule, s.TP, s.FP, s.FN, s.Precision, s.Recall, s.F1)
	}
	tw.Flush()
	for _, m := range r.Misses {
		fmt.Fprintf(w, "  %-15s %s %s:%d %s (case %s)\n", m.Kind, m.Rule, m.Path, m.Line, m.Detail, m.Case)
	}
	if r.Pass {
		fmt.Fprintf(w, "\nPASS: %d cases, %d rules\n", r.Cases, len(r.Rules))
	} else {
		fmt.Fprintf(w, "\nFAIL:\n  %s\n", strings.Join(r.Failures, "\n  "))
	}
}
