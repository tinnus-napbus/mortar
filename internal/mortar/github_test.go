package mortar

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestGitHubSourceResolvesAndCachesTarball(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/repos/acme/desk/commits/main":
			fmt.Fprintf(w, `{"sha":%q}`, revision)
		case "/acme/desk/tar.gz/" + revision:
			w.Header().Set("Content-Type", "application/gzip")
			gz := gzip.NewWriter(w)
			tw := tar.NewWriter(gz)
			body := []byte("hello")
			_ = tw.WriteHeader(&tar.Header{Name: "desk-sha/lib/file.hoon", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
			_, _ = tw.Write(body)
			_ = tw.Close()
			_ = gz.Close()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := newGitHubClient()
	client.apiBase = server.URL
	client.codeloadBase = server.URL
	cache := t.TempDir()
	root, _, err := client.source(context.Background(), GitHubSource{Repo: "acme/desk", Branch: "main"}, cache)
	if err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(root, "lib", "file.hoon"), "hello")

	// A pinned revision should reuse the extracted cache without a network call.
	server.Close()
	root, _, err = client.source(context.Background(), GitHubSource{Repo: "acme/desk", Branch: "main", Revision: revision}, cache)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 2 {
		t.Fatalf("got %d HTTP requests, want 2", requests)
	}
	if _, err := os.Stat(filepath.Join(root, "lib", "file.hoon")); err != nil {
		t.Fatal(err)
	}
}

func TestBuildPinsMissingRevisionFromRequiredBranch(t *testing.T) {
	const revision = "abcdef0123456789abcdef0123456789abcdef01"
	archive := repositoryArchive(t, map[string]string{"lib/file.hoon": "hello"})
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/repos/acme/desk/commits/main":
			fmt.Fprintf(w, `{"sha":%q}`, revision)
		case "/acme/desk/tar.gz/" + revision:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "mortar.yaml")
	writeTestFile(t, configPath, `output: dist
github dependency:
  repo: acme/desk
  branch: main
`, 0o644)
	client := newGitHubClient()
	client.apiBase = server.URL
	client.codeloadBase = server.URL
	state := &buildState{github: client, activeRecursive: make(map[string]bool)}
	external := t.TempDir()
	outputOverride := filepath.Join(external, "desk-output")
	stateOverride := filepath.Join(external, "mortar-state")
	result, err := build(context.Background(), configPath, &bytes.Buffer{}, state, BuildOptions{Output: outputOverride, State: stateOverride})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := loadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Modules[0].GitHub.Revision != revision {
		t.Fatalf("revision was not pinned: %+v", cfg.Modules[0].GitHub)
	}
	if requests != 2 {
		t.Fatalf("got %d requests, want one resolution and one tarball", requests)
	}
	if result.Output != outputOverride {
		t.Fatalf("output override was not used: %+v", result)
	}
	assertTestFile(t, filepath.Join(outputOverride, "lib", "file.hoon"), "hello")
	if _, err := os.Stat(filepath.Join(stateOverride, "github", "acme", "desk", revision, "archive.tar.gz")); err != nil {
		t.Fatalf("state override was not used: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".mortar")); !os.IsNotExist(err) {
		t.Fatalf("default state directory was created: %v", err)
	}
}
