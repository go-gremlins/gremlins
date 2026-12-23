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

package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/procgroup"
)

// equivalence is the check behind --detect-equivalent: it compiles a mutant's
// package with and without the mutant, and compares the code (Trivial Compiler
// Equivalence). Equal code behaves the same whatever a test does, so no test
// can kill the mutant; different code proves nothing.
type equivalence struct {
	execContext execContext
	originals   map[string]*original
	// env is the environment of the go command run in a directory.
	env func(dir string) []string
	// workDir is where the check keeps its files.
	workDir   string
	root      string
	tags      string
	allowance time.Duration
	mu        sync.Mutex
}

// original is what a package compiles to without a mutant.
type original struct {
	// err is why the last compile failed.
	err      error
	got      compiled
	failures int
	done     bool
	mu       sync.Mutex
}

// maxOriginalFailures is how many failed compiles of a package's original turn
// the check off for it. Each may take the whole compile allowance, and every
// worker with a mutant of the package waits.
const maxOriginalFailures = 3

// compiled is a compiled package: its archive in the go command's build cache,
// a path that is new for any change to the source, and the code in it.
type compiled struct {
	archive string
	code    codeHash
}

// codeHash identifies the code of a compiled package.
type codeHash [sha256.Size]byte

// inPlace is a mutant the check can compile: its file with the mutant in it,
// and whether its package's own code says all the mutant does.
type inPlace interface {
	swapped() (string, []byte, error)
	compiledInPlace() bool
}

// proves looks for it with a type assertion, so a changed method would turn
// the check off without a compile error.
var _ inPlace = (*TokenMutator)(nil)

func newEquivalence(m MutantExecutorDealer) *equivalence {
	ex := mutantExecutor{wdDealer: m.wdDealer}

	return &equivalence{
		execContext: m.execContext,
		originals:   map[string]*original{},
		env:         ex.testEnv,
		workDir:     m.wdDealer.WorkDir(),
		root:        m.mod.Root,
		tags:        m.buildTags,
		allowance:   m.compileAllowance,
	}
}

// proves reports whether mut compiles to the code of the original. A nil
// check, one that fails, and a mutant whose package's code does not say all it
// does prove nothing.
func (e *equivalence) proves(ctx context.Context, mut mutator.Mutator) bool {
	if e == nil {
		return false
	}
	m, ok := mut.(inPlace)
	if !ok || !m.compiledInPlace() {
		return false
	}
	same, err := e.sameCode(ctx, mut.Pkg(), m)
	if err != nil && ctx.Err() == nil {
		log.Errorf("detect-equivalent: mutant at %s stays LIVED: %v\n", mut.Position(), err)
	}

	return same && err == nil
}

func (e *equivalence) sameCode(ctx context.Context, pkg string, m inPlace) (bool, error) {
	want, err := e.original(ctx, pkg)
	if err != nil {
		return false, err
	}
	filename, src, err := m.swapped()
	if err != nil {
		return false, err
	}
	// Absolute, as the go command runs in the module root. Only the directory
	// MkdirTemp made is removed.
	workDir, err := filepath.Abs(e.workDir)
	if err != nil {
		return false, err
	}
	dir, err := os.MkdirTemp(workDir, "equivalent-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	mutated := filepath.Join(dir, filepath.Base(filename))
	if err := os.WriteFile(mutated, src, 0o600); err != nil {
		return false, err
	}
	overlay, err := writeOverlay(dir, map[string]string{filename: mutated})
	if err != nil {
		return false, err
	}
	got, err := e.compile(ctx, pkg, overlay)
	if err != nil {
		return false, err
	}
	if got.archive == want.archive {
		return false, errMutantNotCompiled
	}

	return got.code == want.code, nil
}

// original compiles pkg as it is, once per run. A compile that failed, on a
// busy machine say, is tried again for the next mutant, up to
// maxOriginalFailures times.
func (e *equivalence) original(ctx context.Context, pkg string) (compiled, error) {
	e.mu.Lock()
	o, ok := e.originals[pkg]
	if !ok {
		o = &original{}
		e.originals[pkg] = o
	}
	e.mu.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.done {
		return o.got, nil
	}
	if o.failures == maxOriginalFailures {
		return compiled{}, fmt.Errorf("gave up after %d failed compiles of the original: %w", o.failures, o.err)
	}
	got, err := e.compile(ctx, pkg, "")
	if err != nil {
		o.err = err
		o.failures++

		return compiled{}, err
	}
	o.got, o.done = got, true

	return got, nil
}

// compile compiles pkg, with overlay when there is one.
func (e *equivalence) compile(ctx context.Context, pkg, overlay string) (compiled, error) {
	ctx, cancel := context.WithTimeout(ctx, e.allowance)
	defer cancel()
	root, err := filepath.Abs(e.root)
	if err != nil {
		return compiled{}, err
	}
	// Unlike go build, go list -export leaves a main package's archive
	// unlinked, and says where it is.
	// Coverage is off as in schemata.NoCoverage, but go list has no -coverprofile.
	args := []string{"list", "-export", "-coverpkg=", "-cover=false", "-f", "{{.Export}}"}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}
	if e.tags != "" {
		args = append(args, "-tags", e.tags)
	}
	cmd := e.execContext(ctx, "go", append(args, pkg)...)
	cmd.Dir = root
	cmd.Env = append(cmd.Env, e.env(root)...)
	var stdout bytes.Buffer
	stderr := &outputScanner{}
	cmd.Stdout, cmd.Stderr = &stdout, stderr
	cmd.WaitDelay = binaryWaitDelay
	procgroup.Setup(cmd)
	if _, err := run(ctx, cmd, 0); err != nil {
		return compiled{}, fmt.Errorf("compiling %s: %w: %s", pkg, err, stderr.outputHead())
	}
	path := strings.TrimSpace(stdout.String())
	archive, err := os.ReadFile(path) //nolint:gosec // the go command names the file
	if err != nil {
		return compiled{}, fmt.Errorf("reading the compiled %s: %w", pkg, err)
	}
	code, err := archiveCode(archive)
	if err != nil {
		return compiled{}, fmt.Errorf("reading the compiled %s: %w", pkg, err)
	}

	return compiled{archive: path, code: code}, nil
}

