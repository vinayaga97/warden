package policy

import (
	"strings"
	"testing"
	"time"

	"github.com/vinayaga97/warden/analyzer/internal/rules"
)

func TestDefaultPolicyIsValidAndCoversAllRules(t *testing.T) {
	p := Default()
	for _, r := range rules.All() {
		if _, ok := p.Rules[r.Meta().ID]; !ok {
			t.Errorf("default policy does not configure %s", r.Meta().ID)
		}
	}
}

func TestParseRejectsTyposLoudly(t *testing.T) {
	cases := map[string]string{
		"unknown rule":    "name: x\nversion: 1\nrules:\n  go.http-timeout: {}\n",
		"bad severity":    "name: x\nversion: 1\nrules:\n  repo.ci-config: {severity: fatal}\n",
		"unknown field":   "name: x\nversion: 1\nrulez: {}\n",
		"missing version": "name: x\nrules: {}\n",
	}
	for name, src := range cases {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestMatchGlob(t *testing.T) {
	tests := []struct {
		pat, name string
		want      bool
	}{
		{"**/testdata/**", "a/testdata/x.go", true},
		{"**/testdata/**", "testdata/x.go", true},
		{"**/testdata/**", "a/testdatax/x.go", false},
		{"cmd/*.go", "cmd/main.go", true},
		{"cmd/*.go", "cmd/sub/main.go", false},
		{"**/*.pb.go", "api/v1/x.pb.go", true},
		{"**", "anything/at/all", true},
		{"legacy/**", "legacy", true},
		{"a?c", "abc", true},
	}
	for _, tt := range tests {
		if got := MatchGlob(tt.pat, tt.name); got != tt.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", tt.pat, tt.name, got, tt.want)
		}
	}
}

func TestWaiverActiveAndMatches(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	f := rules.Finding{RuleID: "go.no-panic-in-library", Path: "legacy/x.go"}

	if !(Waiver{RuleID: f.RuleID, Path: "legacy/**", ExpiresAt: &future}).Active(now) {
		t.Error("future expiry should be active")
	}
	if (Waiver{RuleID: f.RuleID, ExpiresAt: &past}).Active(now) {
		t.Error("past expiry should be inactive")
	}
	if !(Waiver{RuleID: f.RuleID, Path: "legacy/**"}).Matches(f) {
		t.Error("glob should match")
	}
	if (Waiver{RuleID: "other", Path: "**"}).Matches(f) {
		t.Error("different rule must not match")
	}
}

func TestValidateWaiversRequiresReason(t *testing.T) {
	err := Default().ValidateWaivers([]Waiver{{RuleID: "repo.ci-config", Reason: "  "}})
	if err == nil || !strings.Contains(err.Error(), "reason") {
		t.Fatalf("want reason error, got %v", err)
	}
}

func TestNonWaivableRuleRejectsWaivers(t *testing.T) {
	err := Default().ValidateWaivers([]Waiver{{RuleID: "secrets.hardcoded", Reason: "migrating to a secret store next sprint"}})
	if err == nil || !strings.Contains(err.Error(), "not waivable") {
		t.Fatalf("want not-waivable error, got %v", err)
	}
}
