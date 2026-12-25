package diff

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
)

func TestFindRepo(t *testing.T) {
	type layout struct {
		dirs  []string
		files []string
	}
	tests := []struct {
		name   string
		layout layout
		// want holds root relative to the temp dir, so "." is the temp dir itself.
		want repo
	}{
		{name: "git directory", layout: layout{dirs: []string{".git"}}, want: repo{root: ".", git: true}},
		{name: "git file of a worktree", layout: layout{files: []string{".git"}}, want: repo{root: ".", git: true}},
		{name: "colocated", layout: layout{dirs: []string{".jj", ".git"}}, want: repo{root: ".", jj: true, git: true}},
		{name: "nearest wins", layout: layout{dirs: []string{"a/.jj", ".git"}}, want: repo{root: "a", jj: true}},
		{name: "jj must be a directory", layout: layout{dirs: []string{".git"}, files: []string{"a/.jj"}}, want: repo{root: ".", git: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			mkdirs(t, tmp, append(tt.layout.dirs, "a/b")...)
			for _, f := range tt.layout.files {
				if err := os.WriteFile(filepath.Join(tmp, f), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			got, err := findRepo(filepath.Join(tmp, "a", "b"))
			if err != nil {
				t.Fatal(err)
			}

			want := tt.want
			want.root = filepath.Join(tmp, want.root)
			if got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestFindRepo_NoRepository(t *testing.T) {
	dir := t.TempDir()

	_, err := findRepo(dir)

	if err == nil || !strings.Contains(err.Error(), "there is none above "+dir) {
		t.Errorf("want the no-repository error, got %v", err)
	}
}

func TestRepoDir(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, ".git", "services/api")
	for _, want := range []string{".", filepath.Join("services", "api")} {
		if got, err := RepoDir(filepath.Join(root, want)); err != nil || got != want {
			t.Errorf("want %s, got %s and %v", want, got, err)
		}
	}
	if _, err := RepoDir(t.TempDir()); err == nil || !strings.Contains(err.Error(), "there is none above") {
		t.Errorf("want the no-repository error, got %v", err)
	}
}

func TestRepoDirOfAMissingDirectory(t *testing.T) {
	if _, err := RepoDir(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("want the error of a missing directory, got %v", err)
	}
}

func TestRepoDirThroughASymlinkFromOutsideTheRepository(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, ".git", "services/api")
	link := filepath.Join(t.TempDir(), "api")
	if err := os.Symlink(filepath.Join(root, "services", "api"), link); err != nil {
		t.Skipf("cannot make a symbolic link: %v", err)
	}

	got, err := RepoDir(link)

	if want := filepath.Join("services", "api"); err != nil || got != want {
		t.Errorf("want %s, got %s and %v", want, got, err)
	}
}

func mkdirs(t *testing.T, root string, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o750); err != nil {
			t.Fatal(err)
		}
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
