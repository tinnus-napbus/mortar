package mortar

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateReplacesAndAddsBranchRevisions(t *testing.T) {
	const newRevision = "abcdef0123456789abcdef0123456789abcdef01"
	dir := t.TempDir()
	configPath := filepath.Join(dir, "mortar.yaml")
	config := `# project output
output: dist

github first:
  repo: acme/desk
  branch: main # keep this branch
  revision: 0123456789abcdef0123456789abcdef01234567

github second:
  repo: acme/desk
  branch: develop

github pinned:
  repo: acme/desk
  branch: stable
  revision: 0123456789abcdef0123456789abcdef01234567
`
	writeTestFile(t, configPath, config, 0o640)

	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/repos/acme/desk/commits/main" && r.URL.Path != "/repos/acme/desk/commits/develop" && r.URL.Path != "/repos/acme/desk/commits/stable" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"sha":%q}`, newRevision)
	}))
	defer server.Close()
	client := newGitHubClient()
	client.apiBase = server.URL

	result, err := updateWithClient(context.Background(), configPath, &bytes.Buffer{}, client, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(result.Modules, ",") != "first,pinned,second" || requests != 3 {
		t.Fatalf("unexpected result %+v with %d requests", result, requests)
	}
	cfg, _, err := loadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	modules := make(map[string]Module)
	for _, module := range cfg.Modules {
		modules[module.Name] = module
	}
	if modules["first"].GitHub.Revision != newRevision || modules["second"].GitHub.Revision != newRevision {
		t.Fatalf("revisions were not updated: %+v", modules)
	}
	if modules["pinned"].GitHub.Revision != newRevision {
		t.Fatalf("pinned module was not refreshed: %+v", modules["pinned"])
	}
	contents, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	wantContents := strings.ReplaceAll(config, "0123456789abcdef0123456789abcdef01234567", newRevision)
	wantContents = strings.Replace(wantContents, "github second:\n", "github second:\n  revision: "+newRevision+"\n", 1)
	if string(contents) != wantContents {
		t.Fatalf("update changed formatting outside revision fields:\ngot:\n%s\nwant:\n%s", contents, wantContents)
	}
	info, err := os.Stat(configPath)
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode was not preserved: info=%v err=%v", info, err)
	}
}

func TestUpdatePreservesFlowStyleAndQuotedRevision(t *testing.T) {
	const oldRevision = "0123456789abcdef0123456789abcdef01234567"
	const newRevision = "abcdef0123456789abcdef0123456789abcdef01"
	dir := t.TempDir()
	configPath := filepath.Join(dir, "mortar.yaml")
	config := "output: dist\n\ngithub existing: {repo: acme/desk, branch: main, revision: '" + oldRevision + "'}\n\ngithub missing: {repo: acme/desk, branch: next}\n"
	writeTestFile(t, configPath, config, 0o644)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"sha":%q}`, newRevision)
	}))
	defer server.Close()
	client := newGitHubClient()
	client.apiBase = server.URL
	if _, err := updateWithClient(context.Background(), configPath, &bytes.Buffer{}, client, "", false); err != nil {
		t.Fatal(err)
	}

	contents, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "output: dist\n\ngithub existing: {repo: acme/desk, branch: main, revision: '" + newRevision + "'}\n\ngithub missing: {repo: acme/desk, branch: next, revision: " + newRevision + "}\n"
	if string(contents) != want {
		t.Fatalf("flow-style formatting changed:\ngot:\n%s\nwant:\n%s", contents, want)
	}
}

func TestUpdateFailureLeavesConfigUnchanged(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "mortar.yaml")
	config := `output: dist
github first:
  repo: acme/desk
  branch: main
`
	writeTestFile(t, configPath, config, 0o644)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusBadGateway)
	}))
	defer server.Close()
	client := newGitHubClient()
	client.apiBase = server.URL

	if _, err := updateWithClient(context.Background(), configPath, &bytes.Buffer{}, client, "", false); err == nil {
		t.Fatal("update unexpectedly succeeded")
	}
	contents, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != config {
		t.Fatalf("configuration changed after failure:\n%s", contents)
	}
}

func TestUpdateMayTargetOneModule(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "mortar.yaml")
	const oldRevision = "0123456789abcdef0123456789abcdef01234567"
	const newRevision = "abcdef0123456789abcdef0123456789abcdef01"
	config := `output: dist
github first:
  repo: acme/desk
  branch: main
  revision: ` + oldRevision + `
github second:
  repo: acme/desk
  branch: develop
  revision: ` + oldRevision + `
`
	writeTestFile(t, configPath, config, 0o644)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		fmt.Fprintf(w, `{"sha":%q}`, newRevision)
	}))
	defer server.Close()
	client := newGitHubClient()
	client.apiBase = server.URL
	result, err := updateWithClient(context.Background(), configPath, &bytes.Buffer{}, client, "first", false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(result.Modules, ",") != "first" || requests != 1 {
		t.Fatalf("unexpected updates: %+v", result)
	}
	cfg, _, err := loadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Modules[0].GitHub.Revision != newRevision || cfg.Modules[1].GitHub.Revision != oldRevision {
		t.Fatalf("targeting changed the wrong modules: %+v", cfg.Modules)
	}
}
