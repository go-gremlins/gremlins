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

package execution

import "testing"

func TestExitCodesHaveAMeaning(t *testing.T) {
	for et := range errorMapping {
		if meanings[et] == "" {
			t.Errorf("exit code %d (%s) has no meaning for --help", errorMapping[et], et)
		}
	}
	if len(meanings) != len(errorMapping) {
		t.Errorf("got %d meanings, want one per exit code (%d)", len(meanings), len(errorMapping))
	}
}
