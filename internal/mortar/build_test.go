package mortar

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBuildLocalModules(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "base", "desk", "lib", "keep.hoon"), "base", 0o644)
	writeTestFile(t, filepath.Join(dir, "base", "desk", "lib", "skip.hoon"), "skip", 0o644)
	writeTestFile(t, filepath.Join(dir, "base", "desk", "mar", "thing.hoon"), "mar", 0o755)
	writeTestFile(t, filepath.Join(dir, "override", "lib", "keep.hoon"), "override", 0o644)
	if runtime.GOOS != "windows" {
		if err := os.Symlink("../mar/thing.hoon", filepath.Join(dir, "base", "desk", "lib", "linked.hoon")); err != nil {
			t.Fatal(err)
		}
	}
	config := `output: build/desk
local base:
  path: base
  root: desk
  include: [lib, mar]
  exclude: [lib/skip.hoon]
  priority: 10
local override:
  path: override
  include: [lib/keep.hoon]
  priority: 20
`
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), config, 0o644)

	result, err := Build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := 3; result.Files != want && runtime.GOOS != "windows" {
		t.Fatalf("got %d files, want %d", result.Files, want)
	}
	assertTestFile(t, filepath.Join(dir, "build", "desk", "lib", "keep.hoon"), "override")
	if _, err := os.Stat(filepath.Join(dir, "build", "desk", "lib", "skip.hoon")); !os.IsNotExist(err) {
		t.Fatalf("excluded file exists or unexpected error: %v", err)
	}
	if runtime.GOOS != "windows" {
		assertTestFile(t, filepath.Join(dir, "build", "desk", "lib", "linked.hoon"), "mar")
		info, err := os.Lstat(filepath.Join(dir, "build", "desk", "lib", "linked.hoon"))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("link was not materialized: info=%v err=%v", info, err)
		}
	}
}

func TestBuildEqualPriorityConflict(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "one", "same"), "1", 0o644)
	writeTestFile(t, filepath.Join(dir, "two", "same"), "2", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: out
local one: {path: one, priority: 1}
local two: {path: two, priority: 1}
`, 0o644)
	_, err := Build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "equal priority") {
		t.Fatalf("got error %v", err)
	}
}

func TestBuildMergesIntoExistingOutput(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "source", "same"), "same", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "new"), "new", 0o644)
	writeTestFile(t, filepath.Join(dir, "dist", "same"), "same", 0o600)
	writeTestFile(t, filepath.Join(dir, "dist", "extra"), "personal", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: dist
local source: {path: source}
`, 0o644)
	if _, err := Build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(dir, "dist", "same"), "same")
	assertTestFile(t, filepath.Join(dir, "dist", "new"), "new")
	assertTestFile(t, filepath.Join(dir, "dist", "extra"), "personal")
	info, err := os.Stat(filepath.Join(dir, "dist", "same"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("matching file was unnecessarily replaced: info=%v err=%v", info, err)
	}
}

func TestBuildRefusesModifiedOutputBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "source", "conflict"), "expected", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "missing"), "new", 0o644)
	writeTestFile(t, filepath.Join(dir, "dist", "conflict"), "modified", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: dist
local source: {path: source}
`, 0o644)
	_, err := Build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "warning: output has been modified") || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("got error %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "dist", "missing")); !os.IsNotExist(statErr) {
		t.Fatalf("build wrote files despite conflict: %v", statErr)
	}
}

func TestBuildReplacesLastSuccessfulBuildAndKeepsUnchangedFiles(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "mortar.yaml")
	writeTestFile(t, config, "output: dist\nlocal source: {path: source}\n", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "unchanged"), "same", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "changed"), "old", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "obsolete"), "remove me", 0o644)
	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}

	unchangedOutput := filepath.Join(dir, "dist", "unchanged")
	unchangedTime := time.Unix(1_000_000, 0)
	if err := os.Chtimes(unchangedOutput, unchangedTime, unchangedTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unchangedOutput, 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "dist", "personal"), "keep me", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "changed"), "new", 0o644)
	if err := os.Remove(filepath.Join(dir, "source", "obsolete")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "source", "added"), "added", 0o644)

	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, unchangedOutput, "same")
	info, err := os.Stat(unchangedOutput)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("unchanged file was unnecessarily rewritten: info=%v err=%v", info, err)
	}
	if !info.ModTime().Equal(unchangedTime) {
		t.Fatalf("unchanged file was rewritten: modification time is %v, want %v", info.ModTime(), unchangedTime)
	}
	assertTestFile(t, filepath.Join(dir, "dist", "changed"), "new")
	assertTestFile(t, filepath.Join(dir, "dist", "added"), "added")
	assertTestFile(t, filepath.Join(dir, "dist", "personal"), "keep me")
	if _, err := os.Stat(filepath.Join(dir, "dist", "obsolete")); !os.IsNotExist(err) {
		t.Fatalf("obsolete build file still exists: %v", err)
	}
}

func TestBuildRefusesModifiedFileFromLastSuccessfulBuildBeforeChangingOutput(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "mortar.yaml")
	writeTestFile(t, config, "output: dist\nlocal source: {path: source}\n", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "tracked"), "original", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "obsolete"), "old", 0o644)
	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, filepath.Join(dir, "dist", "tracked"), "user edit", 0o644)
	if err := os.Remove(filepath.Join(dir, "source", "tracked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "source", "obsolete")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "source", "new"), "new", 0o644)
	_, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "warning: files from the last successful build have been modified") ||
		!strings.Contains(err.Error(), "tracked") {
		t.Fatalf("got error %v", err)
	}
	assertTestFile(t, filepath.Join(dir, "dist", "tracked"), "user edit")
	assertTestFile(t, filepath.Join(dir, "dist", "obsolete"), "old")
	if _, statErr := os.Stat(filepath.Join(dir, "dist", "new")); !os.IsNotExist(statErr) {
		t.Fatalf("build changed output despite modified tracked file: %v", statErr)
	}
}

func TestBuildAllowsDeletedFilesFromLastSuccessfulBuild(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "mortar.yaml")
	writeTestFile(t, config, "output: dist\nlocal source: {path: source}\n", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "still-needed"), "restore", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "obsolete"), "old", 0o644)
	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "dist", "still-needed")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "dist", "obsolete")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "source", "still-needed"), "replacement", 0o644)
	if err := os.Remove(filepath.Join(dir, "source", "obsolete")); err != nil {
		t.Fatal(err)
	}

	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(dir, "dist", "still-needed"), "replacement")
	if _, err := os.Stat(filepath.Join(dir, "dist", "obsolete")); !os.IsNotExist(err) {
		t.Fatalf("deleted obsolete file was recreated: %v", err)
	}
}

func TestBuildHandlesTrackedFileDirectoryTransitions(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "mortar.yaml")
	writeTestFile(t, config, "output: dist\nlocal source: {path: source}\n", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "file-to-dir"), "old file", 0o644)
	writeTestFile(t, filepath.Join(dir, "source", "dir-to-file", "child"), "old child", 0o644)
	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(filepath.Join(dir, "source", "file-to-dir")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "source", "file-to-dir", "child"), "new child", 0o644)
	if err := os.RemoveAll(filepath.Join(dir, "source", "dir-to-file")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "source", "dir-to-file"), "new file", 0o644)

	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(dir, "dist", "file-to-dir", "child"), "new child")
	assertTestFile(t, filepath.Join(dir, "dist", "dir-to-file"), "new file")
}

func TestMissingPriorityIsAllowedWithoutCollision(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "source", "file"), "x", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: out
local source:
  path: source
`, 0o644)
	if _, err := Build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(dir, "out", "file"), "x")
}

func TestMissingPriorityCollisionFailsWithFileList(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []string{"first.hoon", "second.hoon"} {
		writeTestFile(t, filepath.Join(dir, "one", file), "one", 0o644)
		writeTestFile(t, filepath.Join(dir, "two", file), "two", 0o644)
	}
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: out
local one: {path: one, priority: 10}
local two: {path: two}
`, 0o644)
	_, err := Build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "warning: priority is required for colliding files") ||
		!strings.Contains(err.Error(), "first.hoon") || !strings.Contains(err.Error(), "second.hoon") ||
		!strings.Contains(err.Error(), "missing priority: two") {
		t.Fatalf("got error %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "out")); !os.IsNotExist(statErr) {
		t.Fatalf("build wrote output despite collision: %v", statErr)
	}
}

func TestTopLevelGitHubModuleParsing(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: desks/base
github base:
  repo: urbit/urbit
  branch: master
  revision: 0123456789abcdef0123456789abcdef01234567
  root: pkg/base-dev
  include: [lib]
`, 0o644)
	cfg, _, err := loadConfig(filepath.Join(dir, "mortar.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Modules) != 1 || cfg.Modules[0].Name != "base" || cfg.Modules[0].GitHub == nil {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.Output != "desks/base" || cfg.Modules[0].GitHub.Repo != "urbit/urbit" {
		t.Fatalf("unexpected module: %+v", cfg.Modules[0])
	}
}

func TestGitHubBranchIsRequiredAndTagIsUnsupported(t *testing.T) {
	tests := []struct {
		name, module, want string
	}{
		{
			name: "missing branch",
			module: `repo: acme/desk
  revision: 0123456789abcdef0123456789abcdef01234567`,
			want: "branch is required",
		},
		{
			name: "tag field",
			module: `repo: acme/desk
  branch: main
  tag: v1`,
			want: `field "tag" is not valid`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, filepath.Join(dir, "mortar.yaml"), "output: dist\ngithub dependency:\n  "+tt.module+"\n", 0o644)
			_, _, err := loadConfig(filepath.Join(dir, "mortar.yaml"))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got error %v", err)
			}
		})
	}
}

