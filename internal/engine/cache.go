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

package engine

import (
	"os"
	"strings"

	"github.com/go-gremlins/gremlins/internal/cache"
	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine/workdir"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

// newCache opens the verdict cache when --cache-dir is set. One that cannot
// be opened is reported, and the run goes on without it.
func newCache(mod gomodule.GoModule, wdd workdir.Dealer, buildTags string, testCPU int, integrationMode bool) *cache.Cache {
	dir := configuration.Get[string](configuration.UnleashCacheDirKey)
	if dir == "" {
		return nil
	}
	if integrationMode {
		// The test binaries of ./... would all write the one test log.
		log.Infoln("the verdict cache is not used in integration mode")

		return nil
	}
	c, err := cache.New(cache.Options{
		Dir:       dir,
		ModRoot:   mod.Root,
		Scratch:   wdd.WorkDir(),
		Salt:      configuration.Get[string](configuration.UnleashCacheSaltKey),
		Tags:      buildTags,
		TestCPU:   testCPU,
		Env:       os.Environ(),
		EnvIgnore: cacheEnvIgnore(),
	})
	if err != nil {
		log.Errorf("verdict cache disabled: %v\n", err)

		return nil
	}

	return c
}

// cacheEnvIgnore splits --cache-env-ignore on commas; no variable name has one.
func cacheEnvIgnore() []string {
	var out []string
	for _, p := range strings.Split(configuration.Get[string](configuration.UnleashCacheEnvIgnoreKey), ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}

	return out
}

// CacheStats reports how many verdicts the cache served and stored, and
// whether a cache was in use at all.
func (m *MutantExecutorDealer) CacheStats() (int64, int64, bool) {
	if m.cache == nil {
		return 0, 0, false
	}

	return m.cache.Hits(), m.cache.Stores(), true
}

// testLog is the test log a cached run's binary writes, and the memory
// profile whose presence proves the log complete.
type testLog struct {
	testlog, seal string
}

func newTestLog(dir string) (*testLog, error) {
	l := &testLog{}
	for _, p := range []*string{&l.testlog, &l.seal} {
		f, err := os.CreateTemp(dir, "testlog-*")
		if err != nil {
			l.remove()

			return nil, err
		}
		_ = f.Close()
		*p = f.Name()
	}

	return l, nil
}

func (l *testLog) remove() {
	for _, p := range []string{l.testlog, l.seal} {
		_ = os.Remove(p)
	}
}

// sealed reports whether the binary wrote its memory profile, which testing.M
// does only after it has flushed and closed the test log.
func (l *testLog) sealed() bool {
	info, err := os.Stat(l.seal)

	return err == nil && info.Size() != 0
}
