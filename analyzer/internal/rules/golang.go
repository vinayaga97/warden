package rules

import (
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"path"
	"regexp"
	"strconv"
	"strings"
)

func init() {
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "go.min-version",
			Title:           "Go modules target a supported Go version",
			Category:        "go",
			DefaultSeverity: SeverityWarning,
			Rationale:       "Only the two most recent Go releases receive security fixes. Old `go` directives also disable language fixes such as per-iteration loop variables (Go 1.22).",
			Remediation:     "Raise the `go` directive in go.mod (`go mod edit -go=1.24`), run tests, and update CI images to match.",
		},
		fn: checkGoMinVersion,
	})
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "go.http-client-timeout",
			Title:           "Outbound HTTP clients set a timeout",
			Category:        "reliability",
			DefaultSeverity: SeverityError,
			Rationale:       "http.DefaultClient and a zero-value http.Client have no timeout. One slow dependency then holds goroutines and sockets forever, turning a partial outage into a full one.",
			Remediation:     "Use a client with an explicit Timeout (`&http.Client{Timeout: 10 * time.Second}`) or pass a context with a deadline via http.NewRequestWithContext.",
		},
		fn: checkHTTPTimeout,
	})
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "go.no-panic-in-library",
			Title:           "Library packages return errors instead of panicking",
			Category:        "go",
			DefaultSeverity: SeverityWarning,
			Rationale:       "A panic in a library crashes every caller's process, including servers handling unrelated requests. Errors let the caller decide.",
			Remediation:     "Return an error. Panics are acceptable in package main, init(), and Must* helpers whose contract is to panic on programmer error.",
		},
		fn: checkNoPanic,
	})
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "go.no-exit-outside-main",
			Title:           "Only package main terminates the process",
			Category:        "go",
			DefaultSeverity: SeverityWarning,
			Rationale:       "os.Exit and log.Fatal in a library skip deferred cleanup (flushing logs, closing connections, graceful shutdown) and take the decision away from the program owner.",
			Remediation:     "Return an error up to main and exit there.",
		},
		fn: checkNoExit,
	})
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "go.request-context",
			Title:           "HTTP handlers propagate the request context",
			Category:        "reliability",
			DefaultSeverity: SeverityWarning,
			Rationale:       "context.Background() inside a handler detaches downstream work from the request: client disconnects and deadlines no longer cancel it, so abandoned requests keep consuming database connections and CPU.",
			Remediation:     "Use r.Context() (or derive from it with context.WithTimeout) for all work done on behalf of the request.",
		},
		fn: checkRequestContext,
	})
}

var goDirectiveRe = regexp.MustCompile(`(?m)^go\s+(\d+)\.(\d+)`)

func parseMinor(v string) (major, minor int, ok bool) {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return 0, 0, false
	}
	a, err1 := strconv.Atoi(parts[0])
	b, err2 := strconv.Atoi(parts[1])
	return a, b, err1 == nil && err2 == nil
}

func checkGoMinVersion(_ context.Context, in *Input) ([]Finding, error) {
	min := in.Params.String("min", "1.22")
	wantMaj, wantMin, ok := parseMinor(min)
	if !ok {
		return nil, fmt.Errorf("invalid min version %q", min)
	}
	var out []Finding
	for _, f := range in.Snap.Files() {
		if path.Base(f.Path) != "go.mod" {
			continue
		}
		m := goDirectiveRe.FindSubmatchIndex(f.Data)
		if m == nil {
			out = append(out, Finding{RuleID: "go.min-version", Path: f.Path, Message: "go.mod has no go directive"})
			continue
		}
		maj, _ := strconv.Atoi(string(f.Data[m[2]:m[3]]))
		mnr, _ := strconv.Atoi(string(f.Data[m[4]:m[5]]))
		if maj < wantMaj || (maj == wantMaj && mnr < wantMin) {
			line := lineOf(f.Data, m[0])
			out = append(out, Finding{RuleID: "go.min-version", Path: f.Path, Line: line,
				Message: fmt.Sprintf("go directive %d.%d is below the policy minimum %s", maj, mnr, min),
				Snippet: lineText(f.Data, line)})
		}
	}
	return out, nil
}

// goFinding builds a finding with a snippet from the original source.
func goFinding(in *Input, g *GoFile, rule string, pos token.Pos, msg string) Finding {
	line := g.Line(pos)
	snippet := ""
	if f, ok := in.Snap.Get(g.Path); ok {
		snippet = lineText(f.Data, line)
	}
	return Finding{RuleID: rule, Path: g.Path, Line: line, Message: msg, Snippet: snippet}
}

