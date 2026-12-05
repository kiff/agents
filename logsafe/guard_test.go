package logsafe

import (
	"bufio"
	"bytes"
	"encoding/json"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// offline are the module's directories whose code never runs in the
// service: the eval and proof tools, which print to their own CI logs.
var offline = []string{"eval", "cmd/eval", "cmd/evalsuites", "cmd/e2e"}

// writers are the packages whose functions and methods write a log line,
// or build what one writes.
var writers = []string{"log/slog", "log"}

// TestNoLogLineTakesAnErrorsWords type-checks every package of the service:
// no argument of any call into log or slog (a writer, lg.With, slog.Any)
// holds, at any depth, an error value (or a struct, pointer, slice or map
// holding one), or a string from an error's method (Error(), an SDK's
// ErrorMessage()), unless through Attr, Why or Panic; a spread argument
// (args...) is read through to everything the file gave it; and no log
// writer is taken as a value. It reads types, so it can't see words already
// copied into a string (msg := err.Error()), a field of an error (it lets a
// refusal's code through, and would let a string field that holds the words
// through just the same), a value typed any that holds an error, a slice a
// function returns, one held in a struct field or filled through a pointer
// by another function, nor a call through an interface of our own with a
// Warn method: review keeps those out.
func TestNoLogLineTakesAnErrorsWords(t *testing.T) {
	root, exports := exportData(t, "./...")
	pkgs := map[string][]string{} // import path: its files
	var list bytes.Buffer
	cmd := exec.Command("go", "list", "-f", "{{.ImportPath}} {{.Dir}} {{join .GoFiles \",\"}}", "./...")
	cmd.Dir, cmd.Stdout, cmd.Stderr = root, &list, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(&list)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 {
			continue
		}
		rel, _ := filepath.Rel(root, f[1])
		if slices.ContainsFunc(offline, func(o string) bool { return rel == o || strings.HasPrefix(rel, o+"/") }) {
			continue
		}
		for _, g := range strings.Split(f[2], ",") {
			pkgs[f[0]] = append(pkgs[f[0]], filepath.Join(f[1], g))
		}
	}
	var found []string
	for path, files := range pkgs {
		found = append(found, leaks(t, root, path, files, exports)...)
	}
	slices.Sort(found)
	if len(found) > 0 {
		t.Errorf("log calls that take an error or its words; use logsafe.Attr, Why or Panic:\n%s", strings.Join(found, "\n"))
	}
}

// TestTheGuardFlagsEachForm runs the guard on testdata/probe: every line
// marked "// flag" is flagged, and no other.
func TestTheGuardFlagsEachForm(t *testing.T) {
	root, exports := exportData(t, "./logsafe", "log")
	file, _ := filepath.Abs("testdata/probe/probe.go")
	got := map[int]bool{}
	for _, f := range leaks(t, root, "probe", []string{file}, exports) {
		var line int
		if _, err := fmtSscan(f, &line); err != nil {
			t.Fatal(f, err)
		}
		got[line] = true
	}
	src, _ := os.ReadFile(file)
	for i, l := range strings.Split(string(src), "\n") {
		if want := strings.Contains(l, "// flag"); want != got[i+1] {
			t.Errorf("line %d (%s): flagged %v, want %v", i+1, strings.TrimSpace(l), got[i+1], want)
		}
	}
}

// fmtSscan reads the line number out of "file:line: …".
func fmtSscan(f string, line *int) (int, error) {
	parts := strings.SplitN(f, ":", 3)
	return 1, json.Unmarshal([]byte(parts[1]), line)
}

// exportData builds the patterns' packages and their dependencies and
// answers where each one's export data is, with the module's root.
func exportData(t *testing.T, patterns ...string) (string, map[string]string) {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", append([]string{"list", "-export", "-deps", "-json=ImportPath,Export"}, patterns...)...)
	cmd.Dir, cmd.Stderr = root, os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	exports := map[string]string{}
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p struct{ ImportPath, Export string }
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		exports[p.ImportPath] = p.Export
	}
	return root, exports
}

