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

package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/cmd/internal/flags"
	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/log"
)

func TestWarnDeprecatedPrintsToTheErrorWriterOnly(t *testing.T) {
	t.Cleanup(configuration.Reset)
	out, eOut := &bytes.Buffer{}, &bytes.Buffer{}
	log.Reset()
	log.Init(out, eOut)
	t.Cleanup(log.Reset)
	uc, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	table := []configuration.Renamed{{OldKey: "unleash.jobs", NewKey: configuration.UnleashWorkersKey, OldFlag: "jobs", NewFlag: paramWorkers}}
	worker := &flags.Flag{Name: paramWorkers, CfgKey: configuration.UnleashWorkersKey, DefaultV: 0}
	if err := flags.SetRenamed(uc.cmd.Flags(), []*flags.Flag{worker}, table); err != nil {
		t.Fatal(err)
	}
	if err := uc.cmd.ParseFlags([]string{"--jobs", "4"}); err != nil {
		t.Fatal(err)
	}

	warnDeprecated(uc.cmd.Flags(), table)

	if got, want := eOut.String(), "WARNING: --jobs is deprecated, use --workers\n"; got != want {
		t.Errorf("want %q, got %q", want, got)
	}
	if out.String() != "" {
		t.Errorf("want nothing on the standard output, got %q", out)
	}
	if got := configuration.Get[int](configuration.UnleashWorkersKey); got != 4 {
		t.Errorf("want 4 workers, got %d", got)
	}
}

// The docs list every deprecated name in one place.
func TestDocsListEveryRenamedSetting(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "docs", "docs", "upgrading.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(page), "\n## Deprecated names")
	if !ok {
		t.Fatal("no Deprecated names section in the upgrading docs")
	}
	section, _, _ = strings.Cut(section, "\n## ")

	for _, r := range configuration.RenamedSettings() {
		names := []string{r.OldKey, r.NewKey}
		if r.OldFlag != "" {
			names = append(names, "--"+r.OldFlag, "--"+r.NewFlag)
		}
		for _, name := range names {
			if !strings.Contains(section, "`"+name+"`") {
				t.Errorf("want `%s` listed under Deprecated names", name)
			}
		}
	}
}
