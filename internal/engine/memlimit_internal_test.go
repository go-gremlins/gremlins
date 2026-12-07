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
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/log"
)

func TestParseMemoryLimit(t *testing.T) {
	t.Parallel()
	ok := map[string]uint64{
		"":           0,
		"0":          0,
		"0M":         0,
		"1048576":    1 << 20,
		"100M":       100 << 20,
		"100m":       100 << 20,
		"2G":         2 << 30,
		"2g":         2 << 30,
		"8589934591": 8<<30 - 1,
		// The largest that fits in 64 bits.
		"17179869183G": (1<<34 - 1) << 30,
	}
	for in, want := range ok {
		got, err := ParseMemoryLimit(in)
		if err != nil || got != want {
			t.Errorf("ParseMemoryLimit(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	bad := []string{"-1", "G", "1.5G", "2K", "2T", "2GB", "2MiB", "1 G", "abc", "0x10", "18446744073709551616", "17179869184G"}
	for _, in := range bad {
		if got, err := ParseMemoryLimit(in); err == nil {
			t.Errorf("ParseMemoryLimit(%q) = %d, want an error", in, got)
		}
	}
}

func TestWatchMemory(t *testing.T) {
	t.Parallel()
	errProbe := errors.New("probe failed")
	testCases := map[string]struct {
		readings []uint64
		errs     []error
		want     uint64
	}{
		"stays under":       {readings: []uint64{10, 50, 100, 100}, want: 0},
		"goes over":         {readings: []uint64{10, 50, 101, 500}, want: 101},
		"a failed probe":    {readings: []uint64{0, 200}, errs: []error{errProbe, nil}, want: 200},
		"over on the first": {readings: []uint64{900}, want: 900},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var polls, kills atomic.Int32
			measure := func(pgid int) (uint64, error) {
				if pgid != 42 {
					t.Errorf("measured group %d, want 42", pgid)
				}
				i := int(polls.Add(1)) - 1
				if i >= len(tc.readings) {
					cancel() // the run ended
					<-ctx.Done()

					return 0, nil
				}
				if i < len(tc.errs) && tc.errs[i] != nil {
					return 0, tc.errs[i]
				}

				return tc.readings[i], nil
			}

			got := watchMemory(ctx, 42, 100, time.Millisecond, measure, func() { kills.Add(1) })

			if got != tc.want {
				t.Errorf("watchMemory() = %d, want %d", got, tc.want)
			}
			if wantKills := map[bool]int32{true: 1, false: 0}[tc.want > 0]; kills.Load() != wantKills {
				t.Errorf("killed %d times, want %d", kills.Load(), wantKills)
			}
		})
	}
}

func TestWatchMemoryStopsWithTheRun(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	measure := func(int) (uint64, error) {
		t.Error("measured after the run ended")

		return 0, nil
	}

	if got := watchMemory(ctx, 1, 1, time.Hour, measure, func() { t.Error("killed") }); got != 0 {
		t.Errorf("watchMemory() = %d, want 0", got)
	}
}

func TestGroupMemoryScansOncePerHalfInterval(t *testing.T) {
	t.Parallel()
	scans := 0
	g := &groupMemory{scan: func() (map[int]uint64, error) {
		scans++

		return map[int]uint64{7: 700, 8: 800}, nil
	}}

	for pgid, want := range map[int]uint64{7: 700, 8: 800, 9: 0} {
		if got, err := g.of(pgid); err != nil || got != want {
			t.Errorf("of(%d) = %d, %v, want %d", pgid, got, err, want)
		}
	}
	if scans != 1 {
		t.Errorf("scanned %d times for three groups at once, want 1", scans)
	}
	g.at = time.Now().Add(-memoryPollInterval)
	_, _ = g.of(7)
	if scans != 2 {
		t.Errorf("scanned %d times after the snapshot went stale, want 2", scans)
	}
}

func TestGroupMemorySaysOnceThatItCannotMeasure(t *testing.T) {
	out := &bytes.Buffer{}
	log.Init(io.Discard, out)
	defer log.Reset()
	g := &groupMemory{scan: func() (map[int]uint64, error) { return nil, errors.New("no ps") }}

	for range 3 {
		if _, err := g.of(1); err == nil {
			t.Error("of() hid the failed scan")
		}
	}

	if said := strings.Count(out.String(), "cannot measure"); said != 1 {
		t.Errorf("said %d times that memory cannot be measured, want 1:\n%s", said, out.String())
	}
}

func TestParseProcStat(t *testing.T) {
	t.Parallel()
	// pid (comm) state ppid pgrp session tty tpgid flags minflt cminflt majflt
	// cmajflt utime stime cutime cstime priority nice threads itreal starttime vsize rss ...
	good := []string{
		"123 (a b) c) S 1 456 456 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 5 0 99 123456789 2048 18446744073709551615 1 1 0 0 0\n",
		// The name's parenthesis may be the first byte, and rss the last field.
		") S 1 456 456 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 5 0 99 123456789 2048",
	}
	for _, line := range good {
		pgid, pages, ok := parseProcStat([]byte(line))
		if !ok || pgid != 456 || pages != 2048 {
			t.Errorf("parseProcStat(%q) = %d, %d, %v, want 456, 2048, true", line, pgid, pages, ok)
		}
	}
	for _, bad := range []string{"", "123 (go", "123 (go) S 1", "123 (go) S 1 x 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 1", "123 (go) S 1 4 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 x"} {
		if _, _, ok := parseProcStat([]byte(bad)); ok {
			t.Errorf("parseProcStat(%q) parsed", bad)
		}
	}
}

func TestParsePsTable(t *testing.T) {
	t.Parallel()
	// Each bad row comes before a good one, which must still count.
	out := "bad 7\n  10  1000\n 30\n 10 24\n 40 x\n  20 5\n"
	got := parsePsTable([]byte(out))
	want := map[int]uint64{10: 1024 << 10, 20: 5 << 10}
	if len(got) != len(want) {
		t.Errorf("parsePsTable() = %v, want %v", got, want)
	}
	for pgid, n := range want {
		if got[pgid] != n {
			t.Errorf("group %d: %d bytes, want %d", pgid, got[pgid], n)
		}
	}
}
