/*
 * Copyright 2022 The Gremlins Authors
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

// Package deps answers which packages of a module depend on which, so that a
// mutation can be tested against the packages it could break.
package deps

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// execContext runs a command, so tests can stand in for the go tool.
type execContext = func(name string, args ...string) *exec.Cmd

// listFormat asks go list for each package's transitive Deps and its test
// imports: a package whose tests import P exercises P even when its code does not.
const listFormat = `{{.ImportPath}}|{{join .Deps ","}}|{{join .TestImports ","}}|{{join .XTestImports ","}}`

// Graph holds, for each package, the packages that depend on it.
type Graph struct {
	dependents map[string][]string
}

// Dependents returns the packages whose code or tests depend on pkg, sorted.
// The package itself is not among them.
func (g *Graph) Dependents(pkg string) []string {
	return g.dependents[pkg]
}

// New builds the dependency graph of the module rooted at dir. It lists the
// whole module, not only the scanned subtree, because a package that depends on
// the mutated one can live anywhere in it.
func New(cmdContext execContext, dir, buildTags string) (*Graph, error) {
	args := []string{"list"}
	if buildTags != "" {
		args = append(args, "-tags", buildTags)
	}
	args = append(args, "-f", listFormat, "./...")
	cmd := cmdContext("go", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("impossible to list the packages of the module: %w\n%s", err, out)
	}

	return parse(string(out)), nil
}

type pkgInfo struct {
	deps        []string
	testImports []string
}

func parse(out string) *Graph {
	pkgs := make(map[string]pkgInfo)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "|")
		if len(fields) != 4 {
			continue
		}
		pkgs[fields[0]] = pkgInfo{
			deps:        splitList(fields[1]),
			testImports: append(splitList(fields[2]), splitList(fields[3])...),
		}
	}

	dependents := make(map[string]map[string]struct{})
	for pkg, info := range pkgs {
		for reached := range reaches(pkgs, info) {
			if reached == pkg {
				continue
			}
			if _, inModule := pkgs[reached]; !inModule {
				continue
			}
			if _, ok := dependents[reached]; !ok {
				dependents[reached] = make(map[string]struct{})
			}
			dependents[reached][pkg] = struct{}{}
		}
	}

	g := &Graph{dependents: make(map[string][]string, len(dependents))}
	for pkg, set := range dependents {
		list := make([]string, 0, len(set))
		for d := range set {
			list = append(list, d)
		}
		sort.Strings(list)
		g.dependents[pkg] = list
	}

	return g
}

// reaches returns everything a package depends on through its code or its
// tests; a test import brings its own Deps with it.
func reaches(pkgs map[string]pkgInfo, info pkgInfo) map[string]struct{} {
	reached := make(map[string]struct{}, len(info.deps))
	for _, d := range info.deps {
		reached[d] = struct{}{}
	}
	for _, ti := range info.testImports {
		reached[ti] = struct{}{}
		for _, d := range pkgs[ti].deps {
			reached[d] = struct{}{}
		}
	}

	return reached
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}

	return strings.Split(s, ",")
}
