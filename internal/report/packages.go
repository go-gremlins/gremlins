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

package report

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cast"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

const (
	efficacyKey = "efficacy"
	coverageKey = "mutant-coverage"
	subtree     = "/..."
)

// packageFloor is one key of the packages map: the thresholds it sets, nil
// where it leaves the run-wide one.
type packageFloor struct {
	efficacy *float64
	coverage *float64
	key      string
	// path is the key's import path, lower case and without "/...".
	path    string
	subtree bool
}

// matches reports whether the floor's key reaches the import path pkg.
func (f packageFloor) matches(pkg string) bool {
	pkg = strings.ToLower(pkg)
	if pkg == f.path {
		return true
	}

	return f.subtree && strings.HasPrefix(pkg, f.path+"/")
}

// moreSpecific reports whether f wins over g, both matching one package: an
// exact key, then the subtree inside the other.
func (f packageFloor) moreSpecific(g packageFloor) bool {
	if f.subtree != g.subtree {
		return !f.subtree
	}

	return strings.HasPrefix(f.path, g.path+"/")
}

// packageFloors reads the packages map, sorted by key.
func packageFloors() ([]packageFloor, error) {
	v := configuration.Get[any](configuration.UnleashThresholdPackagesKey)
	if v == nil {
		return nil, nil
	}
	raw, err := cast.ToStringMapE(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", configuration.UnleashThresholdPackagesKey, err)
	}
	floors := make([]packageFloor, 0, len(raw))
	for key, v := range raw {
		f, err := parseFloor(key, v)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", configuration.UnleashThresholdPackagesKey, key, err)
		}
		floors = append(floors, f)
	}
	slices.SortFunc(floors, func(a, b packageFloor) int { return strings.Compare(a.key, b.key) })

	return floors, nil
}

func parseFloor(key string, v any) (packageFloor, error) {
	f := packageFloor{key: key, path: strings.ToLower(key)}
	if p, ok := strings.CutSuffix(f.path, subtree); ok {
		f.path, f.subtree = p, true
	}
	if v == nil {
		return f, nil
	}
	values, err := cast.ToStringMapE(v)
	if err != nil {
		return f, fmt.Errorf("want %s and %s overrides, got %v", efficacyKey, coverageKey, v)
	}
	for k, val := range values {
		if k != efficacyKey && k != coverageKey {
			return f, fmt.Errorf("unknown key %q, want %s or %s", k, efficacyKey, coverageKey)
		}
		n, err := cast.ToFloat64E(val)
		if err != nil {
			return f, fmt.Errorf("%s: %q is not a number", k, fmt.Sprint(val))
		}
		if !inPercentRange(n) {
			return f, fmt.Errorf("%s: %v is not between 0 and 100", k, val)
		}
		if k == efficacyKey {
			f.efficacy = &n
		} else {
			f.coverage = &n
		}
	}

	return f, nil
}

// inPercentRange is written positively so NaN, for which every comparison is
// false, is out of range.
func inPercentRange(n float64) bool { return n >= 0 && n <= 100 }

// runThresholds reads the run-wide thresholds, failing on a value that is not
// a number between 0 and 100. An unset one is 0, which no score is below.
func runThresholds() (float64, float64, error) {
	efficacy, err := runThreshold(configuration.UnleashThresholdEfficacyKey)
	if err != nil {
		return 0, 0, err
	}
	coverage, err := runThreshold(configuration.UnleashThresholdMCoverageKey)
	if err != nil {
		return 0, 0, err
	}

	return efficacy, coverage, nil
}

func runThreshold(key string) (float64, error) {
	v := configuration.Get[any](key)
	n, err := cast.ToFloat64E(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a number", key, fmt.Sprint(v))
	}
	if !inPercentRange(n) {
		return 0, fmt.Errorf("%s: %v is not between 0 and 100", key, v)
	}

	return n, nil
}

func minMutants() (int, error) {
	v := configuration.Get[any](configuration.UnleashThresholdMinMutantsKey)
	n, err := cast.ToIntE(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a count of mutants", configuration.UnleashThresholdMinMutantsKey, fmt.Sprint(v))
	}
	if n < 0 {
		return 0, fmt.Errorf("%s: %d is not a count of mutants", configuration.UnleashThresholdMinMutantsKey, n)
	}

	return n, nil
}

// CheckThresholds reads the run-wide and per-package thresholds and fails when
// one is invalid or a key matches no package of the module at root. A run that
// does not reach a key's packages only skips it, so the whole module is read.
func CheckThresholds(module, root string) error {
	if _, _, err := runThresholds(); err != nil {
		return err
	}
	if _, err := minMutants(); err != nil {
		return err
	}
	floors, err := packageFloors()
	if err != nil || len(floors) == 0 {
		return err
	}
	pkgs, err := modulePackages(module, root)
	if err != nil {
		return fmt.Errorf("%s: %w", configuration.UnleashThresholdPackagesKey, err)
	}
	var unmatched []string
	for _, f := range floors {
		if !slices.ContainsFunc(pkgs, f.matches) {
			unmatched = append(unmatched, fmt.Sprintf("%q", f.key))
		}
	}
	switch len(unmatched) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("%s: %s matches no package in module %s", configuration.UnleashThresholdPackagesKey, unmatched[0], module)
	default:
		return fmt.Errorf("%s: %s match no package in module %s", configuration.UnleashThresholdPackagesKey, strings.Join(unmatched, ", "), module)
	}
}

