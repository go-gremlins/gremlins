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

// Package cache stores the verdict of a mutant under a key derived from the
// content of everything that verdict can depend on, so a later run over the
// same content reuses it instead of running the mutant's tests again.
//
// The key holds the gremlins binary, the toolchain, the environment the test
// binaries inherit, a salt, the build tags and -cpu, the tested package and
// the tests -run selects, the mutation (the overlay's files), and the content
// of the tested package's `go list -deps -test` closure. A package outside the
// module contributes its build files and its module's go.mod; one inside it
// every file of its directory tree, up to a nested module, so what an
// initialiser or a TestMain reads there is covered, and every file it embeds.
// Another package's test files are left out. go.mod, go.sum,
// vendor/modules.txt and any go.work complete it.
//
// What the tests themselves read is recorded by -test.testlogfile, the log go
// test's own result cache reads: an entry holds a digest of every file the
// tests opened or stat-ed and every variable they read, and a lookup misses on
// any difference. An entry with an input outside the module, named by its
// absolute path, is valid only in the checkout that stored it, and no entry is
// stored when an input changed after the run began. LIVED is stored, as go
// test's own cache keeps passing runs, and KILLED only once --confirm-kills
// saw every rerun kill it too, both only from a binary that wrote its
// -test.memprofile, which testing.M does after closing the log.
// Anything that does not validate is a miss, never an error.
package cache

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// schema names the layout of a key and an entry. A change to either changes it.
const schema = "gremlins-verdict-cache/v1"

// testlogHeader is the first line of a -test.testlogfile log.
const testlogHeader = "# test log"

// How an entry records a path: its content was read, or only its metadata.
const (
	opOpen = "open"
	opStat = "stat"
)

// toolchainEnv is the Go environment that changes what a test binary is, and
// the caches whose content it fixes.
var toolchainEnv = []string{
	"GOVERSION", "GOROOT", "GOOS", "GOARCH", "GOAMD64", "GOARM", "GOARM64", "GO386", "GOMIPS", "GOMIPS64",
	"GOPPC64", "GORISCV64", "GOWASM", "GOFIPS140", "GOEXPERIMENT", "GOFLAGS", "GOWORK",
	"CGO_ENABLED", "CC", "CXX", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_LDFLAGS",
	"GOMODCACHE", "GOCACHE",
}

// unkeyedEnv are left out of the key and of a lookup's comparison, whatever
// --cache-env-ignore says: the shell's bookkeeping, and what gremlins sets for
// each run itself.
var unkeyedEnv = []string{"PWD", "OLDPWD", "SHLVL", "_", "GOTMPDIR"}

// keyInputs is everything a key is derived from.
type keyInputs struct {
	Schema    string
	Gremlins  string
	Toolchain string
	Env       string
	Salt      string
	Tags      string
	TestCPU   int
	Package   string
	Tests     []string
	Closure   string
	Mutation  string
}

