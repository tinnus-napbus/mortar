package mortar

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecursiveGitHubModuleBuildsTarballConfiguration(t *testing.T) {
	const revision = "1111111111111111111111111111111111111111"
	archive := repositoryArchive(t, map[string]string{
		"mortar.release.yaml": `output: built
local payload:
  path: source
`,
		"source/lib/from-nested.hoon": "nested result",
		"source/ignored.txt":          "not included",
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/acme/wrapper/tar.gz/"+revision {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(archive)
	}))
	defer server.Close()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: dist
github wrapper:
  repo: acme/wrapper
  branch: main
  revision: `+revision+`
  recursive: true
  config: mortar.release.yaml
  include: [lib]
  prefix: built
github raw:
  repo: acme/wrapper
  branch: main
  revision: `+revision+`
  prefix: raw
`, 0o644)
	client := newGitHubClient()
	client.codeloadBase = server.URL
	state := &buildState{github: client, activeRecursive: make(map[string]bool)}
	result, err := build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, state, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Files != 4 {
		t.Fatalf("unexpected result: %+v", result)
	}
	assertTestFile(t, filepath.Join(dir, "dist", "built", "lib", "from-nested.hoon"), "nested result")
	assertTestFile(t, filepath.Join(dir, "dist", "raw", "source", "lib", "from-nested.hoon"), "nested result")
	if _, err := os.Stat(filepath.Join(dir, "dist", "raw", "built")); !os.IsNotExist(err) {
		t.Fatalf("recursive build contaminated canonical tarball source: %v", err)
	}
}

func TestRecursiveGitHubModuleDetectsDependencyCycle(t *testing.T) {
	const revision = "2222222222222222222222222222222222222222"
	archive := repositoryArchive(t, map[string]string{
		"mortar.yaml": `output: built
github cycle:
  repo: acme/cycle
  branch: main
  revision: ` + revision + `
  recursive: true
`,
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "mortar.yaml"), `output: dist
github cycle:
  repo: acme/cycle
  branch: main
  revision: `+revision+`
  recursive: true
`, 0o644)
	client := newGitHubClient()
	client.codeloadBase = server.URL
	state := &buildState{github: client, activeRecursive: make(map[string]bool)}
	_, err := build(context.Background(), filepath.Join(dir, "mortar.yaml"), &bytes.Buffer{}, state, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "dependency cycle") {
		t.Fatalf("got error %v", err)
	}
}

func repositoryArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	for name, contents := range files {
		body := []byte(contents)
		if err := tw.WriteHeader(&tar.Header{Name: "repo-revision/" + name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}
