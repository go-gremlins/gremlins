package diff

import (
	"bytes"
	"errors"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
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

// newRepo returns a git repository and helpers to write files and run git in it.
func newRepo(t *testing.T) (string, func(name, content string), func(args ...string)) {
	t.Helper()
	repo := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		//nolint:gosec // G204: the test passes fixed git arguments
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	return repo, write, git
}

func TestNew_ModuleInRepoSubdirectory(t *testing.T) {
	repo, write, git := newRepo(t)
	write("README.md", "readme\n")
	write("mod/go.mod", "module example.com/mod\n")
	write("mod/pkg/a.go", "package pkg\n\nvar a = 1\n")
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	git("tag", "base")
	write("mod/pkg/a.go", "package pkg\n\nvar a = 1\nvar b = 2\n")
	write("README.md", "changed\n")

	viper.Set(configuration.UnleashDiffRef, "base")
	defer viper.Reset()

	// The test runs from this package's directory, outside the repository,
	// so the diff only resolves if it runs in Root joined with CallingDir.
	got, err := New(gomodule.GoModule{Root: filepath.Join(repo, "mod"), CallingDir: "."})
	if err != nil {
		t.Fatal(err)
	}

	want := Diff{"pkg/a.go": {{StartLine: 4, EndLine: 4}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// With several targets the diff is taken from the directory they share, so its
// paths name every target the same way the engine's walk does.
func TestNew_SeveralTargets(t *testing.T) {
	repo, write, git := newRepo(t)
	write("go.mod", "module example.com\n")
	for _, f := range []string{"in/a/a.go", "in/b/b.go", "out/c.go"} {
		write(f, "package p\n\nvar a = 1\n")
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	git("tag", "base")
	for _, f := range []string{"in/a/a.go", "in/b/b.go", "out/c.go"} {
		write(f, "package p\n\nvar a = 1\nvar b = 2\n")
	}

	viper.Set(configuration.UnleashDiffRef, "base")
	defer viper.Reset()

	mod, err := gomodule.Init(filepath.Join(repo, "in", "a"), filepath.Join(repo, "in", "b"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := New(mod)
	if err != nil {
		t.Fatal(err)
	}

	want := Diff{"a/a.go": {{StartLine: 4, EndLine: 4}}, "b/b.go": {{StartLine: 4, EndLine: 4}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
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

// A file git does not track yet is new code, so all of it is changed; a file
// git ignores is not part of the change.
func TestNew_UntrackedFilesAreChanged(t *testing.T) {
	repo, write, git := newRepo(t)
	write("go.mod", "module example.com\n")
	write(".gitignore", "ignored.go\n")
	write("a.go", "package p\n\nvar a = 1\n")
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	git("tag", "base")
	write("a.go", "package p\n\nvar a = 1\nvar d = 4\n")
	write("pkg/new.go", "package pkg\n\nvar b = 2\n")
	write("ignored.go", "package p\n\nvar c = 3\n")

	viper.Set(configuration.UnleashDiffRef, "base")
	defer viper.Reset()

	got, err := New(gomodule.GoModule{Root: repo, CallingDir: "."})
	if err != nil {
		t.Fatal(err)
	}

	if !got.IsChanged(token.Position{Filename: "pkg/new.go", Line: 3}) {
		t.Error("a line of an untracked file is not changed")
	}
	if got.IsChanged(token.Position{Filename: "ignored.go", Line: 3}) {
		t.Error("a line of an ignored file is changed")
	}
	if got.IsChanged(token.Position{Filename: "a.go", Line: 3}) {
		t.Error("an unchanged line of a tracked file is changed")
	}
}

func TestNewWithCmd_UntrackedFilesFail(t *testing.T) {
	viper.Set(configuration.UnleashDiffRef, "base")
	defer viper.Reset()
	m := &mock{lsFilesErr: errors.New("boom")}

	if _, err := NewWithCmd(m.call, gomodule.GoModule{Root: gitRoot(t), CallingDir: "."}); err == nil || !strings.Contains(err.Error(), "ls-files") {
		t.Errorf("want an ls-files error, got %v", err)
	}
}

// With --diff set and nothing changed against the ref, no position is changed:
// an empty diff must not stand for "no diff requested", which mutates everything.
func TestNew_NoChangesMutatesNothing(t *testing.T) {
	repo, write, git := newRepo(t)
	write("go.mod", "module example.com\n")
	write("a.go", "package p\n\nvar a = 1\n")
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	git("tag", "base")

	viper.Set(configuration.UnleashDiffRef, "base")
	defer viper.Reset()
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()

	got, err := New(gomodule.GoModule{Root: repo, CallingDir: "."})
	if err != nil {
		t.Fatal(err)
	}

	if got.IsChanged(token.Position{Filename: "a.go", Line: 3}) {
		t.Error("an unchanged line counts as changed")
	}
	if want := "No changes against base"; !strings.Contains(out.String(), want) {
		t.Errorf("want %q in the output, got %q", want, out.String())
	}
}

func TestNewWithCmd_NoRepository(t *testing.T) {
	viper.Set(configuration.UnleashDiffRef, "base")
	defer viper.Reset()
	m := &mock{}

	_, err := NewWithCmd(m.call, gomodule.GoModule{Root: t.TempDir(), CallingDir: "."})

	if err == nil || !strings.Contains(err.Error(), "there is none above") {
		t.Errorf("want the no-repository error, got %v", err)
	}
	if m.calls != 0 {
		t.Errorf("want no command outside a repository, got %d", m.calls)
	}
}

// gitRoot returns a temp dir that findRepo takes for a git repository.
func gitRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mkdirs(t, root, ".git")

	return root
}
