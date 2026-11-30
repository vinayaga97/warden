package rules

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"go/scanner"
	"go/token"
	"path"
	"regexp"
	"strings"
)

func init() {
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "code.todo-ticket",
			Title:           "TODO/FIXME comments reference a ticket",
			Category:        "maintainability",
			DefaultSeverity: SeverityInfo,
			Rationale:       "A TODO without a ticket is a promise nobody is tracking. Linking a ticket makes the debt visible, prioritisable and ownable.",
			Remediation:     "Reference a ticket: `// TODO(ENG-1234): ...` or `// TODO(#123): ...`, or delete the comment if the work will not happen.",
		},
		fn: checkTodoTicket,
	})
}

var sourceExts = map[string]bool{
	".go": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true, ".mjs": true, ".py": true,
	".rs": true, ".java": true, ".kt": true, ".rb": true, ".c": true, ".h": true, ".cc": true, ".cpp": true,
	".sh": true, ".yaml": true, ".yml": true, ".toml": true,
}

var todoRe = regexp.MustCompile(`\b(TODO|FIXME)\b`)

func checkTodoTicket(_ context.Context, in *Input) ([]Finding, error) {
	ticketRe, err := regexp.Compile(in.Params.String("ticketPattern", `[A-Z][A-Z0-9]+-\d+|#\d+`))
	if err != nil {
		return nil, fmt.Errorf("invalid ticketPattern: %w", err)
	}
	var out []Finding
	for _, f := range in.Snap.Files() {
		if !sourceExts[path.Ext(f.Path)] {
			continue
		}
		if path.Ext(f.Path) == ".go" {
			out = append(out, goTodos(f.Path, f.Data, ticketRe)...)
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(f.Data))
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		line := 0
		for sc.Scan() {
			line++
			text := sc.Text()
			loc := todoRe.FindStringIndex(text)
			if loc == nil || !inComment(text[:loc[0]]) {
				continue
			}
			if ticketRe.MatchString(text[loc[0]:]) {
				continue
			}
			out = append(out, Finding{
				RuleID:  "code.todo-ticket",
				Path:    f.Path,
				Line:    line,
				Message: text[loc[0]:loc[1]] + " without a ticket reference",
				Snippet: truncate(strings.TrimSpace(text), 160),
			})
		}
	}
	return out, nil
}

// goTodos uses the real Go tokenizer, so markers inside string literals are
// never mistaken for comments (found by dogfooding Warden on itself).
func goTodos(p string, src []byte, ticketRe *regexp.Regexp) []Finding {
	var out []Finding
	fset := token.NewFileSet()
	file := fset.AddFile(p, -1, len(src))
	var sc scanner.Scanner
	sc.Init(file, src, nil, scanner.ScanComments)
	for {
		pos, tok, lit := sc.Scan()
		if tok == token.EOF {
			return out
		}
		if tok != token.COMMENT {
			continue
		}
		for i, ln := range strings.Split(lit, "\n") {
			loc := todoRe.FindStringIndex(ln)
			if loc == nil || ticketRe.MatchString(ln[loc[0]:]) {
				continue
			}
			line := fset.Position(pos).Line + i
			out = append(out, Finding{
				RuleID:  "code.todo-ticket",
				Path:    p,
				Line:    line,
				Message: ln[loc[0]:loc[1]] + " without a ticket reference",
				Snippet: lineText(src, line),
			})
		}
	}
}

// inComment is a cheap heuristic for non-Go languages: the marker appears after a comment opener.
// It deliberately accepts some false negatives (markers inside strings after //)
// rather than requiring a tokenizer per language.
func inComment(prefix string) bool {
	t := strings.TrimSpace(prefix)
	return strings.Contains(prefix, "//") || strings.Contains(prefix, "#") ||
		strings.Contains(prefix, "/*") || strings.HasPrefix(t, "*") || strings.Contains(prefix, "<!--")
}
