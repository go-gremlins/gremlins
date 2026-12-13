package diff

import (
	"bytes"
	"errors"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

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
