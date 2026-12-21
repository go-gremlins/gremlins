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

package flags

import (
	"fmt"

	"github.com/spf13/pflag"

	"github.com/go-gremlins/gremlins/internal/configuration"
)

// oldFlag is a deprecated way to write a flag.
type oldFlag struct {
	name      string // in the flag set
	shorthand string
	typed     string // on the command line
}

// oldFlags returns the old flags of r: its old name, and the letter it lost.
func oldFlags(r configuration.Renamed) []oldFlag {
	var old []oldFlag
	if r.OldFlag != "" {
		old = append(old, oldFlag{name: r.OldFlag, typed: "--" + r.OldFlag})
	}
	if r.OldShorthand != "" {
		// pflag refuses a long flag starting with a dash, so this name cannot be
		// typed: only the letter works.
		name := "-" + r.OldShorthand
		old = append(old, oldFlag{name: name, shorthand: r.OldShorthand, typed: name})
	}

	return old
}

// SetRenamed registers the old flags of each setting in table, hidden, with the
// type of the new one, which must be in all. They are not bound to the
// configuration: ApplyRenamed passes their value on.
func SetRenamed(fs *pflag.FlagSet, all []*Flag, table []configuration.Renamed) error {
	byName := make(map[string]*Flag, len(all))
	for _, f := range all {
		byName[f.Name] = f
	}
	for _, r := range table {
		for _, old := range oldFlags(r) {
			f, ok := byName[r.NewFlag]
			if !ok {
				return fmt.Errorf("%s is renamed to --%s, which is not a flag", old.typed, r.NewFlag)
			}
			define(&Flag{Name: old.name, Shorthand: old.shorthand, DefaultV: f.DefaultV, Usage: f.Usage}, fs)
			if err := fs.MarkHidden(old.name); err != nil {
				return err
			}
		}
	}

	return nil
}

// ApplyRenamed gives each new flag the value passed to its old name, unless the
// new one was passed too, and returns a warning for each old name in use. Call
// it once the command line is parsed, before reading any setting.
func ApplyRenamed(fs *pflag.FlagSet, table []configuration.Renamed) []string {
	var warnings []string
	for _, r := range table {
		for _, old := range oldFlags(r) {
			if !fs.Changed(old.name) {
				continue
			}
			newFlag := fs.Lookup(r.NewFlag)
			ignored := newFlag.Changed
			if !ignored {
				// The configuration reads the flag itself, so it sees the new value.
				newFlag.Value = fs.Lookup(old.name).Value
				newFlag.Changed = true
			}
			warnings = append(warnings, configuration.DeprecationWarning(old.typed, "", "--"+r.NewFlag, ignored))
		}
	}

	return warnings
}
