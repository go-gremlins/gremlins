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

package coverage

// MapWorkersOf is how many tests c's test map runs at once.
func MapWorkersOf(c *Coverage) int { return c.mapWorkers }

// MapGroupsOf is the most groups c maps a package's tests in.
func MapGroupsOf(c *Coverage) int { return c.mapGroups }
