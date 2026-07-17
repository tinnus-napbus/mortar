package mortar

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type githubClient struct {
	http         *http.Client
	apiBase      string
	codeloadBase string
	token        string
}

func newGitHubClient() *githubClient {
	return &githubClient{
		http:         &http.Client{Timeout: 5 * time.Minute},
		apiBase:      "https://api.github.com",
		codeloadBase: "https://codeload.github.com",
		token:        os.Getenv("GITHUB_TOKEN"),
	}
}

func (g *githubClient) source(ctx context.Context, source GitHubSource, cache string) (string, string, error) {
	revision := source.Revision
	if revision == "" {
		var err error
		revision, err = g.resolve(ctx, source.Repo, source.Branch)
		if err != nil {
			return "", "", err
		}
	}

	parts := strings.Split(source.Repo, "/")
	dir := filepath.Join(cache, "github", parts[0], parts[1], revision)
	root := filepath.Join(dir, "source")
	if info, err := os.Stat(filepath.Join(dir, ".complete")); err == nil && !info.IsDir() {
		return root, revision, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", "", fmt.Errorf("clear incomplete cache entry %q: %w", dir, err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", "", fmt.Errorf("create GitHub source cache %q: %w", root, err)
	}
	archiveURL := fmt.Sprintf("%s/%s/tar.gz/%s", g.codeloadBase, source.Repo, url.PathEscape(revision))
	if err := g.downloadAndExtract(ctx, archiveURL, filepath.Join(dir, "archive.tar.gz"), root); err != nil {
		os.RemoveAll(dir)
		return "", "", fmt.Errorf("download github.com/%s at revision %s: %w", source.Repo, revision, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".complete"), []byte(revision+"\n"), 0o644); err != nil {
		return "", "", fmt.Errorf("mark GitHub source cache %q as complete: %w", dir, err)
	}
	return root, revision, nil
}

func (g *githubClient) resolve(ctx context.Context, repo, ref string) (string, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/commits/%s", g.apiBase, repo, url.PathEscape(ref))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("create GitHub request for branch %q in %s: %w", ref, repo, err)
	}
	g.setHeaders(req)
	resp, err := g.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("resolve branch %q for github.com/%s: %w", ref, repo, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", httpStatusError(resp)
	}
	var body struct {
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&body); err != nil {
		return "", fmt.Errorf("decode GitHub response for branch %q in %s: %w", ref, repo, err)
	}
	if body.SHA == "" {
		return "", fmt.Errorf("GitHub returned no revision for branch %q in %s", ref, repo)
	}
	if !revisionPattern.MatchString(body.SHA) {
		return "", fmt.Errorf("GitHub returned invalid revision %q for branch %q in %s", body.SHA, ref, repo)
	}
	return body.SHA, nil
}

func (g *githubClient) downloadAndExtract(ctx context.Context, archiveURL, archivePath, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return fmt.Errorf("create archive request: %w", err)
	}
	g.setHeaders(req)
	resp, err := g.http.Do(req)
	if err != nil {
		return fmt.Errorf("request archive: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return httpStatusError(resp)
	}
	tmp := archivePath + ".tmp"
	defer os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create temporary archive %q: %w", tmp, err)
	}
	_, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("save downloaded archive: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close downloaded archive: %w", closeErr)
	}
	if err := os.Rename(tmp, archivePath); err != nil {
		return fmt.Errorf("store downloaded archive at %q: %w", archivePath, err)
	}
	archive, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open downloaded archive %q: %w", archivePath, err)
	}
	defer archive.Close()
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("read gzip archive: %w", err)
	}
	defer gz.Close()
	return extractTar(tar.NewReader(gz), dest)
}

func (g *githubClient) setHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "mortar")
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
}

func httpStatusError(resp *http.Response) error {
	message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	detail := strings.TrimSpace(string(message))
	if detail == "" {
		return fmt.Errorf("GitHub request failed with %s", resp.Status)
	}
	return fmt.Errorf("GitHub request failed with %s: %s", resp.Status, detail)
}

func extractTar(tr *tar.Reader, dest string) error {
	type pendingSymlink struct {
		target, linkname string
	}
	var symlinks []pendingSymlink
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		// GitHub archives have one generated top-level directory. Strip it.
		parts := strings.SplitN(filepath.ToSlash(h.Name), "/", 2)
		if len(parts) < 2 || parts[1] == "" {
			continue
		}
		rel := filepath.Clean(filepath.FromSlash(parts[1]))
		if rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("archive contains unsafe path %q", h.Name)
		}
		target := filepath.Join(dest, rel)
		if !pathWithin(dest, target) {
			return fmt.Errorf("archive path escapes destination: %q", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(h.Mode)&0o777); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)&0o777)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, tr)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink:
			linkTarget := filepath.Clean(filepath.Join(filepath.Dir(target), filepath.FromSlash(h.Linkname)))
			if filepath.IsAbs(h.Linkname) || !pathWithin(dest, linkTarget) {
				return fmt.Errorf("archive symlink %q points outside the repository", h.Name)
			}
			symlinks = append(symlinks, pendingSymlink{target: target, linkname: h.Linkname})
		case tar.TypeLink:
			return fmt.Errorf("archive hard link is not supported: %q", h.Name)
		default:
			// Ignore metadata and special entries; devices are never extracted.
		}
	}
	// Create links only after regular files. This prevents archive entries from
	// using an earlier symlink as a parent directory and writing outside dest.
	for _, link := range symlinks {
		if err := os.MkdirAll(filepath.Dir(link.target), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(link.linkname, link.target); err != nil {
			return err
		}
	}
	return nil
}