func checkHTTPTimeout(ctx context.Context, in *Input) ([]Finding, error) {
	var out []Finding
	for _, g := range in.GoFiles() {
		if g.IsTest || g.Generated {
			continue
		}
		httpName, ok := g.ImportName("net/http")
		if !ok {
			continue
		}
		ast.Inspect(g.AST, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if fn, ok := isPkgCall(x, httpName, "Get", "Head", "Post", "PostForm"); ok {
					out = append(out, goFinding(in, g, "go.http-client-timeout", x.Pos(),
						fmt.Sprintf("http.%s uses http.DefaultClient, which has no timeout", fn)))
				}
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && id.Name == httpName && x.Sel.Name == "DefaultClient" {
					out = append(out, goFinding(in, g, "go.http-client-timeout", x.Pos(),
						"http.DefaultClient has no timeout"))
				}
			case *ast.CompositeLit:
				sel, ok := x.Type.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Client" {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); !ok || id.Name != httpName {
					return true
				}
				for _, e := range x.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Timeout" {
							return true
						}
					}
				}
				out = append(out, goFinding(in, g, "go.http-client-timeout", x.Pos(),
					"http.Client literal without a Timeout"))
			}
			return true
		})
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}
	return out, nil
}

func checkNoPanic(_ context.Context, in *Input) ([]Finding, error) {
	var out []Finding
	for _, g := range in.GoFiles() {
		if g.IsTest || g.Generated || g.IsMain() {
			continue
		}
		for _, d := range g.AST.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			name := fd.Name.Name
			if fd.Recv == nil && name == "init" {
				continue
			}
			if strings.HasPrefix(name, "Must") || strings.HasPrefix(name, "must") {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "panic" {
						out = append(out, goFinding(in, g, "go.no-panic-in-library", call.Pos(),
							fmt.Sprintf("panic in library function %s (package %s)", name, g.AST.Name.Name)))
					}
				}
				return true
			})
		}
	}
	return out, nil
}

func checkNoExit(_ context.Context, in *Input) ([]Finding, error) {
	var out []Finding
	for _, g := range in.GoFiles() {
		if g.IsTest || g.Generated || g.IsMain() {
			continue
		}
		osName, hasOS := g.ImportName("os")
		logName, hasLog := g.ImportName("log")
		if !hasOS && !hasLog {
			continue
		}
		ast.Inspect(g.AST, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if hasOS {
				if _, ok := isPkgCall(call, osName, "Exit"); ok {
					out = append(out, goFinding(in, g, "go.no-exit-outside-main", call.Pos(), "os.Exit outside package main"))
				}
			}
			if hasLog {
				if fn, ok := isPkgCall(call, logName, "Fatal", "Fatalf", "Fatalln"); ok {
					out = append(out, goFinding(in, g, "go.no-exit-outside-main", call.Pos(), "log."+fn+" exits the process outside package main"))
				}
			}
			return true
		})
	}
	return out, nil
}

func isHandlerSig(ft *ast.FuncType, httpName string) bool {
	if ft == nil || ft.Params == nil {
		return false
	}
	var hasW, hasR bool
	for _, p := range ft.Params.List {
		switch t := p.Type.(type) {
		case *ast.SelectorExpr:
			if id, ok := t.X.(*ast.Ident); ok && id.Name == httpName && t.Sel.Name == "ResponseWriter" {
				hasW = true
			}
		case *ast.StarExpr:
			if sel, ok := t.X.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == httpName && sel.Sel.Name == "Request" {
					hasR = true
				}
			}
		}
	}
	return hasW && hasR
}

func checkRequestContext(_ context.Context, in *Input) ([]Finding, error) {
	var out []Finding
	for _, g := range in.GoFiles() {
		if g.IsTest || g.Generated {
			continue
		}
		httpName, ok1 := g.ImportName("net/http")
		ctxName, ok2 := g.ImportName("context")
		if !ok1 || !ok2 {
			continue
		}
		seen := map[token.Pos]bool{}
		scan := func(body *ast.BlockStmt) {
			if body == nil {
				return
			}
			ast.Inspect(body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || seen[call.Pos()] {
					return true
				}
				if fn, ok := isPkgCall(call, ctxName, "Background", "TODO"); ok {
					seen[call.Pos()] = true
					out = append(out, goFinding(in, g, "go.request-context", call.Pos(),
						"context."+fn+"() inside an HTTP handler; use r.Context()"))
				}
				return true
			})
		}
		ast.Inspect(g.AST, func(n ast.Node) bool {
			switch fn := n.(type) {
			case *ast.FuncDecl:
				if isHandlerSig(fn.Type, httpName) {
					scan(fn.Body)
				}
			case *ast.FuncLit:
				if isHandlerSig(fn.Type, httpName) {
					scan(fn.Body)
				}
			}
			return true
		})
	}
	return out, nil
}
