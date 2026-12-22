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

// Package shard splits the mutants of a run into shares, one for each machine.
package shard

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// Shard is one share of a run: number Index of Count, counting from 1. The
// zero Shard is a run that is not split.
type Shard struct {
	Index int
	Count int
}

// Parse reads a shard written as i/n, such as 2/5; empty is the zero Shard.
func Parse(s string) (Shard, error) {
	if s == "" {
		return Shard{}, nil
	}
	index, count, _ := strings.Cut(s, "/")
	// An index that is no number reads as 0, which is out of range.
	i, _ := strconv.Atoi(index)
	n, err := strconv.Atoi(count)
	if err != nil || i < 1 || i > n {
		return Shard{}, fmt.Errorf("%q is not a shard: want i/n with i from 1 to n, such as 2/5", s)
	}

	return Shard{Index: i, Count: n}, nil
}

// Split reports whether the run is split.
func (s Shard) Split() bool { return s.Count > 0 }

// Holds reports whether the mutant with this ID is in the share. It depends on
// nothing but the ID, so every machine and every run splits the same way.
func (s Shard) Holds(id string) bool {
	if !s.Split() {
		return true
	}
	sum := sha256.Sum256([]byte(id))

	return binary.BigEndian.Uint64(sum[:8])%uint64(s.Count) == uint64(s.Index-1) //nolint:gosec // both are positive
}

func (s Shard) String() string { return fmt.Sprintf("%d/%d", s.Index, s.Count) }