// modulePackages are the import paths of the folders holding Go files, leaving
// out those the go command skips: testdata, vendor, names starting with . or _,
// and nested modules.
func modulePackages(module, root string) ([]string, error) {
	var pkgs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			return skipDir(p, rel, d.Name())
		}
		if strings.HasSuffix(d.Name(), ".go") {
			if pkg := importPath(module, path.Dir(rel)); !slices.Contains(pkgs, pkg) {
				pkgs = append(pkgs, pkg)
			}
		}

		return nil
	})

	return pkgs, err
}

func skipDir(p, rel, name string) error {
	if rel == "." {
		return nil
	}
	if name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return filepath.SkipDir
	}
	if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
		return filepath.SkipDir
	}

	return nil
}

// importPath is the import path of the package in dir, relative to the module root.
func importPath(module, dir string) string {
	if dir == "." {
		return module
	}
	if module == "" {
		return dir
	}

	return module + "/" + dir
}

// packageScore counts the mutants of one package.
type packageScore struct {
	floor      packageFloor
	pkg        string
	killed     int
	lived      int
	equivalent int
	notCovered int
}

func (s *packageScore) count(st mutator.Status) {
	switch st {
	case mutator.Killed:
		s.killed++
	case mutator.Lived:
		s.lived++
	case mutator.Equivalent:
		s.equivalent++
	case mutator.NotCovered:
		s.notCovered++
	case mutator.Runnable, mutator.Skipped, mutator.NotViable, mutator.TimedOut, mutator.RunTimedOut, mutator.Errored, mutator.Flaky:
		// Neither score counts them, as in the run-wide ones.
	}
}

// scorePackages groups the mutants by package, keeping the packages a key
// matches, each with its most specific key, sorted by import path. A mutant's
// file name is relative to callingDir, the folder the run started in.
func scorePackages(module, callingDir string, mutants []mutator.Mutator, floors []packageFloor) []*packageScore {
	byPkg := map[string]*packageScore{}
	var scores []*packageScore
	for _, m := range mutants {
		pkg := importPath(module, path.Join(filepath.ToSlash(callingDir), path.Dir(filepath.ToSlash(m.Position().Filename))))
		s, ok := byPkg[pkg]
		if !ok {
			f, found := matchFloor(pkg, floors)
			if !found {
				continue
			}
			s = &packageScore{pkg: pkg, floor: f}
			byPkg[pkg] = s
			scores = append(scores, s)
		}
		s.count(m.Status())
	}
	slices.SortFunc(scores, func(a, b *packageScore) int { return strings.Compare(a.pkg, b.pkg) })

	return scores
}

func matchFloor(pkg string, floors []packageFloor) (packageFloor, bool) {
	var best packageFloor
	found := false
	for _, f := range floors {
		if f.matches(pkg) && (!found || f.moreSpecific(best)) {
			best, found = f, true
		}
	}

	return best, found
}

// ratio formats a score with the counts it comes from.
func ratio(n, d int) string {
	if d == 0 {
		return "n/a (0/0)"
	}

	return fmt.Sprintf("%.2f%% (%d/%d)", float64(n)/float64(d)*100, n, d)
}

// packageMiss is a package below one of its thresholds.
type packageMiss struct {
	line     string
	efficacy bool
}

// assessPackages prints each matched package and returns those below a
// threshold. et and ct are the run-wide thresholds.
func assessPackages(scores []*packageScore, et, ct float64, minimum int) []packageMiss {
	var misses []packageMiss
	for _, s := range scores {
		tested := s.killed + s.lived
		// An EQUIVALENT mutant was covered, though no test could have killed it.
		covered := tested + s.equivalent
		inScope := covered + s.notCovered
		eff, cov := ratio(s.killed, tested), ratio(covered, inScope)
		line := fmt.Sprintf("%s: efficacy %s, mutator coverage %s", s.pkg, eff, cov)
		if inScope < minimum {
			log.Infof("%s, not held: fewer than %d mutants\n", line, minimum)

			continue
		}
		log.Infoln(line)
		pe, pc := et, ct
		if s.floor.efficacy != nil {
			pe = *s.floor.efficacy
		}
		if s.floor.coverage != nil {
			pc = *s.floor.coverage
		}
		if below(s.killed, tested, pe) {
			misses = append(misses, packageMiss{efficacy: true, line: fmt.Sprintf("%s: efficacy %s is below %.2f%%", s.pkg, eff, pe)})
		}
		if below(covered, inScope, pc) {
			misses = append(misses, packageMiss{line: fmt.Sprintf("%s: mutator coverage %s is below %.2f%%", s.pkg, cov, pc)})
		}
	}

	return misses
}

// below reports whether n/d is under the threshold t; a score with nothing to
// count is not.
func below(n, d int, t float64) bool {
	return d != 0 && float64(n)/float64(d)*100 < t
}