// The parts of a compiled package's archive, as cmd/internal/archive and
// cmd/internal/goobj define them.
const (
	archiveMagic    = "!<arch>\n"
	entryHeaderSize = 60
	entryNameSize   = 16
	entrySizeStart  = 48
	entrySizeEnd    = 58
	// exportEntry holds what importers read: the source of the functions they
	// may inline, among others, which differs with any edit.
	exportEntry = "__.PKGDEF"
	// objectPrefix starts a Go object's text header, which holds the build ID
	// and ends with objectHeaderEnd.
	objectPrefix    = "go object "
	objectHeaderEnd = "\n!\n"
	// An object starts with goobj's magic, "\x00go120ld" since Go 1.20, and a
	// fingerprint of the export data.
	objectMagicStart = "\x00go1"
	objectMagicEnd   = "ld"
	objectMagicSize  = 8
	fingerprintSize  = 8
)

var errUnknownArchive = errors.New("not an archive this version of Gremlins can read")

// errMutantNotCompiled is an overlay the go command did not apply: comparing
// the original with itself would prove any mutant equivalent.
var errMutantNotCompiled = errors.New("the go command compiled the original in place of the mutant")

// archiveCode hashes the objects of a package archive, leaving out what
// differs between two builds of the same code: the build ID, the export data
// and its fingerprint. Line numbers and debug information stay in.
func archiveCode(archive []byte) (codeHash, error) {
	rest, ok := bytes.CutPrefix(archive, []byte(archiveMagic))
	if !ok {
		return codeHash{}, errUnknownArchive
	}
	h := sha256.New()
	found := false
	for len(rest) > 0 {
		if len(rest) < entryHeaderSize {
			return codeHash{}, errUnknownArchive
		}
		name := strings.TrimSpace(string(rest[:entryNameSize]))
		size, err := strconv.Atoi(strings.TrimSpace(string(rest[entrySizeStart:entrySizeEnd])))
		rest = rest[entryHeaderSize:]
		if err != nil || size < 0 || size > len(rest) {
			return codeHash{}, errUnknownArchive
		}
		entry := rest[:size]
		// Entries start at even offsets.
		rest = rest[min(size+size%2, len(rest)):]
		if name == exportEntry {
			continue
		}
		if bytes.HasPrefix(entry, []byte(objectPrefix)) {
			_, object, _ := bytes.Cut(entry, []byte(objectHeaderEnd))
			if !isObject(object) {
				return codeHash{}, errUnknownArchive
			}
			entry = object[objectMagicSize+fingerprintSize:]
			found = true
		}
		_, _ = fmt.Fprintf(h, "%s %d\n", name, len(entry))
		_, _ = h.Write(entry)
	}
	if !found {
		return codeHash{}, errUnknownArchive
	}

	return codeHash(h.Sum(nil)), nil
}

// isObject reports whether b starts with goobj's magic and a fingerprint.
func isObject(b []byte) bool {
	return len(b) >= objectMagicSize+fingerprintSize &&
		bytes.HasPrefix(b, []byte(objectMagicStart)) &&
		bytes.HasSuffix(b[:objectMagicSize], []byte(objectMagicEnd))
}