// input is one file a test touched: relative to the module root inside it,
// absolute outside it, and what was found there.
type input struct {
	Op     string `json:"op"`
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

// envInput is one variable a test read. Its value is stored as a digest.
type envInput struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type entry struct {
	Schema string `json:"schema"`
	Key    string `json:"key"`
	Status string `json:"status"`
	// Root is the module root when an input outside it is recorded by its
	// absolute path: another checkout of the module would read another file.
	Root   string     `json:"root,omitempty"`
	Inputs []input    `json:"inputs"`
	Env    []envInput `json:"env"`
	// KilledBy names the tests that failed against a KILLED mutant.
	KilledBy []string `json:"killed_by,omitempty"`
}

// Verdict is a stored verdict: the mutant's status and, for a kill, the tests
// that failed.
type Verdict struct {
	KilledBy []string
	Status   mutator.Status
}

// Evidence is what a finished test run tells the cache about its verdict.
type Evidence struct {
	// Testlog is the -test.testlogfile the binary wrote.
	Testlog string
	// Env is the environment the test binary was given.
	Env []string
	// LogComplete is true when the binary wrote its -test.memprofile, which
	// it does only after closing the test log.
	LogComplete bool
	// ExitedZero is true when go test exited 0.
	ExitedZero bool
	// Confirmed is true when --confirm-kills ran a KILLED mutant's tests again
	// and every rerun killed it too.
	Confirmed bool
	// Started is when the test run began; an input modified after it was
	// read by the run at content the cache can no longer see.
	Started time.Time
	// KilledBy names the tests that failed, for a KILLED verdict.
	KilledBy []string
}

// Options configures New.
type Options struct {
	// Dir is where entries are kept, and ModRoot the module under test.
	Dir     string
	ModRoot string
	// Scratch is gremlins' own working directory; nothing under it is an input.
	Scratch string
	// Salt is entered into every key, for what gremlins cannot see.
	Salt string
	// Tags and TestCPU are the test command's -tags and -cpu.
	Tags    string
	TestCPU int
	// Env is the environment every test binary inherits, and EnvIgnore the
	// names, or prefixes ending in '*', left out of the key and of a lookup.
	Env       []string
	EnvIgnore []string
}

// Cache is a verdict cache rooted at a directory.
type Cache struct {
	closures map[string]closure
	dir      string
	base     keyInputs
	// modRoots, scratch and notInputs are directories in their literal and
	// resolved forms; the key fixes the content of notInputs.
	modRoots  []string
	scratch   []string
	notInputs []string
	// envIgnore names the variables left out of the key, which a lookup does
	// not compare either.
	envIgnore []string
	gowork    string
	hits      atomic.Int64
	stores    atomic.Int64
	mu        sync.Mutex
}

type closure struct {
	err    error
	dir    string
	digest string
	files  []closureFile
}

// unchanged reports whether the module still holds what the closure's digest
// was taken from.
func (cl closure) unchanged() bool {
	d, err := closureDigest(cl.files)

	// A closure that failed has no digest, so it matches nothing.
	return err == nil && d == cl.digest
}

// closureFile is one file of a closure: its name in the digest, by import
// path, and where it is.
type closureFile struct {
	name, path string
}

// New returns a Cache. It fails when the toolchain or the gremlins binary
// cannot be identified, since a key without them could not tell two apart.
func New(o Options) (*Cache, error) {
	exe, err := os.Executable()
	self := ""
	if err == nil {
		self, err = fileDigest(exe)
	}
	var toolchain []byte
	if err == nil {
		//nolint:gosec // the go command with a fixed argument list
		cmd := exec.Command("go", append([]string{"env", "-json"}, toolchainEnv...)...)
		cmd.Dir = o.ModRoot
		toolchain, err = cmd.Output()
	}
	if err == nil {
		err = os.MkdirAll(o.Dir, 0o750)
	}
	if err != nil {
		return nil, err
	}
	// go env -json prints an object of strings.
	var tc map[string]string
	_ = json.Unmarshal(toolchain, &tc)
	var notInputs []string
	for _, d := range []string{tc["GOROOT"], tc["GOMODCACHE"], tc["GOCACHE"]} {
		if d != "" {
			notInputs = append(notInputs, pathForms(d)...)
		}
	}
	// Where the caches are does not change what a test binary is.
	delete(tc, "GOMODCACHE")
	delete(tc, "GOCACHE")
	toolchain, _ = json.Marshal(tc)
	ignore := slices.Concat(unkeyedEnv, o.EnvIgnore)
	c := &Cache{
		dir: o.Dir,
		base: keyInputs{
			Schema:    schema,
			Gremlins:  self,
			Toolchain: digest(toolchain),
			Env:       envKey(o.Env, ignore),
			Salt:      o.Salt,
			Tags:      o.Tags,
			TestCPU:   o.TestCPU,
		},
		modRoots:  pathForms(o.ModRoot),
		scratch:   pathForms(o.Scratch),
		notInputs: notInputs,
		envIgnore: ignore,
		closures:  map[string]closure{},
	}
	if tc["GOWORK"] != "off" {
		c.gowork = tc["GOWORK"]
	}

	return c, nil
}

// envKey digests every variable of env that ignore does not name: what an
// initialiser, a TestMain or the runtime reads leaves no trace in a test log.
func envKey(env, ignore []string) string {
	vals := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && !envIgnored(k, ignore) {
			vals[k] = v
		}
	}
	var b strings.Builder
	for _, n := range slices.Sorted(maps.Keys(vals)) {
		fmt.Fprintf(&b, "%s %s\n", n, digest([]byte(vals[n])))
	}

	return digest([]byte(b.String()))
}

