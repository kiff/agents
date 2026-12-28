package kiffapi_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts/kiffapi/kiffapitest"
)

// Each call that the runtime makes to KIFF is on KIFF's own list of what an agent's key may ask, and the other way round. It's read
// from the code itself, so a call that nobody wrote a test for is found too: one that KIFF refuses would stop whatever needs it.
func TestEachCallToKIFFIsOneItsKeyMayAsk(t *testing.T) {
	listed := map[string]bool{kiffapitest.Shape(kiffapitest.Claim): false}
	for _, r := range kiffapitest.Routes(t) {
		listed[kiffapitest.Shape(r.Route)] = false
	}
	for at, route := range asked(t, "../..") {
		if _, ok := listed[route]; !ok {
			t.Errorf("%s asks KIFF %s, which isn't on KIFF's list of what the runtime's keys may ask", at, route)
		}
		listed[route] = true
	}
	for route, found := range listed {
		if !found {
			t.Errorf("KIFF's list has %s, and nothing here asks it", route)
		}
	}
}

// asked is each route of KIFF's API that the code under root asks, by where: every method that a function names, with every address
// it builds. planque's stand under an account, and the commands that only run our own checks sign in as a person.
func asked(t *testing.T, root string) map[string]string {
	t.Helper()
	routes := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && slices.Contains([]string{"e2e", "testaccount", "kiffapitest", ".git"}, d.Name()) {
			return fs.SkipDir
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, p, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			var methods, paths []string
			ast.Inspect(fn, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SelectorExpr:
					if m, ok := strings.CutPrefix(n.Sel.Name, "Method"); ok && m != "" {
						methods = append(methods, strings.ToUpper(m))
					}
				case ast.Expr:
					if at, ok := address(n); ok {
						paths = append(paths, at)
						return false
					}
				}
				return true
			})
			for _, at := range paths {
				where := filepath.Base(p) + " " + fn.Name.Name
				if len(methods) == 0 {
					t.Errorf("%s: %s is asked with no method that can be read", where, at)
				}
				for _, m := range methods {
					routes[where+" "+m] = m + " " + at
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return routes
}

// address is the route's path that e builds, with {} for each part that isn't written out.
func address(e ast.Expr) (string, bool) {
	built := write(e)
	i := strings.Index(built, "/v1/")
	if i < 0 {
		return "", false
	}
	at, _, _ := strings.Cut(built[i:], "?")
	return at, !strings.HasPrefix(at, "/v1/accounts/")
}

func write(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return write(e.X) + write(e.Y)
		}
	case *ast.BasicLit:
		if s, err := strconv.Unquote(e.Value); err == nil && e.Kind == token.STRING {
			return s
		}
	}
	return "{}"
}