func TestExampleConfigurationIsValid(t *testing.T) {
	cfg, _, err := loadConfig(filepath.Join("..", "..", "mortar.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Output != "dist" || len(cfg.Modules) != 2 {
		t.Fatalf("unexpected example config: %+v", cfg)
	}
}

func TestOutputIsRequired(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "source", "file"), "x", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `local source:
  path: source
`, 0o644)
	_, _, err := loadConfig(filepath.Join(dir, "mortar.yaml"))
	if err == nil || !strings.Contains(err.Error(), "output is required") {
		t.Fatalf("got error %v", err)
	}
}

func TestBuildMissingConfigReportsConfigurationError(t *testing.T) {
	config := filepath.Join(t.TempDir(), "mortar.yaml")
	_, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("configuration file %q was not found", config)) {
		t.Fatalf("got error %v", err)
	}
	if strings.Contains(err.Error(), "revision") || strings.Contains(err.Error(), "pin") {
		t.Fatalf("missing configuration was mislabeled as a revision error: %v", err)
	}
}

func TestOutputMustBeScalar(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "source", "file"), "x", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: {source: out}
local source: {path: source}
`, 0o644)
	_, _, err := loadConfig(filepath.Join(dir, "mortar.yaml"))
	if err == nil || !strings.Contains(err.Error(), "output must be a directory path") {
		t.Fatalf("got error %v", err)
	}
}

func TestLocalModuleMayUseProjectRoot(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "src", "file"), "x", 0o644)
	writeTestFile(t, filepath.Join(dir, "out", "stale"), "old", 0o644)
	writeTestFile(t, filepath.Join(dir, ".mortar", "private"), "cache", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: out
local project:
  path: .
  include: [src]
`, 0o644)
	if _, err := Build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(dir, "out", "src", "file"), "x")
	assertTestFile(t, filepath.Join(dir, "out", "stale"), "old")
	if _, err := os.Stat(filepath.Join(dir, "out", "out", "stale")); !os.IsNotExist(err) {
		t.Fatalf("old output was copied into itself: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "out", ".mortar", "private")); !os.IsNotExist(err) {
		t.Fatalf("mortar cache was copied into output: %v", err)
	}
}

func TestModulesMayUseSeparatePrefixes(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "one", "file"), "one", 0o644)
	writeTestFile(t, filepath.Join(dir, "two", "file"), "two", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `
output: desks
local one:
  path: one
  prefix: one
local two:
  path: two
  prefix: two
`, 0o644)
	result, err := Build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Output != filepath.Join(dir, "desks") || result.Files != 2 {
		t.Fatalf("unexpected result: %+v", result)
	}
	assertTestFile(t, filepath.Join(dir, "desks", "one", "file"), "one")
	assertTestFile(t, filepath.Join(dir, "desks", "two", "file"), "two")
}

func TestPrefixCannotEscapeOutput(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "one", "file"), "one", 0o644)
	writeTestFile(t, filepath.Join(dir, "two", "file"), "two", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `
output: dist
local one: {path: one, prefix: ../outside}
`, 0o644)
	_, _, err := loadConfig(filepath.Join(dir, "mortar.yaml"))
	if err == nil || !strings.Contains(err.Error(), "must stay within") {
		t.Fatalf("got error %v", err)
	}
}

func TestPrefixedFileDirectoryCollisionFailsBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "one", "foo"), "file", 0o644)
	writeTestFile(t, filepath.Join(dir, "two", "bar"), "nested", 0o644)
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: dist
local one: {path: one}
local two: {path: two, prefix: foo}
`, 0o644)
	_, err := Build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "needs it as a directory") ||
		!strings.Contains(err.Error(), `module "one"`) || !strings.Contains(err.Error(), `module "two"`) {
		t.Fatalf("got error %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "dist")); !os.IsNotExist(statErr) {
		t.Fatalf("build wrote output despite structural conflict: %v", statErr)
	}
}

func writeTestFile(t *testing.T, name, contents string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(contents), mode); err != nil {
		t.Fatal(err)
	}
}

func assertTestFile(t *testing.T, name, want string) {
	t.Helper()
	got, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", name, got, want)
	}
}

func TestExtractTarRejectsEscapesAndMaterializesSafely(t *testing.T) {
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	if err := tw.WriteHeader(&tar.Header{Name: "repo/link", Typeflag: tar.TypeSymlink, Linkname: "../../outside"}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	err := extractTar(tar.NewReader(bytes.NewReader(archive.Bytes())), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("got error %v", err)
	}
}