func envIgnored(name string, ignore []string) bool {
	for _, p := range ignore {
		if prefix, ok := strings.CutSuffix(p, "*"); (ok && strings.HasPrefix(name, prefix)) || p == name {
			return true
		}
	}

	return false
}

// Hits is the number of verdicts served from the cache so far.
func (c *Cache) Hits() int64 { return c.hits.Load() }

// Stores is the number of verdicts written to the cache so far.
func (c *Cache) Stores() int64 { return c.stores.Load() }

// Key derives the key of a mutant whose verdict comes from the tests of pkg
// that -run selects (all of them when tests is empty), with the mutation laid
// over the module by the go command overlay file at overlay.
func (c *Cache) Key(pkg string, tests []string, overlay string) (string, error) {
	cl := c.closure(pkg)
	if cl.err != nil {
		return "", cl.err
	}
	mutation, err := c.overlayDigest(overlay)
	if err != nil {
		return "", err
	}
	k := c.base
	k.Package = pkg
	k.Tests = tests
	k.Closure = cl.digest
	k.Mutation = mutation
	// A struct of strings and ints always marshals.
	b, _ := json.Marshal(k)

	return digest(b), nil
}

// overlayDigest digests each file the overlay replaces, named relative to the
// module, with the content that replaces it.
func (c *Cache) overlayDigest(overlay string) (string, error) {
	//nolint:gosec // the overlay gremlins itself wrote
	data, err := os.ReadFile(overlay)
	if err != nil {
		return "", err
	}
	var o struct{ Replace map[string]string }
	if err := json.Unmarshal(data, &o); err != nil {
		return "", fmt.Errorf("%s: %w", overlay, err)
	}
	var b strings.Builder
	for _, file := range slices.Sorted(maps.Keys(o.Replace)) {
		d, err := fileDigest(o.Replace[file])
		if err != nil {
			return "", err
		}
		name, _ := c.inputPath(file)
		fmt.Fprintf(&b, "%s %s\n", name, d)
	}

	return digest([]byte(b.String())), nil
}

// Lookup returns the stored verdict for key when its entry validates against
// the module as it is now and env, the environment the test binary would get.
func (c *Cache) Lookup(key string, env []string) (Verdict, bool) {
	raw, err := os.ReadFile(c.path(key))
	if err != nil {
		return Verdict{}, false
	}
	var e entry
	if err := json.Unmarshal(raw, &e); err != nil || e.Schema != schema || e.Key != key {
		return Verdict{}, false
	}
	status, ok := storedStatus(e.Status)
	if !ok || (e.Root != "" && e.Root != c.root()) {
		return Verdict{}, false
	}
	for _, in := range e.Inputs {
		if inputDigest(in.Op, c.absPath(in.Path)) != in.Digest {
			return Verdict{}, false
		}
	}
	for _, v := range e.Env {
		if !envIgnored(v.Name, c.envIgnore) && envDigest(env, v.Name) != v.Digest {
			return Verdict{}, false
		}
	}
	c.hits.Add(1)

	return Verdict{Status: status, KilledBy: e.KilledBy}, true
}

// storedStatus maps an entry's status back, accepting only the one Store writes.
func storedStatus(s string) (mutator.Status, bool) {
	for _, st := range []mutator.Status{mutator.Lived, mutator.Killed} {
		if st.String() == s {
			return st, true
		}
	}

	return 0, false
}

