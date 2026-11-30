package rules

import (
	"bufio"
	"bytes"
	"context"
	"path"
	"regexp"
	"strings"
)

func init() {
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "secrets.hardcoded",
			Title:           "No hardcoded credentials in source",
			Category:        "security",
			DefaultSeverity: SeverityError,
			Rationale:       "Credentials committed to git are effectively public: they live forever in history, forks and clones. Leaked tokens are one of the most common initial-access vectors in real incidents.",
			Remediation:     "Remove the value, rotate the credential immediately (assume it is compromised), and load it at runtime from a secret store, e.g. `wrangler secret put` for Workers or your platform's secret manager.",
		},
		fn: checkSecrets,
	})
}

type secretPattern struct {
	name  string
	re    *regexp.Regexp
	group int // capture group holding the secret value (0 = whole match)
}

// High-signal patterns only. A noisy secrets rule trains people to waive it,
// which is worse than having no rule at all.
var secretPatterns = []secretPattern{
	{"aws-access-key-id", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), 0},
	{"private-key", regexp.MustCompile(`-----BEGIN (?:RSA |EC |OPENSSH |DSA |PGP |ENCRYPTED )?PRIVATE KEY(?: BLOCK)?-----`), 0},
	{"github-token", regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,}\b|\bgithub_pat_[A-Za-z0-9_]{22,}\b`), 0},
	{"slack-token", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`), 0},
	{"generic-assignment", regexp.MustCompile(`(?i)\b(?:api[_-]?key|secret[_-]?key|client[_-]?secret|password|passwd|auth[_-]?token|access[_-]?token)\b["']?\s*[:=]\s*["']([^"'\s]{12,})["']`), 1},
}

var placeholderHints = []string{"${", "{{", "<", "example", "changeme", "xxxx", "dummy", "placeholder", "redacted", "****", "your_", "your-", "process.env", "os.getenv"}

var secretSkipFiles = map[string]bool{
	"go.sum": true, "package-lock.json": true, "yarn.lock": true, "pnpm-lock.yaml": true, "Cargo.lock": true,
}

func checkSecrets(ctx context.Context, in *Input) ([]Finding, error) {
	var out []Finding
	for _, f := range in.Snap.Files() {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		base := path.Base(f.Path)
		if secretSkipFiles[base] || strings.HasSuffix(base, ".min.js") || strings.HasSuffix(base, ".svg") {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(f.Data))
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		line := 0
		for sc.Scan() {
			line++
			text := sc.Text()
			if len(text) > 1000 { // minified/generated blobs
				continue
			}
			for _, p := range secretPatterns {
				m := p.re.FindStringSubmatchIndex(text)
				if m == nil {
					continue
				}
				vs, ve := m[2*p.group], m[2*p.group+1]
				value := text[vs:ve]
				if p.name == "generic-assignment" && looksLikePlaceholder(value) {
					continue
				}
				out = append(out, Finding{
					RuleID:  "secrets.hardcoded",
					Path:    f.Path,
					Line:    line,
					Message: "Possible hardcoded credential (" + p.name + ")",
					Snippet: truncate(strings.TrimSpace(text[:vs]+redact(value)+text[ve:]), 160),
				})
				break // one finding per line is enough
			}
		}
	}
	return out, nil
}

func looksLikePlaceholder(v string) bool {
	lv := strings.ToLower(v)
	for _, h := range placeholderHints {
		if strings.Contains(lv, h) {
			return true
		}
	}
	// "aaaaaaaaaaaa" and friends.
	return strings.Count(v, v[:1]) == len(v)
}

// redact keeps a short prefix so humans can recognise which credential it is
// without the value ever reaching logs, storage or the LLM.
func redact(v string) string {
	if strings.HasPrefix(v, "-----BEGIN") {
		return v
	}
	if len(v) <= 4 {
		return "[REDACTED]"
	}
	return v[:4] + "…[REDACTED]"
}
