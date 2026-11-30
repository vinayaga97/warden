package evals

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/vinayaga97/warden/analyzer/internal/policy"
)

// TestAnalyzerEvals is the CI gate: `go test ./...` fails if any rule drops
// below the precision/recall thresholds on the labelled fixtures.
func TestAnalyzerEvals(t *testing.T) {
	cases, err := LoadCases("testdata/cases")
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), cases, policy.Default(), DefaultThresholds)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Pass {
		for _, m := range res.Misses {
			t.Logf("%s %s %s:%d %s (%s)", m.Kind, m.Rule, m.Path, m.Line, m.Detail, m.Case)
		}
		t.Fatalf("analyzer evals failed: %v", res.Failures)
	}
}

// TestHarnessDetectsErrors guards the guard: a mislabelled case must surface
// as both a false positive and a false negative, otherwise a perfect score
// would be meaningless.
func TestHarnessDetectsErrors(t *testing.T) {
	dir := t.TempDir()
	c := filepath.Join(dir, "bad")
	must(t, os.MkdirAll(filepath.Join(c, "repo"), 0o755))
	must(t, os.WriteFile(filepath.Join(c, "repo", "main.go"), []byte("package main\n\n// TODO: x\nfunc main() {}\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(c, "case.yaml"), []byte(
		"rules: [code.todo-ticket]\nexpect:\n  - {rule: code.todo-ticket, path: main.go, line: 1}\n"), 0o644))

	cases, err := LoadCases(dir)
	must(t, err)
	res, err := Run(context.Background(), cases, policy.Default(), DefaultThresholds)
	must(t, err)
	var fp, fn int
	for _, m := range res.Misses {
		switch m.Kind {
		case "false_positive":
			fp++
		case "false_negative":
			fn++
		}
	}
	if fp != 1 || fn != 1 || res.Pass {
		t.Fatalf("want 1 FP, 1 FN and a failing result; got fp=%d fn=%d pass=%v", fp, fn, res.Pass)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
