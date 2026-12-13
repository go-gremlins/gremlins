package diff

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
)

func TestNewWithCmd(t *testing.T) {
	t.Run("must return nil on empty flag", func(t *testing.T) {
		m := &mock{}

		d, err := NewWithCmd(m.call, gomodule.GoModule{Root: gitRoot(t), CallingDir: "."})

		if d != nil && err != nil {
			t.Fatal("incorrect result")
		}
	})

	t.Run("must return error", func(t *testing.T) {
		viper.Set(configuration.UnleashDiffRef, "test")

		m := &mock{
			outputErr: errors.New("test"),
		}

		root := gitRoot(t)
		_, err := NewWithCmd(m.call, gomodule.GoModule{Root: root, CallingDir: "internal"})
		if err == nil {
			t.Error("must return error")
		}

		if m.calls != 1 {
			t.Fatal("cmd not called")
		}

		expectedArgs := []string{"-C", filepath.Join(root, "internal"), "diff", "--relative", "--merge-base", "test"}

		if m.callName != "git" || !reflect.DeepEqual(m.callArgs, expectedArgs) {
			t.Log("name", m.callName)
			t.Log("args", m.callArgs)
			t.Error("cmd not called properly")
		}
	})

	t.Run("must return diff error", func(t *testing.T) {
		viper.Set(configuration.UnleashDiffRef, "test")

		m := &mock{
			output: []byte(testErrDiff),
		}

		_, err := NewWithCmd(m.call, gomodule.GoModule{Root: gitRoot(t), CallingDir: "."})
		if err == nil {
			t.Error("must return error")
		}
	})

	t.Run("must return changes", func(t *testing.T) {
		viper.Set(configuration.UnleashDiffRef, "test")

		m := &mock{
			output: []byte(testDiff),
		}

		expected := Diff{
			"test/test": {{StartLine: 44, EndLine: 44}},
		}

		result, err := NewWithCmd(m.call, gomodule.GoModule{Root: gitRoot(t), CallingDir: "."})

		if err != nil || !reflect.DeepEqual(result, expected) {
			t.Log("err", err)
			t.Log("result", result)
			t.Error("unexpected result")
		}
	})
}

type mock struct {
	calls      int
	callName   string
	callArgs   []string
	output     []byte
	outputErr  error
	lsFiles    []byte
	lsFilesErr error
	// byName answers for the named command, unrecorded, ahead of the fields above.
	byName map[string]result
}

type result struct {
	out []byte
	err error
}

func (r result) CombinedOutput() ([]byte, error) {
	return r.out, r.err
}

func (m *mock) call(name string, args ...string) execCmd {
	if r, ok := m.byName[name]; ok {
		return r
	}
	if slices.Contains(args, "ls-files") {
		return lsFilesCmd{m}
	}
	m.calls++
	m.callName = name
	m.callArgs = args

	return m
}

func (m *mock) CombinedOutput() ([]byte, error) {
	return m.output, m.outputErr
}

type lsFilesCmd struct{ m *mock }

func (c lsFilesCmd) CombinedOutput() ([]byte, error) {
	return c.m.lsFiles, c.m.lsFilesErr
}

const (
	testDiff = `
diff --git a/test/test b/test/test
index 54051bc..b92c425 100644
--- a/test/test
+++ b/test/test
@@ -41,6 +41,7 @@ const (
 	test = "test"
 	test = "test"
 	test = "test"
+	test = "test"
 	test = "test"
 	test = "test"
 )
`
	testErrDiff = `
diff --git a/test/test b/test/test
index 54051bc..b92c425 100644
--- a/test/test
+++ b/test/test
@@ -41,7 +41,7 @@ const (
 	test = "test"
+	test = "test"
 	test = "test"
 )
`
)

// gitRoot returns a temp dir that findRepo takes for a git repository.
func gitRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mkdirs(t, root, ".git")

	return root
}
