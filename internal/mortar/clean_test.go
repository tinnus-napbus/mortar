package mortar

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanRemovesUnmodifiedOutputAndKeepsCache(t *testing.T) {
	dir, config := cleanFixture(t)
	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	cacheFile := filepath.Join(dir, ".mortar", "keep")
	writeTestFile(t, cacheFile, "cache", 0o644)

	result, err := Clean(context.Background(), config, &bytes.Buffer{}, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Removed || result.Output != filepath.Join(dir, "dist") {
		t.Fatalf("unexpected result: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(dir, "dist")); !os.IsNotExist(err) {
		t.Fatalf("output still exists: %v", err)
	}
	assertTestFile(t, cacheFile, "cache")
}

func TestCleanRefusesModifiedOrExtraFiles(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, dir string)
		want   string
	}{
		{"modified", func(t *testing.T, dir string) {
			writeTestFile(t, filepath.Join(dir, "dist", "lib", "file.hoon"), "changed", 0o644)
		}, "modified"},
		{"extra", func(t *testing.T, dir string) {
			writeTestFile(t, filepath.Join(dir, "dist", "personal.txt"), "mine", 0o644)
		}, "extra"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, config := cleanFixture(t)
			if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
				t.Fatal(err)
			}
			tt.mutate(t, dir)
			_, err := Clean(context.Background(), config, &bytes.Buffer{}, BuildOptions{})
			if err == nil || !strings.Contains(err.Error(), "output has been modified") || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got error %v", err)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "dist")); statErr != nil {
				t.Fatalf("output was removed after refusal: %v", statErr)
			}
		})
	}
}

func TestCleanAllowsMissingTrackedFiles(t *testing.T) {
	dir, config := cleanFixture(t)
	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "dist", "lib", "file.hoon")); err != nil {
		t.Fatal(err)
	}
	result, err := Clean(context.Background(), config, &bytes.Buffer{}, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Removed {
		t.Fatalf("missing tracked file prevented clean: %+v", result)
	}
}

func TestCleanUsesSavedHashesInsteadOfCurrentSources(t *testing.T) {
	dir, config := cleanFixture(t)
	if _, err := Build(context.Background(), config, &bytes.Buffer{}, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "source")); err != nil {
		t.Fatal(err)
	}
	result, err := Clean(context.Background(), config, &bytes.Buffer{}, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Removed {
		t.Fatalf("clean did not remove recorded output: %+v", result)
	}
}

func TestCleanRefusesExistingOutputWithoutBuildRecord(t *testing.T) {
	dir, config := cleanFixture(t)
	writeTestFile(t, filepath.Join(dir, "dist", "unknown"), "user data", 0o644)
	_, err := Clean(context.Background(), config, &bytes.Buffer{}, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "no successful build record") {
		t.Fatalf("got error %v", err)
	}
	assertTestFile(t, filepath.Join(dir, "dist", "unknown"), "user data")
}

func TestCleanMissingOutputSucceeds(t *testing.T) {
	_, config := cleanFixture(t)
	result, err := Clean(context.Background(), config, &bytes.Buffer{}, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestCleanUsesOutputOverride(t *testing.T) {
	dir, config := cleanFixture(t)
	externalOutput := filepath.Join(t.TempDir(), "external-desk")
	options := BuildOptions{Output: externalOutput, State: filepath.Join(t.TempDir(), "external-state")}
	if _, err := Build(context.Background(), config, &bytes.Buffer{}, options); err != nil {
		t.Fatal(err)
	}
	if _, err := Clean(context.Background(), config, &bytes.Buffer{}, options); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(externalOutput); !os.IsNotExist(err) {
		t.Fatalf("overridden output still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dist")); !os.IsNotExist(err) {
		t.Fatalf("configured output was unexpectedly used: %v", err)
	}
}

func cleanFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "source", "lib", "file.hoon"), "expected", 0o644)
	config := filepath.Join(dir, "mortar.yaml")
	writeTestFile(t, config, `output: dist
local source:
  path: source
`, 0o644)
	return dir, config
}
