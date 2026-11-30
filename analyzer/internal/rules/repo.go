package rules

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
)

// ruleFunc adapts a plain function to the Rule interface.
type ruleFunc struct {
	meta Meta
	fn   func(ctx context.Context, in *Input) ([]Finding, error)
}

func (r ruleFunc) Meta() Meta { return r.meta }
func (r ruleFunc) Check(ctx context.Context, in *Input) ([]Finding, error) {
	return r.fn(ctx, in)
}

func init() {
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "repo.required-files",
			Title:           "Repository has required ownership and documentation files",
			Category:        "repo-hygiene",
			DefaultSeverity: SeverityError,
			Rationale:       "Every repository needs a README so newcomers can build and run it, and a CODEOWNERS file so reviews are routed to an accountable team. Unowned repos are where incidents go unanswered.",
			Remediation:     "Add a README.md describing purpose, build and run steps. Add CODEOWNERS (root, .github/ or docs/) mapping paths to owning teams, e.g. `* @org/team-name`.",
		},
		fn: checkRequiredFiles,
	})
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "repo.ci-config",
			Title:           "Repository has a CI pipeline",
			Category:        "repo-hygiene",
			DefaultSeverity: SeverityWarning,
			Rationale:       "Changes that are not built and tested automatically on every pull request regress silently. CI is also where Codex checks such as this one run.",
			Remediation:     "Add a CI definition, e.g. .github/workflows/ci.yml running build, tests and `warden scan .` on pull requests.",
		},
		fn: checkCIConfig,
	})
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "workers.compat-date",
			Title:           "Workers projects pin a recent compatibility_date",
			Category:        "cloudflare",
			DefaultSeverity: SeverityWarning,
			Rationale:       "compatibility_date pins Workers runtime behaviour. A missing date breaks deploys; a very old one means the project misses fixes and drifts from the platform's current semantics, making upgrades large and risky.",
			Remediation:     "Set compatibility_date in wrangler.toml / wrangler.jsonc and bump it at least yearly, running tests against the new date before merging.",
		},
		fn: checkCompatDate,
	})
}

var defaultRequired = []string{
	"README.md|README|README.rst|readme.md",
	"CODEOWNERS|.github/CODEOWNERS|docs/CODEOWNERS",
}

func checkRequiredFiles(_ context.Context, in *Input) ([]Finding, error) {
	var out []Finding
	for _, group := range in.Params.Strings("files", defaultRequired) {
		alts := strings.Split(group, "|")
		found := false
		for _, a := range alts {
			if in.Snap.Has(strings.TrimSpace(a)) {
				found = true
				break
			}
		}
		if !found {
			out = append(out, Finding{
				RuleID:  "repo.required-files",
				Message: fmt.Sprintf("Missing required file: expected one of %s", strings.Join(alts, ", ")),
			})
		}
	}
	return out, nil
}

var ciMarkers = []string{
	".github/workflows/", ".gitlab-ci.yml", ".circleci/config.yml", ".buildkite/",
	"Jenkinsfile", "azure-pipelines.yml", ".drone.yml", "bitbucket-pipelines.yml",
}

func checkCIConfig(_ context.Context, in *Input) ([]Finding, error) {
	for _, f := range in.Snap.Files() {
		for _, m := range ciMarkers {
			if strings.HasSuffix(m, "/") {
				if strings.HasPrefix(f.Path, m) {
					return nil, nil
				}
			} else if f.Path == m {
				return nil, nil
			}
		}
	}
	return []Finding{{
		RuleID:  "repo.ci-config",
		Message: "No CI pipeline definition found (looked for GitHub Actions, GitLab CI, CircleCI, Buildkite, Jenkins and others)",
	}}, nil
}

var compatDateRe = regexp.MustCompile(`compatibility_date"?\s*[=:]\s*"(\d{4}-\d{2}-\d{2})"`)

func checkCompatDate(_ context.Context, in *Input) ([]Finding, error) {
	maxAge := in.Params.Int("maxAgeDays", 365)
	var out []Finding
	for _, f := range in.Snap.Files() {
		base := path.Base(f.Path)
		if base != "wrangler.toml" && base != "wrangler.json" && base != "wrangler.jsonc" {
			continue
		}
		m := compatDateRe.FindSubmatchIndex(f.Data)
		if m == nil {
			out = append(out, Finding{RuleID: "workers.compat-date", Path: f.Path, Message: "Wrangler config has no compatibility_date"})
			continue
		}
		date := string(f.Data[m[2]:m[3]])
		t, err := time.Parse("2006-01-02", date)
		if err != nil {
			continue
		}
		age := int(in.Now.Sub(t).Hours() / 24)
		if age > maxAge {
			line := lineOf(f.Data, m[0])
			out = append(out, Finding{
				RuleID:  "workers.compat-date",
				Path:    f.Path,
				Line:    line,
				Message: fmt.Sprintf("compatibility_date %s is %d days old (policy maximum %d)", date, age, maxAge),
				Snippet: lineText(f.Data, line),
			})
		}
	}
	return out, nil
}

// lineOf converts a byte offset to a 1-based line number.
func lineOf(data []byte, off int) int {
	line := 1
	for i := 0; i < off && i < len(data); i++ {
		if data[i] == '\n' {
			line++
		}
	}
	return line
}
