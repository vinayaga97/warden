// Package engine runs a policy against a snapshot and produces a report.
//
// The engine owns every cross-cutting concern so that rules stay small:
// excludes, severity, waivers, flood control, panic isolation and the
// pass/fail decision.
package engine

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sort"
	"time"

	"github.com/vinayaga97/warden/analyzer/internal/policy"
	"github.com/vinayaga97/warden/analyzer/internal/rules"
	"github.com/vinayaga97/warden/analyzer/internal/snapshot"
)

// Options tune a run.
type Options struct {
	Now                time.Time // injected clock for deterministic tests
	MaxFindingsPerRule int       // flood control; 0 = default (50)
}

// Summary aggregates findings. Waived findings count only in Waived.
type Summary struct {
	Errors   int            `json:"errors"`
	Warnings int            `json:"warnings"`
	Infos    int            `json:"infos"`
	Waived   int            `json:"waived"`
	ByRule   map[string]int `json:"byRule"`
}

// RuleError records a rule that failed to run. Its presence fails the scan:
// a gate that silently skips a crashed rule is a gate that lies.
type RuleError struct {
	RuleID string `json:"ruleId"`
	Error  string `json:"error"`
}

// Report is the engine's output and the analyzer API's response body.
type Report struct {
	Policy         string          `json:"policy"`
	PolicyVersion  int             `json:"policyVersion"`
	RulesRun       []string        `json:"rulesRun"`
	FilesScanned   int             `json:"filesScanned"`
	FilesSkipped   int             `json:"filesSkipped"`
	BytesScanned   int64           `json:"bytesScanned"`
	DurationMs     int64           `json:"durationMs"`
	Pass           bool            `json:"pass"`
	Summary        Summary         `json:"summary"`
	Findings       []rules.Finding `json:"findings"`
	Truncated      map[string]int  `json:"truncated,omitempty"`
	RuleErrors     []RuleError     `json:"ruleErrors,omitempty"`
	ExpiredWaivers []policy.Waiver `json:"expiredWaivers,omitempty"`
}

// Run executes every enabled rule in pol against snap.
func Run(ctx context.Context, snap *snapshot.Snapshot, pol *policy.Policy, waivers []policy.Waiver, opts Options) (*Report, error) {
	start := time.Now()
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	if opts.MaxFindingsPerRule <= 0 {
		opts.MaxFindingsPerRule = 50
	}
	if err := pol.Validate(); err != nil {
		return nil, err
	}
	if err := policy.ValidateWaivers(waivers); err != nil {
		return nil, err
	}

	if len(pol.Exclude) > 0 {
		snap = snap.Without(func(p string) bool { return matchAny(pol.Exclude, p) })
	}

	rep := &Report{
		Policy:        pol.Name,
		PolicyVersion: pol.Version,
		FilesScanned:  snap.Len(),
		FilesSkipped:  snap.Skipped(),
		BytesScanned:  snap.Bytes(),
		Findings:      []rules.Finding{},
		Summary:       Summary{ByRule: map[string]int{}},
	}

	var active []policy.Waiver
	for _, w := range waivers {
		if w.Active(opts.Now) {
			active = append(active, w)
		} else {
			rep.ExpiredWaivers = append(rep.ExpiredWaivers, w)
		}
	}

	ruleSnap := snap
	for _, r := range rules.All() {
		meta := r.Meta()
		cfg, ok := pol.Rules[meta.ID]
		if !ok || !cfg.IsEnabled() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sev := cfg.Severity
		if sev == "" {
			sev = meta.DefaultSeverity
		}
		in := &rules.Input{Snap: ruleSnap, Params: cfg.Params, Now: opts.Now}
		if len(cfg.Exclude) > 0 {
			in.Snap = ruleSnap.Without(func(p string) bool { return matchAny(cfg.Exclude, p) })
		}

		found, err := runIsolated(ctx, r, in)
		rep.RulesRun = append(rep.RulesRun, meta.ID)
		if err != nil {
			rep.RuleErrors = append(rep.RuleErrors, RuleError{RuleID: meta.ID, Error: err.Error()})
			continue
		}
		sortFindings(found)
		if len(found) > opts.MaxFindingsPerRule {
			if rep.Truncated == nil {
				rep.Truncated = map[string]int{}
			}
			rep.Truncated[meta.ID] = len(found) - opts.MaxFindingsPerRule
			found = found[:opts.MaxFindingsPerRule]
		}
		for _, f := range found {
			f.RuleID = meta.ID
			f.Severity = sev
			for _, w := range active {
				if w.Matches(f) {
					f.Waived, f.WaiverReason = true, w.Reason
					break
				}
			}
			rep.add(f)
		}
	}

	rep.Pass = rep.Summary.Errors == 0 && len(rep.RuleErrors) == 0
	rep.DurationMs = time.Since(start).Milliseconds()
	return rep, nil
}

func (r *Report) add(f rules.Finding) {
	r.Findings = append(r.Findings, f)
	r.Summary.ByRule[f.RuleID]++
	if f.Waived {
		r.Summary.Waived++
		return
	}
	switch f.Severity {
	case rules.SeverityError:
		r.Summary.Errors++
	case rules.SeverityWarning:
		r.Summary.Warnings++
	default:
		r.Summary.Infos++
	}
}

// runIsolated converts a rule panic into an error so one buggy rule cannot
// take down a shared analyzer instance.
func runIsolated(ctx context.Context, r rules.Rule, in *rules.Input) (out []rules.Finding, err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("rule panicked", "rule", r.Meta().ID, "panic", p, "stack", string(debug.Stack()))
			err = fmt.Errorf("rule panicked: %v", p)
		}
	}()
	return r.Check(ctx, in)
}

func matchAny(globs []string, p string) bool {
	for _, g := range globs {
		if policy.MatchGlob(g, p) {
			return true
		}
	}
	return false
}

func sortFindings(fs []rules.Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].Path != fs[j].Path {
			return fs[i].Path < fs[j].Path
		}
		return fs[i].Line < fs[j].Line
	})
}
