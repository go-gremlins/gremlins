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

import (
	"go/token"
	"net/url"
	"path/filepath"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

type sarifObject map[string]any

type tokenChange interface {
	TokenChange() (token.Position, string, string)
}

func sarifResult(dir string, m mutator.Mutator, before, after string) sarifObject {
	pos := m.Position()
	if tm, ok := m.(tokenChange); ok {
		var original, replacement string
		pos, original, replacement = tm.TokenChange()
		if before == "" {
			before, after = original, replacement
		}
	}
	path := filepath.ToSlash(filepath.Join(dir, pos.Filename))
	uri := url.URL{Path: path}
	location := sarifObject{
		"artifactLocation": sarifObject{"uri": uri.String()},
		"region":           sarifObject{"startLine": pos.Line, "startColumn": pos.Column},
	}

	return sarifObject{
		"ruleId": m.Type().String(),
		"message": sarifObject{
			"text":      "Tests passed after changing {0} to {1}.",
			"arguments": []string{before, after},
		},
		"partialFingerprints": sarifObject{"primaryLocationLineHash": m.ID()},
		"locations":           []sarifObject{{"physicalLocation": location}},
	}
}

func sarifReport(results []sarifObject) sarifObject {
	return sarifObject{
		"version": "2.1.0",
		"runs": []sarifObject{{
			"tool":       sarifObject{"driver": sarifObject{"name": "Gremlins"}},
			"columnKind": "unicodeCodePoints",
			"results":    results,
		}},
	}
}
