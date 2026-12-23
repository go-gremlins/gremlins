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

package shard_test

import (
	"fmt"
	"testing"

	"github.com/go-gremlins/gremlins/internal/shard"
)

func TestParse(t *testing.T) {
	tests := []struct {
		in      string
		want    shard.Shard
		wantErr bool
	}{
		{in: "", want: shard.Shard{}},
		{in: "1/1", want: shard.Shard{Index: 1, Count: 1}},
		{in: "2/5", want: shard.Shard{Index: 2, Count: 5}},
		{in: "5/5", want: shard.Shard{Index: 5, Count: 5}},
		{in: "0/5", wantErr: true},
		{in: "6/5", wantErr: true},
		{in: "-1/5", wantErr: true},
		{in: "0/0", wantErr: true},
		{in: "2", wantErr: true},
		{in: "a/5", wantErr: true},
		{in: "2/b", wantErr: true},
		{in: "1/2/3", wantErr: true},
		{in: "1/99999999999999999999", wantErr: true},
		{in: "99999999999999999999/5", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := shard.Parse(tt.in)

			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("want %+v (error: %t), got %+v and %v", tt.want, tt.wantErr, got, err)
			}
			if err == nil && got.Split() != (tt.in != "") {
				t.Errorf("want Split to be %t", tt.in != "")
			}
			if got.Split() && got.String() != tt.in {
				t.Errorf("want it written back as %s, got %s", tt.in, got)
			}
		})
	}
}

func TestEveryMutantIsInOneShard(t *testing.T) {
	const mutants = 1000
	for _, count := range []int{1, 2, 3, 7} {
		held := make([]int, count)
		for m := range mutants {
			id := fmt.Sprintf("calc/calc.go:Max:CONDITIONALS_BOUNDARY#%d", m)
			holders := 0
			for i := range held {
				if (shard.Shard{Index: i + 1, Count: count}).Holds(id) {
					held[i]++
					holders++
				}
			}
			if holders != 1 {
				t.Fatalf("%s is in %d of %d shards", id, holders, count)
			}
		}
		for i, n := range held {
			if share := mutants / count; n < share*3/4 || n > share*5/4 {
				t.Errorf("shard %d/%d holds %d mutants, want about %d", i+1, count, n, share)
			}
		}
	}
}

// The shards of one run may be tested by machines of any platform, so the
// split must never move.
func TestSplitIsStable(t *testing.T) {
	for id, index := range map[string]int{
		"calc/calc.go:Clamp:CONDITIONALS_BOUNDARY#1": 3,
		"calc/calc.go:Clamp:CONDITIONALS_NEGATION#1": 4,
		"calc/calc.go:IsBig:CONDITIONALS_NEGATION#1": 1,
	} {
		if !(shard.Shard{Index: index, Count: 5}).Holds(id) {
			t.Errorf("want %s in shard %d/5", id, index)
		}
	}
}

func TestARunThatIsNotSplitHoldsEveryMutant(t *testing.T) {
	if !(shard.Shard{}).Holds("calc/calc.go:Max:CONDITIONALS_BOUNDARY#1") {
		t.Error("want the mutant held")
	}
}
