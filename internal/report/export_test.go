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

package report

import "io"

// NewStreamTo returns a Stream that writes each of ws.
func NewStreamTo(ws ...io.WriteCloser) *Stream {
	s := &Stream{}
	for _, w := range ws {
		s.files = append(s.files, &streamFile{open: func() (io.WriteCloser, error) { return w, nil }})
	}

	return s
}

// SetStdout points an --output of "-" at w until the returned func runs.
func SetStdout(w io.Writer) func() {
	prev := stdout
	stdout = w

	return func() { stdout = prev }
}
