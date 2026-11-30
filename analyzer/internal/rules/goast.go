package rules

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
)

// GoFile is a parsed Go source file. Parsing happens once per scan and is
// shared by every Go rule (see Input.GoFiles).
type GoFile struct {
	Path      string
	Fset      *token.FileSet
	AST       *ast.File
	IsTest    bool
	Generated bool
}

// Line returns the 1-based line of pos.
func (g *GoFile) Line(pos token.Pos) int { return g.Fset.Position(pos).Line }

// IsMain reports whether the file belongs to package main.
func (g *GoFile) IsMain() bool { return g.AST.Name.Name == "main" }

// ImportName returns the local identifier under which importPath is visible
// in this file ("http" for net/http, or its alias). ok is false when the
// package is not imported or is imported as _ or dot.
func (g *GoFile) ImportName(importPath string) (name string, ok bool) {
	for _, imp := range g.AST.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != importPath {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				return "", false
			}
			return imp.Name.Name, true
		}
		return p[strings.LastIndexByte(p, '/')+1:], true
	}
	return "", false
}

// GoFiles parses all non-generated .go files exactly once. Files that fail to
// parse are skipped: a syntax error is the compiler's job, not ours.
func (in *Input) GoFiles() []*GoFile {
	in.goOnce.Do(func() {
		for _, f := range in.Snap.Files() {
			if !strings.HasSuffix(f.Path, ".go") {
				continue
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, f.Path, f.Data, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				continue
			}
			in.goFiles = append(in.goFiles, &GoFile{
				Path:      f.Path,
				Fset:      fset,
				AST:       file,
				IsTest:    strings.HasSuffix(f.Path, "_test.go"),
				Generated: isGenerated(f.Data),
			})
		}
	})
	return in.goFiles
}

var generatedMarker = []byte("// Code generated ")

func isGenerated(src []byte) bool {
	// Convention (go.dev/s/generatedcode): the marker appears before the
	// package clause. Checking the first 1 KiB is enough in practice.
	n := len(src)
	if n > 1024 {
		n = 1024
	}
	return bytes.Contains(src[:n], generatedMarker) && bytes.Contains(src[:n], []byte("DO NOT EDIT"))
}

// isPkgCall reports whether call is pkgName.fn(...) for any fn in fns.
func isPkgCall(call *ast.CallExpr, pkgName string, fns ...string) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Name != pkgName {
		return "", false
	}
	for _, fn := range fns {
		if sel.Sel.Name == fn {
			return fn, true
		}
	}
	return "", false
}

// lineText returns the trimmed source line (1-based) for snippets.
func lineText(data []byte, line int) string {
	if line <= 0 {
		return ""
	}
	cur := 1
	start := 0
	for i, b := range data {
		if b == '\n' {
			if cur == line {
				return truncate(strings.TrimSpace(string(data[start:i])), 160)
			}
			cur++
			start = i + 1
		}
	}
	if cur == line {
		return truncate(strings.TrimSpace(string(data[start:])), 160)
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
