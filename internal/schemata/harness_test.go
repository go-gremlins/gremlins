//go:build !gremlins

/*
 * Copyright 2026 The Gremlins Authors
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *        http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

// The behaviour harness builds and runs Go programs. The gremlins self-check
// runs a package's tests once per mutant, so .gremlins.yaml leaves it out.

package schemata_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// harness is a fixture built for the behaviour tests: the original, the schema
// with every mutant, and each mutant's plain build, as test binaries. It is
// saved as JSON for the processes `go test -fuzz` starts.
type harness struct {
	// Original and Schema are the binaries without and with the mutants.
	Original, Schema string
	Mutants          []harnessMutant
	// Refused are the mutants the schema has no form for, counted by "Function TYPE".
	Refused map[string]int
	// Calls are the functions the worker can call with random values, in the
	// order of its list.
	Calls []harnessCall
}

// harnessMutant is one mutant: ID switches it on in the schema, and Plain is the
// binary of the source as the engine's Apply mutates it.
type harnessMutant struct {
	ID       int
	Type     mutator.Type
	Function string
	Line     int
	Plain    string
}

func (m harnessMutant) String() string {
	return fmt.Sprintf("id%d_%s_%s_line%d", m.ID, m.Type, m.Function, m.Line)
}

// harnessCall is a function of a fixture, with its type arguments, and the
// functions it calls, itself included.
type harnessCall struct {
	Name    string
	Reaches []string
}

// harnessDirEnv names the directory the fixtures are built in, for the processes
// `go test -fuzz` starts: they use what the first process built.
const harnessDirEnv = "GREMLINS_HARNESS_DIR"

// memoryExit is the exit code of a fixture that reached the memory limit
// testdata/worker_test_go sets.
const memoryExit = 3

func TestMain(m *testing.M) {
	if os.Getenv(harnessDirEnv) != "" {
		code := m.Run()
		workers.close()
		os.Exit(code)
	}
	dir, err := os.MkdirTemp("", "gremlins-harness")
	if err == nil {
		// The go command names an overlaid file by its resolved path, and
		// macOS's TMPDIR is a symlink.
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err == nil {
		err = os.Setenv(harnessDirEnv, dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	workers.close()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// harnesses builds each fixture once for all the tests of this process.
var harnesses = struct {
	sync.Mutex
	built map[string]func() (*harness, error)
}{built: map[string]func() (*harness, error){}}

// harnessOf returns fx's harness, built by the first test that asks.
func harnessOf(t testing.TB, fx fixture) *harness {
	t.Helper()
	harnesses.Lock()
	build, ok := harnesses.built[fx.name]
	if !ok {
		build = sync.OnceValues(func() (*harness, error) { return loadHarness(fx) })
		harnesses.built[fx.name] = build
	}
	harnesses.Unlock()
	h, err := build()
	if err != nil {
		t.Fatalf("fixture %s: %v", fx.name, err)
	}

	return h
}

// loadHarness reads the harness another process built, or builds it.
func loadHarness(fx fixture) (*harness, error) {
	dir := filepath.Join(os.Getenv(harnessDirEnv), fx.name)
	saved := filepath.Join(dir, "harness.json")
	if data, err := os.ReadFile(saved); err == nil { //nolint:gosec // G304: a path under the harness's own directory
		h := &harness{}

		return h, json.Unmarshal(data, h)
	}
	h, err := buildHarness(fx, dir)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}

	return h, os.WriteFile(saved, data, 0o600) //nolint:gosec // G703: under the harness's own directory
}

// buildHarness writes fx as a module under dir and builds its binaries. The
// mutants are those of fx's mutators that the engine finds and its TypeViability
// admits; the plain ones come from their Apply, and the schema from Prepare.
func buildHarness(fx fixture, dir string) (*harness, error) {
	mod := gomodule.GoModule{Name: fx.name, Root: filepath.Join(dir, "module"), CallingDir: "."}
	calls, err := writeFixture(fx, mod.Root)
	if err != nil {
		return nil, err
	}
	for _, mt := range mutator.Types {
		configuration.Set(configuration.MutantTypeEnabledKey(mt), true)
	}
	eng := engine.New(mod, engine.CodeData{}, nil)
	muts, err := eng.Discover()
	if err != nil {
		return nil, err
	}
	muts = slices.DeleteFunc(muts, func(m mutator.Mutator) bool { return !slices.Contains(fx.mutators, m.Type()) })
	h := &harness{Calls: calls, Refused: map[string]int{}, Original: filepath.Join(dir, "original.test")}
	if err := buildTestBinary(mod.Root, h.Original); err != nil {
		return nil, err
	}

	work := filepath.Join(dir, "schema")
	if err := os.Mkdir(work, 0o700); err != nil { //nolint:gosec // G703: under the harness's own directory
		return nil, err
	}
	nullRun := func(_ *schemata.Build, bin, pkgDir string) error { return realNullRun(bin, pkgDir) }
	plan, err := schemata.Prepare(context.Background(), mod, work, "", muts, ownPackage, 5*time.Minute, 0, nullRun)
	if err != nil {
		return nil, err
	}
	for _, n := range plan.Netted {
		if !strings.HasPrefix(n.Reason, schemata.ErrUnsupported.Error()) {
			return nil, fmt.Errorf("%s at %s is not in the schema: %s", n.Mutator.Type(), n.Mutator.Position(), n.Reason)
		}
		h.Refused[n.Mutator.Function()+" "+n.Mutator.Type().String()]++
	}
	if len(plan.Placed) == 0 {
		return nil, errors.New("the schema holds no mutant")
	}
	h.Schema = plan.Build.Binaries[mod.Name]
	if err := sameFuncLines(mod.Root, plan.Build.Src, fx.name+".go"); err != nil {
		return nil, err
	}

	h.Mutants = make([]harnessMutant, len(plan.Placed))
	errs := make([]error, len(plan.Placed))
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i, p := range plan.Placed {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			m := harnessMutant{ID: p.ID, Type: p.Mutator.Type(), Function: p.Mutator.Function(), Line: p.Mutator.Position().Line}
			m.Plain, errs[i] = buildPlain(mod.Root, filepath.Join(dir, strconv.Itoa(p.ID)), p.Mutator)
			h.Mutants[i] = m
		})
	}
	wg.Wait()

	return h, errors.Join(errs...)
}

// writeFixture writes fx's files and the worker into dir, and returns the
// functions the worker can call.
func writeFixture(fx fixture, dir string) ([]harnessCall, error) {
	files := map[string][]byte{}
	for name, from := range map[string]string{
		"go.mod": "go.mod", fx.name + ".go": fx.name + "_go", fx.name + "_test.go": fx.name + "_test_go",
		"worker_test.go": filepath.Join("..", "worker_test_go"),
	} {
		data, err := os.ReadFile(filepath.Join("testdata", fx.name, from)) //nolint:gosec // G304: a testdata fixture of the fixtures table
		if err != nil {
			return nil, err
		}
		files[name] = data
	}
	calls, err := workerCalls(fx, files[fx.name+".go"])
	if err != nil {
		return nil, err
	}
	var list bytes.Buffer
	list.WriteString("var workerFuncs = []any{\n")
	for _, c := range calls {
		fmt.Fprintf(&list, "\t%s,\n", c.Name)
	}
	list.WriteString("}\n")
	files["worker_test.go"] = append(
		bytes.Replace(files["worker_test.go"], []byte("\npackage fixture"), []byte("\npackage "+fx.name), 1), list.Bytes()...)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return nil, err
		}
	}

	return calls, nil
}

// buildPlain builds the test binary of the module at root with m applied, as the
// per-mutant runner does.
func buildPlain(root, dir string, m mutator.Mutator) (string, error) {
	if err := os.Mkdir(dir, 0o700); err != nil { //nolint:gosec // G703: under the harness's own directory
		return "", err
	}
	m.SetWorkdir(root)
	overlay, err := m.Apply(dir)
	if err != nil {
		return "", err
	}
	bin := filepath.Join(dir, "plain.test")
	if err := buildTestBinary(root, bin, "-overlay="+overlay); err != nil {
		return "", fmt.Errorf("%s at %s: %w", m.Type(), m.Position(), err)
	}

	return bin, nil
}

func buildTestBinary(dir, bin string, flags ...string) error {
	args := append([]string{"test", "-c", "-ldflags=-w", "-o", bin}, flags...)
	cmd := exec.Command("go", append(args, ".")...) //nolint:gosec // G204: the harness's own arguments
	cmd.Dir = dir
	cmd.Env = append(withoutMutant(), "GOWORK=off", "GOFLAGS=", "PWD="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build: %w\n%s", err, out)
	}

	return nil
}

// sameFuncLines requires each function of name to end on the same line in the
// directories orig and rewritten, as a stack trace would give it.
func sameFuncLines(orig, rewritten, name string) error {
	want, err := funcLines(filepath.Join(orig, name))
	if err != nil {
		return err
	}
	got, err := funcLines(filepath.Join(rewritten, name))
	if err != nil {
		return err
	}
	if !maps.Equal(got, want) {
		return fmt.Errorf("the schema has functions ending at lines %v, the original at %v", got, want)
	}

	return nil
}

func funcLines(path string) (map[string]int, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	lines := map[string]int{}
	for i, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			lines[fmt.Sprint(i, fn.Name.Name)] = fset.Position(fn.End()).Line
		}
	}

	return lines, nil
}

// workerCalls returns the functions of src, fx's package, that the worker can
// call: those with parameters, each of a type it has values for. A generic one
// is there once for each basic type its constraints admit.
func workerCalls(fx fixture, src []byte) ([]harnessCall, error) {
	fset := token.NewFileSet()
	parsed, info, err := checkPackage(fset, map[string][]byte{fx.name + ".go": src})
	if err != nil {
		return nil, err
	}
	bodies := map[string]*ast.FuncDecl{}
	for _, d := range parsed[0].Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name != "init" {
			bodies[fn.Name.Name] = fn
		}
	}
	for name := range fx.noFuzz {
		if bodies[name] == nil {
			return nil, fmt.Errorf("noFuzz names %s, which the fixture does not have", name)
		}
	}
	var calls []harnessCall
	for _, name := range slices.Sorted(maps.Keys(bodies)) {
		obj, ok := info.Defs[bodies[name].Name].(*types.Func)
		if _, skip := fx.noFuzz[name]; !ok || skip {
			continue
		}
		reaches := map[string]bool{}
		reach(info, bodies, name, reaches)
		for _, targs := range typeArgs(obj.Signature()) {
			calls = append(calls, harnessCall{Name: name + targs, Reaches: slices.Sorted(maps.Keys(reaches))})
		}
	}

	return calls, nil
}

// reach adds to seen the functions of bodies that name's body names, and those
// theirs do.
func reach(info *types.Info, bodies map[string]*ast.FuncDecl, name string, seen map[string]bool) {
	if seen[name] {
		return
	}
	seen[name] = true
	ast.Inspect(bodies[name], func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && bodies[id.Name] != nil && info.Uses[id] == info.Defs[bodies[id.Name].Name] {
			reach(info, bodies, id.Name, seen)
		}

		return true
	})
}

// typeArgs returns the type arguments to call a function of type sig with: "" if
// it has no type parameters, and nothing if the worker has no values for it.
func typeArgs(sig *types.Signature) []string {
	if sig.Params().Len() == 0 || sig.Variadic() {
		return nil
	}
	if sig.TypeParams().Len() == 0 {
		if hasValues(sig.Params()) {
			return []string{""}
		}

		return nil
	}
	var out []string
	for _, kind := range []types.BasicKind{types.Int, types.Uint8, types.Float64, types.String, types.Bool} {
		var targs []types.Type
		var names []string
		for tp := range sig.TypeParams().TypeParams() {
			targ := types.Type(types.Typ[kind])
			if iface, ok := tp.Constraint().Underlying().(*types.Interface); ok && iface.NumEmbeddeds() == 1 {
				if u, ok := iface.EmbeddedType(0).(*types.Union); ok && u.Len() == 1 {
					if _, ok := u.Term(0).Type().(*types.Slice); ok {
						targ = types.NewSlice(targ)
					}
				}
			}
			targs = append(targs, targ)
			names = append(names, targ.String())
		}
		inst, err := types.Instantiate(nil, sig, targs, true)
		if err != nil {
			continue
		}
		if s, ok := inst.(*types.Signature); ok && hasValues(s.Params()) {
			out = append(out, "["+strings.Join(names, ", ")+"]")
		}
	}

	return out
}

// hasValues reports whether the worker has values for every one of params.
func hasValues(params *types.Tuple) bool {
	for p := range params.Variables() {
		if !hasValue(p.Type()) {
			return false
		}
	}

	return true
}

func hasValue(t types.Type) bool {
	switch t := t.Underlying().(type) {
	case *types.Basic:
		return t.Kind() != types.UnsafePointer
	case *types.Slice:
		return hasValue(t.Elem())
	case *types.Array:
		return hasValue(t.Elem())
	case *types.Pointer:
		return hasValue(t.Elem())
	case *types.Map:
		return hasValue(t.Key()) && hasValue(t.Elem())
	case *types.Struct:
		for f := range t.Fields() {
			if !hasValue(f.Type()) {
				return false
			}
		}

		return true
	case *types.Signature:
		return t.Params().Len() == 0 && t.Results().Len() == 1 && hasValue(t.Results().At(0).Type())
	}

	return false
}