// Store records status for key, a key of pkg, when ev proves it, and reports
// whether it did. Both need a complete test log. LIVED needs a go test that
// exited 0, like go test's own cache. KILLED needs one that did not, and
// --confirm-kills to have seen every rerun kill it too: one flaky failure
// would otherwise be served as a kill until the key changed.
func (c *Cache) Store(key, pkg string, status mutator.Status, ev Evidence) (bool, error) {
	passed := status == mutator.Lived && ev.ExitedZero
	confirmedKill := status == mutator.Killed && !ev.ExitedZero && ev.Confirmed
	if !passed && !confirmedKill || !ev.LogComplete {
		return false, nil
	}
	// A module edited during the run must not credit its new content with a
	// verdict reached on the old.
	cl := c.closure(pkg)
	if !cl.unchanged() {
		return false, nil
	}
	inputs, env, ok := c.runtimeInputs(ev, cl.dir)
	if !ok || c.changedSince(inputs, ev.Started) {
		return false, nil
	}
	e := entry{Schema: schema, Key: key, Status: status.String(), Inputs: inputs, Env: env, KilledBy: ev.KilledBy}
	if slices.ContainsFunc(inputs, func(in input) bool { return filepath.IsAbs(filepath.FromSlash(in.Path)) }) {
		e.Root = c.root()
	}
	// Strings and slices of them always marshal.
	b, _ := json.Marshal(e)
	if err := writeAtomic(c.path(key), b); err != nil {
		return false, err
	}
	c.stores.Add(1)

	return true, nil
}

// changedSince reports whether any input was modified after started: its
// digest, taken now, would not be the content the run read.
func (c *Cache) changedSince(inputs []input, started time.Time) bool {
	for _, in := range inputs {
		if info, err := os.Stat(c.absPath(in.Path)); err == nil && info.ModTime().After(started) {
			return true
		}
	}

	return false
}

// root is the module root, its symbolic links resolved.
func (c *Cache) root() string {
	return c.modRoots[len(c.modRoots)-1]
}

// runtimeInputs reads the test log into the inputs an entry records. pkgDir
// is where the test binary started. It reports false for a malformed log.
func (c *Cache) runtimeInputs(ev Evidence, pkgDir string) ([]input, []envInput, bool) {
	f, err := os.Open(ev.Testlog)
	if err != nil {
		return nil, nil, false
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	if !sc.Scan() || sc.Text() != testlogHeader {
		return nil, nil, false
	}
	paths := map[input]bool{}
	names := map[string]bool{}
	pwd := pkgDir
	for sc.Scan() {
		op, name, ok := strings.Cut(sc.Text(), " ")
		switch {
		case !ok:
			return nil, nil, false
		case op == "getenv":
			names[name] = true

			continue
		case op != opOpen && op != opStat && op != "chdir":
			return nil, nil, false
		}
		abs := name
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(pwd, abs)
		}
		if op == "chdir" {
			pwd, op = abs, opStat
		}
		if p, ok := c.inputPath(abs); ok {
			paths[input{Op: op, Path: p}] = true
		}
	}
	if sc.Err() != nil {
		return nil, nil, false
	}

	inputs := make([]input, 0, len(paths))
	for in := range paths {
		in.Digest = inputDigest(in.Op, c.absPath(in.Path))
		inputs = append(inputs, in)
	}
	slices.SortFunc(inputs, func(a, b input) int { return strings.Compare(a.Path+"\x00"+a.Op, b.Path+"\x00"+b.Op) })
	env := make([]envInput, 0, len(names))
	for n := range names {
		env = append(env, envInput{Name: n, Digest: envDigest(ev.Env, n)})
	}
	slices.SortFunc(env, func(a, b envInput) int { return strings.Compare(a.Name, b.Name) })

	return inputs, env, true
}

// inputPath names the input at abs: relative to the module inside it, in any
// of its forms; nothing under a directory the key fixes or under gremlins'
// scratch directory; abs resolved otherwise.
func (c *Cache) inputPath(abs string) (string, bool) {
	if rel, ok := relUnder(c.modRoots, abs); ok {
		return filepath.ToSlash(rel), true
	}
	if _, ok := relUnder(slices.Concat(c.notInputs, c.scratch), abs); ok {
		return "", false
	}
	forms := pathForms(abs)

	return forms[len(forms)-1], true
}