// leaks type-checks one package and lists its log calls that take an error
// or its words, as "file:line: call".
func leaks(t *testing.T, root, path string, files []string, exports map[string]string) []string {
	t.Helper()
	fset := token.NewFileSet()
	var parsed []*ast.File
	for _, f := range files {
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, af)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: importer.ForCompiler(fset, "gc", func(p string) (io.ReadCloser, error) {
		if e, ok := exports[p]; ok && e != "" {
			return os.Open(e)
		}
		return nil, os.ErrNotExist
	})}
	if _, err := conf.Check(path, fset, parsed, info); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	errType := types.Universe.Lookup("error").Type().Underlying().(*types.Interface)
	// holdsError is whether a value of t is an error or holds one: in a
	// field, behind a pointer, in a slice, an array or a map (slog prints
	// what's inside).
	var holdsError func(t types.Type, seen map[types.Type]bool) bool
	holdsError = func(t types.Type, seen map[types.Type]bool) bool {
		if t == nil || seen[t] {
			return false
		}
		seen[t] = true
		if types.Implements(t, errType) {
			return true
		}
		switch u := t.Underlying().(type) {
		case *types.Pointer:
			return holdsError(u.Elem(), seen)
		case *types.Slice:
			return holdsError(u.Elem(), seen)
		case *types.Array:
			return holdsError(u.Elem(), seen)
		case *types.Map:
			return holdsError(u.Key(), seen) || holdsError(u.Elem(), seen)
		case *types.Struct:
			for i := range u.NumFields() {
				if holdsError(u.Field(i).Type(), seen) {
					return true
				}
			}
		}
		return false
	}
	isError := func(e ast.Expr) bool {
		tv, ok := info.Types[e]
		return ok && tv.Type != nil && !tv.IsNil() && holdsError(tv.Type, map[types.Type]bool{})
	}
	// isWriter is whether f writes a log line.
	isWriter := func(f *types.Func) bool {
		return f != nil && f.Pkg() != nil && slices.Contains(writers, f.Pkg().Path()) && writes(f.Name())
	}
	// callee is the function a call calls, when it's a named one.
	callee := func(c *ast.CallExpr) *types.Func {
		var id *ast.Ident
		switch fn := c.Fun.(type) {
		case *ast.SelectorExpr:
			id = fn.Sel
		case *ast.Ident:
			id = fn
		}
		if id == nil {
			return nil
		}
		f, _ := info.Uses[id].(*types.Func)
		return f
	}
	var found []string
	for _, file := range parsed {
		rel, _ := filepath.Rel(root, fset.File(file.Pos()).Name())
		// A writer used as a value (warn := lg.Warn) would write lines this
		// check doesn't read: it's flagged where it's taken.
		called := map[*ast.Ident]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				switch fn := c.Fun.(type) {
				case *ast.SelectorExpr:
					called[fn.Sel] = true
				case *ast.Ident:
					called[fn] = true
				}
			}
			return true
		})
		ast.Inspect(file, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && !called[id] {
				if f, ok := info.Uses[id].(*types.Func); ok && isWriter(f) {
					found = append(found, filepath.ToSlash(rel)+":"+itoa(fset.Position(id.Pos()).Line)+": "+f.Name()+" as a value")
				}
			}
			return true
		})
		// What each variable of the file was given (args := []any{…},
		// args = append(args, …), args[i] = …), so that a spread argument
		// (lg.Warn(msg, args...)) is read through to what it holds.
		given := map[types.Object][]ast.Expr{}
		ast.Inspect(file, func(n ast.Node) bool {
			add := func(lhs ast.Expr, rhs ast.Expr) {
				if ix, ok := lhs.(*ast.IndexExpr); ok {
					lhs = ix.X
				}
				if id, ok := lhs.(*ast.Ident); ok {
					if o := info.ObjectOf(id); o != nil {
						given[o] = append(given[o], rhs)
					}
				}
			}
			switch st := n.(type) {
			case *ast.AssignStmt:
				if len(st.Lhs) == len(st.Rhs) {
					for i := range st.Lhs {
						add(st.Lhs[i], st.Rhs[i])
					}
				}
			case *ast.ValueSpec:
				if len(st.Names) == len(st.Values) {
					for i := range st.Names {
						add(st.Names[i], st.Values[i])
					}
				}
			}
			return true
		})
		// leaks is whether an argument holds an error or an error's words.
		var leaks func(a ast.Expr, traced map[types.Object]bool) bool
		leaks = func(a ast.Expr, traced map[types.Object]bool) bool {
			leak := false
			ast.Inspect(a, func(n ast.Node) bool {
				if leak {
					return false
				}
				if c, ok := n.(*ast.CallExpr); ok {
					if f := callee(c); f != nil && f.Pkg() != nil && f.Pkg().Name() == "logsafe" {
						switch f.Name() {
						case "Attr", "Why", "Panic":
							return false
						}
					}
				}
				e, ok := n.(ast.Expr)
				if !ok {
					return true
				}
				if isError(e) {
					leak = true
					return false
				}
				if tv, ok := info.Types[e]; ok && tv.Type != nil && types.Identical(tv.Type, types.Typ[types.Bool]) {
					return false // a yes or no: err != nil, errors.Is(…)
				}
				if sel, ok := e.(*ast.SelectorExpr); ok && isError(sel.X) {
					// A method of an error that answers a string (Error(),
					// an SDK's ErrorMessage()) is its words. A field of an
					// error (a refusal's Why code) is data its type names,
					// read like any other.
					if m, ok := info.Uses[sel.Sel].(*types.Func); ok {
						if r := m.Type().(*types.Signature).Results(); r.Len() == 1 {
							if b, ok := r.At(0).Type().Underlying().(*types.Basic); ok && b.Info()&types.IsString != 0 {
								leak = true
							}
						}
					}
					return false
				}
				if id, ok := e.(*ast.Ident); ok {
					if o, ok := info.Uses[id].(*types.Var); ok && !traced[o] {
						if _, slice := o.Type().Underlying().(*types.Slice); slice {
							traced[o] = true
							for _, v := range given[o] {
								if leaks(v, traced) {
									leak = true
									return false
								}
							}
						}
					}
				}
				return true
			})
			return leak
		}
		// Every call into log or slog is read, not only the ones that
		// write: lg.With(…) carries its attrs onto every later line, and a
		// slog.Any(…) built first is written wherever it goes.
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn := callee(call)
			if fn == nil || fn.Pkg() == nil || !slices.Contains(writers, fn.Pkg().Path()) {
				return true
			}
			for _, a := range call.Args {
				if leaks(a, map[types.Object]bool{}) {
					p := fset.Position(call.Pos())
					found = append(found, filepath.ToSlash(rel)+":"+itoa(p.Line)+": "+fn.Name())
					break
				}
			}
			return true
		})
	}
	return found
}

// writes is whether a log or slog function or method of this name writes
// a line.
func writes(name string) bool {
	switch name {
	case "Debug", "Info", "Warn", "Error", "DebugContext", "InfoContext", "WarnContext", "ErrorContext", "Log", "LogAttrs",
		"Print", "Printf", "Println", "Fatal", "Fatalf", "Fatalln", "Panic", "Panicf", "Panicln", "Output":
		return true
	}
	return false
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
