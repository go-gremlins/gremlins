package diff

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
)

// addLine is a Git-format diff that adds line 4 to name.
func addLine(name string) string {
	return "diff --git a/" + name + " b/" + name + "\n" +
		"--- a/" + name + "\n" +
		"+++ b/" + name + "\n" +
		"@@ -1,3 +1,4 @@\n" +
		" package p\n" +
		" \n" +
		" var a = 1\n" +
		"+var b = 2\n"
}

var jjNotFound = result{err: &exec.Error{Name: "jj", Err: exec.ErrNotFound}}

func TestJJDiff_Command(t *testing.T) {
	root := t.TempDir()
	m := &mock{}

	_, _ = jjDiff(m.call, repo{root: root, jj: true}, root, "trunk()")

	want := []string{"-R", root, "--quiet", "--color", "never", "diff", "--git", "--from", "fork_point(trunk() | @)", "--to", "@"}
	if m.calls != 1 || m.callName != "jj" || !reflect.DeepEqual(m.callArgs, want) {
		t.Errorf("got %d call(s) of %s %v, want one of jj %v", m.calls, m.callName, m.callArgs, want)
	}
}

func TestJJDiff_ModuleInSubdirectory(t *testing.T) {
	root := t.TempDir()
	m := &mock{output: []byte(addLine("mod/pkg/a.go") + addLine("README.md"))}

	got, err := jjDiff(m.call, repo{root: root, jj: true}, filepath.Join(root, "mod"), "base")
	if err != nil {
		t.Fatal(err)
	}

	want := Diff{"pkg/a.go": {{StartLine: 4, EndLine: 4}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestJJDiff_ErrorHint(t *testing.T) {
	root := t.TempDir()
	m := &mock{output: []byte("Error: Revision `origin/main` doesn't exist"), outputErr: errors.New("exit status 1")}

	_, err := jjDiff(m.call, repo{root: root, jj: true}, root, "origin/main")

	for _, want := range []string{"main@origin", "Revision `origin/main` doesn't exist"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q in the error, got %v", want, err)
		}
	}
}

func TestNewWithCmd_ColocatedWithoutJJ(t *testing.T) {
	viper.Set(configuration.UnleashDiffRef, "base")
	defer viper.Reset()
	root := gitRoot(t)
	mkdirs(t, root, ".jj")
	m := &mock{output: []byte(addLine("a.go")), byName: map[string]result{"jj": jjNotFound}}

	got, err := NewWithCmd(m.call, gomodule.GoModule{Root: root, CallingDir: "."})
	if err != nil {
		t.Fatal(err)
	}

	if want := (Diff{"a.go": {{StartLine: 4, EndLine: 4}}}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if m.callName != "git" || m.callArgs[len(m.callArgs)-1] != "base" {
		t.Errorf("want git diff against base, got %s %v", m.callName, m.callArgs)
	}
}

func TestNewWithCmd_JJOnlyWithoutJJ(t *testing.T) {
	viper.Set(configuration.UnleashDiffRef, "base")
	defer viper.Reset()
	root := t.TempDir()
	mkdirs(t, root, ".jj")
	m := &mock{byName: map[string]result{"jj": jjNotFound}}

	_, err := NewWithCmd(m.call, gomodule.GoModule{Root: root, CallingDir: "."})

	if err == nil || !strings.Contains(err.Error(), "jj is not on the PATH") {
		t.Errorf("want the jj-not-installed error, got %v", err)
	}
}

// A revset is read by jj, and a file jj has never seen counts as changed.
func TestNew_JJRevset(t *testing.T) {
	if _, err := exec.LookPath("jj"); err != nil {
		t.Skip("jj is not on the PATH")
	}
	cfg := filepath.Join(t.TempDir(), "jj.toml")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JJ_CONFIG", cfg)
	t.Setenv("JJ_USER", "t")
	t.Setenv("JJ_EMAIL", "t@t")

	root := t.TempDir()
	jj := func(args ...string) {
		t.Helper()
		//nolint:gosec // G204: the test passes fixed jj arguments
		if out, err := exec.Command("jj", append([]string{"-R", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("jj %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(root, name)
		mkdirs(t, root, filepath.Dir(name))
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	//nolint:gosec // G204: the test passes fixed jj arguments
	if out, err := exec.Command("jj", "git", "init", "--no-colocate", root).CombinedOutput(); err != nil {
		t.Fatalf("jj git init: %v\n%s", err, out)
	}
	write("README.md", "readme\n")
	write("mod/go.mod", "module example.com/mod\n")
	write("mod/pkg/a.go", "package pkg\n\nvar a = 1\n")
	jj("commit", "-m", "init")
	write("mod/pkg/a.go", "package pkg\n\nvar a = 1\nvar b = 2\n")
	write("mod/pkg/new.go", "package pkg\n\nvar c = 3\n")
	write("README.md", "changed\n")

	viper.Set(configuration.UnleashDiffRef, "@-")
	defer viper.Reset()

	got, err := New(gomodule.GoModule{Root: filepath.Join(root, "mod"), CallingDir: "."})
	if err != nil {
		t.Fatal(err)
	}

	want := Diff{"pkg/a.go": {{StartLine: 4, EndLine: 4}}, "pkg/new.go": {{StartLine: 1, EndLine: 3}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// On a case-insensitive file system the module may be entered with other
// letter case than jj prints; its files must still be found.
func TestJJDiff_ModuleEnteredWithOtherCase(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "mod")
	target := filepath.Join(root, "MOD")
	if _, err := os.Stat(target); err != nil {
		t.Skip("case-sensitive file system")
	}
	m := &mock{output: []byte(addLine("go.mod") + addLine("mod/pkg/a.go"))}

	got, err := jjDiff(m.call, repo{root: root, jj: true}, target, "base")
	if err != nil {
		t.Fatal(err)
	}

	if want := (Diff{"pkg/a.go": {{StartLine: 4, EndLine: 4}}}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The same on any file system: the two spellings are linked, so both name one
// folder.
func TestJJDiff_ModuleLinkedInOtherCase(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "mod")
	target := filepath.Join(root, "MOD")
	if _, err := os.Stat(target); err == nil {
		t.Skip("case-insensitive file system")
	}
	if err := os.Symlink(filepath.Join(root, "mod"), target); err != nil {
		t.Skipf("cannot make a symbolic link: %v", err)
	}
	m := &mock{output: []byte(addLine("go.mod") + addLine("mod/pkg/a.go"))}

	got, err := jjDiff(m.call, repo{root: root, jj: true}, target, "base")
	if err != nil {
		t.Fatal(err)
	}

	if want := (Diff{"pkg/a.go": {{StartLine: 4, EndLine: 4}}}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// On a case-sensitive file system a sibling that differs only in case is
// another folder, and its files are not the module's.
func TestJJDiff_SiblingInOtherCase(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "mod", "Mod")
	if entries, _ := os.ReadDir(root); len(entries) != 2 {
		t.Skip("case-insensitive file system")
	}
	m := &mock{output: []byte(addLine("Mod/b.go") + addLine("mod/a.go"))}

	got, err := jjDiff(m.call, repo{root: root, jj: true}, filepath.Join(root, "mod"), "base")
	if err != nil {
		t.Fatal(err)
	}

	if want := (Diff{"a.go": {{StartLine: 4, EndLine: 4}}}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// A path shorter than the module's prefix, such as a file at the repository
// root, is not the module's and must not stop the search for it.
func TestJJDiff_ShortPathBeforeModule(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "mod/pkg")
	m := &mock{output: []byte(addLine("go.mod") + addLine("mod/pkg/a.go"))}

	got, err := jjDiff(m.call, repo{root: root, jj: true}, filepath.Join(root, "mod", "pkg"), "base")
	if err != nil {
		t.Fatal(err)
	}

	if want := (Diff{"a.go": {{StartLine: 4, EndLine: 4}}}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
