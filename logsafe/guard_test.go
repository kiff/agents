package logsafe

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// logMethods are slog's calls, which write a log line. A package's Log
// hook (func(msg string, err error)) hands its error on to the one that
// writes it, cmd/lambda's, whose slog call this test reads.
var logMethods = map[string]bool{
	"Debug": true, "Info": true, "Warn": true, "Error": true,
	"DebugContext": true, "InfoContext": true, "WarnContext": true, "ErrorContext": true,
}

// offline are the directories whose code never runs in the service: the
// eval and proof tools, which print to their own CI logs.
var offline = []string{"eval", "cmd/eval", "cmd/evalsuites", "cmd/e2e"}

// TestNoLogLineTakesAnErrorsWords reads every Go file of the service: no
// log call takes an error itself (`err`, `…Err`) or its words (`.Error()`),
// so what an error quotes can't reach a log. An error goes through Attr,
// Why, or, where its source is named, Capped.
func TestNoLogLineTakesAnErrorsWords(t *testing.T) {
	fset := token.NewFileSet()
	root := ".."
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			for _, o := range offline {
				if rel == o {
					return filepath.SkipDir
				}
			}
			if strings.HasPrefix(d.Name(), ".") && rel != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasPrefix(rel, "logsafe/") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := fn.X.(*ast.Ident); ok && (pkg.Name == "http" || pkg.Name == "errors" || pkg.Name == "fmt" || pkg.Name == "t") {
					return true
				}
				name = fn.Sel.Name
			case *ast.Ident:
				name = fn.Name
			}
			if !logMethods[name] {
				return true
			}
			for _, a := range call.Args {
				if words(a) {
					found = append(found, fset.Position(call.Pos()).String())
					break
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Errorf("log calls that take an error's words; use logsafe.Attr, Why or Capped:\n%s", strings.Join(found, "\n"))
	}
}

// words is whether a log argument is an error or its words.
func words(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name == "err" || strings.HasSuffix(x.Name, "Err")
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" && len(x.Args) == 0 {
			return true
		}
	}
	return false
}
