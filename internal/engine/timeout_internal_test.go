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
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/gomodule"
)

func TestWithTimeoutReplacesTheDerivedTimeout(t *testing.T) {
	jd := NewExecutorDealer(t.Context(), gomodule.GoModule{}, nil, time.Hour, WithTimeout(3*time.Minute))

	if jd.testExecutionTime != 3*time.Minute {
		t.Errorf("want 3m, got %s", jd.testExecutionTime)
	}
}
