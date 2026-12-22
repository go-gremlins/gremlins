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
	_ "embed" // for the viewer
	"encoding/json"
	"slices"
)

// viewerJS is mutation-testing-elements' report viewer. See viewer/README.md.
//
//go:embed viewer/mutation-test-elements.js
var viewerJS []byte

// The licenses of the viewer and of what it bundles ask every copy to carry
// them, and each page is a copy.
var (
	//go:embed viewer/LICENSE
	viewerLicense []byte
	//go:embed viewer/THIRD_PARTY_NOTICES
	viewerNotices []byte
)

const (
	htmlNotices = `<!DOCTYPE html>
<!--
`
	htmlHead = `
-->
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gremlins</title>
<script>`
	htmlBody = `</script>
</head>
<body>
<mutation-test-report-app title-postfix="Gremlins">
Your browser cannot show this report: it needs JavaScript and custom elements.
</mutation-test-report-app>
<script>document.querySelector("mutation-test-report-app").report = `
	htmlTail = `;</script>
</body>
</html>`
)

// htmlReport is a page that shows the mutation-testing-elements report with no
// other file and no network.
func (r *reportStatus) htmlReport() []byte {
	// json.Marshal escapes <, > and &, so no source can end the script.
	data, _ := json.Marshal(r.elementsReport())

	return slices.Concat([]byte(htmlNotices), viewerNotices, []byte("\n\n"), viewerLicense, []byte(htmlHead), viewerJS, []byte(htmlBody), data, []byte(htmlTail))
}
