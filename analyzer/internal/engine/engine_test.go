package engine

import (
	"context"
	"testing"
	"time"

	"github.com/vinayaga97/warden/analyzer/internal/policy"
	"github.com/vinayaga97/warden/analyzer/internal/rules"
	"github.com/vinayaga97/warden/analyzer/internal/snapshot"
)

var now = time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)

func onlyRule(id string, sev rules.Severity) *policy.Policy {
	return &policy.Policy{Name: "t", Version: 1, Rules: map[string]policy.RuleConfig{id: {Severity: sev}}}
}

func libWithPanic() *snapshot.Snapshot {
	return snapshot.New(snapshot.File{Path: "legacy/x.go", Data: []byte("package x\n\nfunc F() { panic(1) }\n")})
}

func TestWaiverSuppressesButKeepsFinding(t *testing.T) {
	future := now.Add(24 * time.Hour)
	ws := []policy.Waiver{{ID: "w1", RuleID: "go.no-panic-in-library", Path: "legacy/**", Reason: "migration", ExpiresAt: &future}}
	rep, err := Run(context.Background(), libWithPanic(), onlyRule("go.no-panic-in-library", rules.SeverityError), ws, Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Pass || rep.Summary.Errors != 0 || rep.Summary.Waived != 1 || len(rep.Findings) != 1 || !rep.Findings[0].Waived {
		t.Fatalf("waived finding should be kept, counted as waived and not fail: %+v", rep.Summary)
	}
}

func TestExpiredWaiverNoLongerApplies(t *testing.T) {
	past := now.Add(-time.Hour)
	ws := []policy.Waiver{{ID: "w1", RuleID: "go.no-panic-in-library", Reason: "old", ExpiresAt: &past}}
	rep, err := Run(context.Background(), libWithPanic(), onlyRule("go.no-panic-in-library", rules.SeverityError), ws, Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pass || rep.Summary.Errors != 1 || len(rep.ExpiredWaivers) != 1 {
		t.Fatalf("expired waiver must not suppress: pass=%v summary=%+v", rep.Pass, rep.Summary)
	}
}

func TestPolicySeverityOverridesDefault(t *testing.T) {
	rep, err := Run(context.Background(), libWithPanic(), onlyRule("go.no-panic-in-library", rules.SeverityInfo), nil, Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Pass || rep.Findings[0].Severity != rules.SeverityInfo {
		t.Fatalf("info-level finding must not fail the gate: %+v", rep.Findings)
	}
}

func TestExcludesAndFloodControl(t *testing.T) {
	var files []snapshot.File
	src := []byte("package x\n// TODO: a\n// TODO: b\n// TODO: c\n")
	files = append(files, snapshot.File{Path: "a.go", Data: src}, snapshot.File{Path: "gen/testdata/b.go", Data: src})
	pol := onlyRule("code.todo-ticket", rules.SeverityWarning)
	pol.Exclude = []string{"**/testdata/**"}
	rep, err := Run(context.Background(), snapshot.New(files...), pol, nil, Options{Now: now, MaxFindingsPerRule: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) != 2 || rep.Truncated["code.todo-ticket"] != 1 {
		t.Fatalf("want 2 findings + 1 truncated (testdata excluded), got %d / %v", len(rep.Findings), rep.Truncated)
	}
}

type panicky struct{}

func (panicky) Meta() rules.Meta {
	return rules.Meta{ID: "test.panicky", DefaultSeverity: rules.SeverityError}
}
func (panicky) Check(context.Context, *rules.Input) ([]rules.Finding, error) { panic("boom") }

func TestRulePanicIsIsolatedAndFailsClosed(t *testing.T) {
	rules.MustRegister(panicky{})
	rep, err := Run(context.Background(), snapshot.New(), onlyRule("test.panicky", ""), nil, Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pass || len(rep.RuleErrors) != 1 {
		t.Fatalf("a crashed rule must fail the scan, got pass=%v errors=%v", rep.Pass, rep.RuleErrors)
	}
}
