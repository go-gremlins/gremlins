package exclusion

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
)

// callPatternForm is an import path, a dot and a name such as "Info", "Logger.Info" or "*".
var callPatternForm = regexp.MustCompile(`^([^\s*()/]+/)*[^\s*()/.]+\.[^\s()/]+$`)

// CallPattern names the functions and methods whose calls are excluded.
type CallPattern struct {
	re   *regexp.Regexp
	text string
}

// String returns the pattern as it was written.
func (p CallPattern) String() string {
	return p.text
}

// Matches reports whether the pattern covers name, which is "Func" or
// "Type.Method", in the package imported as pkg.
func (p CallPattern) Matches(pkg, name string) bool {
	// The prefix keeps a "*" out of the import path: "log.*" is not "log.example.F".
	return strings.HasPrefix(p.text, pkg+".") && p.re.MatchString(pkg+"."+name)
}

// Calls are the patterns of --exclude-calls.
type Calls []CallPattern

// NewCalls reads the patterns from the configuration. Each value may hold
// several, separated by commas.
func NewCalls() (Calls, error) {
	var calls Calls
	for _, value := range viper.GetStringSlice(configuration.UnleashExcludeCalls) {
		for text := range strings.SplitSeq(value, ",") {
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			if !callPatternForm.MatchString(text) {
				return nil, fmt.Errorf("error in exclude-calls: %q is not an import path, a dot and a name, "+
					"such as log.*, log/slog.Logger.Info or fmt.Print*", text)
			}
			re := regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(text), `\*`, ".*") + "$")
			calls = append(calls, CallPattern{text: text, re: re})
		}
	}

	return calls, nil
}