// absPath is where an input's path lies now.
func (c *Cache) absPath(p string) string {
	p = filepath.FromSlash(p)
	if filepath.IsAbs(p) {
		return p
	}

	return filepath.Join(c.modRoots[0], p)
}

// relUnder reports whether p, in any of its forms, lies under one of roots,
// and p relative to that root.
func relUnder(roots []string, p string) (string, bool) {
	forms := pathForms(p)
	for _, root := range roots {
		for _, f := range forms {
			rel, err := filepath.Rel(root, f)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return rel, true
			}
		}
	}

	return "", false
}

// pathForms is p cleaned and, when it differs, p with its symbolic links
// resolved, through its nearest existing parent. The resolved form is last.
func pathForms(p string) []string {
	p = filepath.Clean(p)
	for dir, rest := p, ""; ; dir = filepath.Dir(dir) {
		r, err := filepath.EvalSymlinks(dir)
		if err != nil && filepath.Dir(dir) != dir {
			rest = filepath.Join(filepath.Base(dir), rest)

			continue
		}
		if resolved := filepath.Join(r, rest); err == nil && resolved != p {
			return []string{p, resolved}
		}

		return []string{p}
	}
}

// inputDigest describes what a test finds at p: an open file's content, an
// open directory's listing, a stat's kind, size and permissions. A missing
// path and a file that is not regular are values of their own, so a device is
// never read.
func inputDigest(op, p string) string {
	info, err := os.Stat(p)
	if err != nil {
		return "missing"
	}
	switch {
	case info.IsDir() && op == opStat:
		return fmt.Sprintf("dir %v", info.Mode())
	case info.IsDir():
		entries, err := os.ReadDir(p)
		if err != nil {
			return "unreadable"
		}
		var b strings.Builder
		for _, e := range entries {
			fmt.Fprintf(&b, "%s %v\n", e.Name(), e.Type())
		}

		return "dir " + digest([]byte(b.String()))
	case !info.Mode().IsRegular():
		return fmt.Sprintf("special %v", info.Mode())
	case op == opStat:
		return fmt.Sprintf("file %d %v", info.Size(), info.Mode())
	}
	d, err := fileDigest(p)
	if err != nil {
		return "unreadable"
	}

	return "file " + d
}

// envDigest is the digest of name's value in env, the last assignment
// winning; an unset variable is a value of its own.
func envDigest(env []string, name string) string {
	val, set := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			val, set = v, true
		}
	}
	if !set {
		return "unset"
	}

	return digest([]byte(val))
}

// listedPackage is the part of `go list -json` the closure reads.
type listedPackage struct {
	ImportPath string
	Dir        string
	Standard   bool

	GoFiles, CgoFiles, CFiles, CXXFiles, MFiles, HFiles, FFiles, SFiles []string
	SwigFiles, SwigCXXFiles, SysoFiles, EmbedFiles                      []string

	Module *struct{ Path, GoMod string }
}

const listFields = "ImportPath,Dir,Standard,GoFiles,CgoFiles,CFiles,CXXFiles,MFiles,HFiles,FFiles,SFiles,SwigFiles,SwigCXXFiles,SysoFiles,EmbedFiles,Module"

// closure lists and digests pkg's closure once per run.
func (c *Cache) closure(pkg string) closure {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl, ok := c.closures[pkg]; ok {
		return cl
	}
	var cl closure
	cl.dir, cl.files, cl.err = c.listClosure(pkg)
	if cl.err == nil {
		cl.digest, cl.err = closureDigest(cl.files)
	}
	c.closures[pkg] = cl

	return cl
}

