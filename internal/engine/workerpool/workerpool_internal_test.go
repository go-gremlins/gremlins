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

package workerpool

import (
	"testing"
	"time"
)

// TestWorkerEndsWhenTheQueueCloses says it is done once, then exits instead
// of reading the closed queue again.
func TestWorkerEndsWhenTheQueueCloses(t *testing.T) {
	t.Parallel()
	queue := make(chan Executor)
	close(queue)
	w := NewWorker(0, "test")
	w.Start(queue)
	w.stop()

	select {
	case <-w.stopCh:
		t.Error("the worker kept running after its queue closed")
	case <-time.After(100 * time.Millisecond):
	}
}
