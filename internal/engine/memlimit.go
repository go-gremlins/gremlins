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
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/log"
)

// memoryPollInterval is how often the memory of a running test is measured.
const memoryPollInterval = 300 * time.Millisecond

var memoryLimitPattern = regexp.MustCompile(`^([0-9]+)([mMgG]?)$`)

// ParseMemoryLimit reads a number of bytes, or of MiB or GiB with an M or G
// suffix. Empty and 0 are no limit.
func ParseMemoryLimit(s string) (uint64, error) {
	if s == "" {
		return 0, nil
	}
	m := memoryLimitPattern.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("invalid memory limit %q: want a whole number of bytes with an optional M or G suffix", s)
	}
	n, err := strconv.ParseUint(m[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid memory limit %q: %w", s, err)
	}
	shift := map[string]uint{"": 0, "m": 20, "g": 30}[strings.ToLower(m[2])]
	if n > math.MaxUint64>>shift {
		return 0, fmt.Errorf("invalid memory limit %q: too large", s)
	}

	return n << shift, nil
}

// TestMemoryLimit reads --test-memory-limit, the cap on the resident memory of
// each mutant's test run, in bytes; zero is none.
func TestMemoryLimit() (uint64, error) {
	l, err := ParseMemoryLimit(configuration.Get[string](configuration.UnleashTestMemoryLimitKey))
	if err != nil {
		return 0, fmt.Errorf("%s (--test-memory-limit): %w", configuration.UnleashTestMemoryLimitKey, err)
	}

	return l, nil
}

// watchMemory measures process group pgid every interval until ctx is done.
// Once the group uses more than limit bytes it calls kill and returns what it
// measured; otherwise it returns 0. A failed measurement is skipped.
func watchMemory(ctx context.Context, pgid int, limit uint64, interval time.Duration, measure func(pgid int) (uint64, error), kill func()) uint64 {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return 0
		case <-tick.C:
		}
		used, err := measure(pgid)
		if err == nil && used > limit {
			kill()

			return used
		}
	}
}

// groupMemory is a snapshot of the resident memory of every process group,
// shared by all workers so that each poll does not scan the process table
// once per worker.
type groupMemory struct {
	scan   func() (map[int]uint64, error)
	failed sync.Once
	mu     sync.Mutex
	at     time.Time
	table  map[int]uint64
}

var processGroups = &groupMemory{scan: scanProcessGroups}

// of returns the resident bytes of group pgid, scanning anew once the
// snapshot is older than half a poll interval. An unlisted group reads 0.
func (g *groupMemory) of(pgid int) (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	//nomutant:conditionals-boundary a clock read never lands on exactly half an interval
	if g.table == nil || time.Since(g.at) > memoryPollInterval/2 {
		table, err := g.scan()
		if err != nil {
			g.failed.Do(func() {
				log.Errorf("--test-memory-limit cannot measure the memory of test runs: %v\n", err)
			})

			return 0, err
		}
		g.table, g.at = table, time.Now()
	}

	return g.table[pgid], nil
}

// parseProcStat reads the process group and resident pages from a Linux
// /proc/<pid>/stat line. The command name may hold spaces and parentheses, so
// the fields are counted from its last closing parenthesis.
func parseProcStat(stat []byte) (int, uint64, bool) {
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return 0, 0, false
	}
	// After the name: state ppid pgrp ... with rss the 22nd.
	f := bytes.Fields(stat[i+1:])
	if len(f) < 22 {
		return 0, 0, false
	}
	pgid, err := strconv.Atoi(string(f[2]))
	if err != nil {
		return 0, 0, false
	}
	pages, err := strconv.ParseUint(string(f[21]), 10, 64)
	if err != nil {
		return 0, 0, false
	}

	return pgid, pages, true
}

// parsePsTable sums, in bytes, the resident memory of each process group in
// the output of `ps -A -o pgid=,rss=`, which counts in KiB. Rows that do not
// parse are skipped.
func parsePsTable(out []byte) map[int]uint64 {
	table := map[int]uint64{}
	for line := range bytes.Lines(out) {
		f := bytes.Fields(line)
		if len(f) != 2 {
			continue
		}
		pgid, err := strconv.Atoi(string(f[0]))
		if err != nil {
			continue
		}
		kib, err := strconv.ParseUint(string(f[1]), 10, 64)
		if err != nil {
			continue
		}
		table[pgid] += kib << 10
	}

	return table
}