// listClosure returns pkg's directory and the files of its `go test`
// dependency closure, each named by its package's import path so that the
// same content at another path gives the same key.
func (c *Cache) listClosure(pkg string) (string, []closureFile, error) {
	args := []string{"list", "-deps", "-test", "-json=" + listFields}
	if c.base.Tags != "" {
		args = append(args, "-tags", c.base.Tags)
	}
	//nolint:gosec // the go command with the package under test
	cmd := exec.Command("go", append(args, pkg)...)
	cmd.Dir = c.modRoots[0]
	out, err := cmd.Output()
	var listed []listedPackage
	for dec := json.NewDecoder(bytes.NewReader(out)); err == nil; {
		var p listedPackage
		if err = dec.Decode(&p); err == nil {
			listed = append(listed, p)
		}
	}
	if !errors.Is(err, io.EOF) {
		return "", nil, fmt.Errorf("go list %s: %w", pkg, err)
	}
	i := slices.IndexFunc(listed, func(p listedPackage) bool { return p.ImportPath == pkg })
	if i < 0 {
		return "", nil, fmt.Errorf("go list %s: the package itself is not listed", pkg)
	}
	pkgDir := listed[i].Dir

	files := map[string]string{}
	for _, p := range listed {
		if p.Standard {
			continue
		}
		name, _, _ := strings.Cut(p.ImportPath, " ")
		_, inModule := relUnder(c.modRoots, p.Dir)
		if !inModule {
			// Another module's go.mod sets the language version its code is
			// compiled with. One vendored by a workspace has none.
			if p.Module != nil {
				files["gomod/"+p.Module.Path] = p.Module.GoMod
			}
			for _, f := range slices.Concat(p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles,
				p.FFiles, p.SFiles, p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles) {
				// An absolute path is one the go command generated, such as the
				// test main; it follows from the files listed beside it.
				if !filepath.IsAbs(f) {
					files[name+"/"+f] = filepath.Join(p.Dir, f)
				}
			}

			continue
		}
		tree, err := packageTree(p.Dir, p.Dir == pkgDir)
		if err != nil {
			return "", nil, err
		}
		// The tree leaves out hidden directories, which //go:embed can still
		// reach by name or through all:. The package's test variants list
		// what its tests embed.
		for _, f := range slices.Concat(tree, p.EmbedFiles) {
			files[name+"/"+filepath.ToSlash(f)] = filepath.Join(p.Dir, f)
		}
	}
	// vendor/modules.txt holds the go line of each vendored module.
	for _, f := range []string{"go.mod", "go.sum", "vendor/modules.txt"} {
		files["module/"+f] = filepath.Join(c.modRoots[0], filepath.FromSlash(f))
	}
	if c.gowork != "" {
		files["workspace/go.work"] = c.gowork
		files["workspace/go.work.sum"] = c.gowork + ".sum"
	}

	list := make([]closureFile, 0, len(files))
	for _, name := range slices.Sorted(maps.Keys(files)) {
		list = append(list, closureFile{name: name, path: files[name]})
	}

	return pkgDir, list, nil
}

// packageTree lists, relative to dir, every regular file of dir's tree up to
// a nested module, leaving out hidden directories, and test files unless
// withTests is set.
func packageTree(dir string, withTests bool) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == dir {
				return nil
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil || strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}

			return nil
		}
		if !d.Type().IsRegular() || (!withTests && strings.HasSuffix(d.Name(), "_test.go")) {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, rel)

		return nil
	})

	return out, err
}

// closureDigest hashes the content of files, a missing one included.
func closureDigest(files []closureFile) (string, error) {
	var b strings.Builder
	for _, f := range files {
		d, err := fileDigest(f.path)
		if errors.Is(err, fs.ErrNotExist) {
			d = "missing"
		} else if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%s %s\n", f.name, d)
	}

	return digest([]byte(b.String())), nil
}

func (c *Cache) path(key string) string {
	return filepath.Join(c.dir, key[:2], key+".json")
}

// writeAtomic writes through a temporary file, so a reader never sees half an entry.
func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".entry-*")
	if err != nil {
		return err
	}
	_ = tmp.Close()
	if err = os.WriteFile(tmp.Name(), data, 0o600); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}

	return err
}

func digest(b []byte) string {
	s := sha256.Sum256(b)

	return hex.EncodeToString(s[:])
}

func fileDigest(path string) (string, error) {
	//nolint:gosec // paths come from go list, the test log and the module tree
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}
