package exclusion

import (
	"testing"

	"github.com/go-gremlins/gremlins/internal/configuration"
)

func TestNewCallsReadsThePatterns(t *testing.T) {
	testCases := map[string]struct {
		value any
		want  []string
	}{
		"unset":             {value: nil},
		"flag":              {value: []string{"log.*,fmt.Printf", "log/slog.Info"}, want: []string{"log.*", "fmt.Printf", "log/slog.Info"}},
		"config file":       {value: []any{"log.*", "gopkg.in/yaml.v3.Marshal"}, want: []string{"log.*", "gopkg.in/yaml.v3.Marshal"}},
		"environment":       {value: "log.*, log/slog.*", want: []string{"log.*", "log/slog.*"}},
		"spaces and blanks": {value: []string{" log.* ,, fmt.Print "}, want: []string{"log.*", "fmt.Print"}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			configuration.Set(configuration.UnleashExcludeCalls, tc.value)
			defer configuration.Reset()

			calls, err := NewCalls()
			if err != nil {
				t.Fatal(err)
			}
			if len(calls) != len(tc.want) {
				t.Fatalf("want %q, got %q", tc.want, calls)
			}
			for i, c := range calls {
				if c.String() != tc.want[i] {
					t.Errorf("want %q, got %q", tc.want, calls)
				}
			}
		})
	}
}

func TestNewCallsRejectsAPatternThatCannotMatch(t *testing.T) {
	for _, pattern := range []string{"log", "log.", ".Printf", "*", "log*.Print", "go.uber.org/zap", "*/log.Print", "(*log.Logger).Printf", "log.Print()", "log//slog.Info"} {
		t.Run(pattern, func(t *testing.T) {
			configuration.Set(configuration.UnleashExcludeCalls, []string{"fmt.Print", pattern})
			defer configuration.Reset()

			if calls, err := NewCalls(); err == nil || calls != nil {
				t.Errorf("want an error, got %q", calls)
			}
		})
	}
}

func TestCallPatternMatches(t *testing.T) {
	testCases := []struct {
		pattern string
		pkg     string
		name    string
		want    bool
	}{
		{"log.*", "log", "Printf", true},
		{"log.*", "log", "Logger.Printf", true},
		{"log.*", "log/slog", "Info", false},
		{"log.*", "log.example/x", "F", false},
		{"log.*", "example.com/log", "Printf", false},
		{"fmt.Print*", "fmt", "Print", true},
		{"fmt.Print*", "fmt", "Printf", true},
		{"fmt.Print*", "fmt", "Fprint", false},
		{"fmt.*ln", "fmt", "Println", true},
		{"fmt.*ln", "fmt", "Print", false},
		{"fmt.Print", "fmt", "Printf", false},
		{"log/slog.Logger.Info", "log/slog", "Logger.Info", true},
		{"log/slog.Logger.Info", "log/slog", "LoggerxInfo", false},
		{"log/slog.Logger.Info", "log/slog", "Info", false},
		{"gopkg.in/yaml.v3.*", "gopkg.in/yaml.v3", "Marshal", true},
	}
	for _, tc := range testCases {
		t.Run(tc.pattern+" on "+tc.pkg+"."+tc.name, func(t *testing.T) {
			configuration.Set(configuration.UnleashExcludeCalls, tc.pattern)
			defer configuration.Reset()
			calls, err := NewCalls()
			if err != nil {
				t.Fatal(err)
			}
			if got := calls[0].Matches(tc.pkg, tc.name); got != tc.want {
				t.Errorf("want %t, got %t", tc.want, got)
			}
		})
	}
}
