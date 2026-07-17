package mortar

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type buildManifest struct {
	Output string            `json:"output"`
	Files  map[string]string `json:"files"`
}

func buildManifestPath(stateDir, output string) string {
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(filepath.Clean(output))))
	return filepath.Join(stateDir, "builds", key, "manifest.json")
}

func loadBuildManifest(filename, output string) (*buildManifest, error) {
	contents, err := os.ReadFile(filename)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read build record %q: %w", filename, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	var manifest buildManifest
	if err := decoder.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("read build record %q: invalid JSON: %w", filename, err)
	}
	if err := ensureJSONEnd(decoder); err != nil {
		return nil, fmt.Errorf("read build record %q: %w", filename, err)
	}
	if filepath.Clean(manifest.Output) != filepath.Clean(output) {
		return nil, fmt.Errorf("build record %q belongs to output %q, not %q", filename, manifest.Output, output)
	}
	if manifest.Files == nil {
		return nil, fmt.Errorf("build record %q has no files map", filename)
	}
	for path, hash := range manifest.Files {
		if err := validateManifestPath(path); err != nil {
			return nil, fmt.Errorf("build record %q: %w", filename, err)
		}
		decoded, err := hex.DecodeString(hash)
		if err != nil || len(decoded) != sha256.Size {
			return nil, fmt.Errorf("build record %q: file %q has invalid SHA-256 hash %q", filename, path, hash)
		}
	}
	return &manifest, nil
}

func ensureJSONEnd(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple JSON values are not supported")
		}
		return fmt.Errorf("invalid trailing data: %w", err)
	}
	return nil
}

func validateManifestPath(path string) error {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(path)))
	if path == "" || path == "." || clean != path || filepath.IsAbs(filepath.FromSlash(path)) || path == ".." || strings.HasPrefix(path, "../") {
		return fmt.Errorf("file path %q is unsafe", path)
	}
	return nil
}

type stagedBuildManifest struct {
	filename string
	tmpName  string
}

func stageBuildManifest(filename string, manifest buildManifest) (*stagedBuildManifest, error) {
	contents, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode build record: %w", err)
	}
	contents = append(contents, '\n')
	dir := filepath.Dir(filename)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create build record directory %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".manifest-*.json")
	if err != nil {
		return nil, fmt.Errorf("create temporary build record in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	writeErr := func() error {
		if _, err := tmp.Write(contents); err != nil {
			return err
		}
		if err := tmp.Chmod(0o644); err != nil {
			return err
		}
		return tmp.Close()
	}()
	if writeErr != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return nil, fmt.Errorf("write temporary build record: %w", writeErr)
	}
	return &stagedBuildManifest{filename: filename, tmpName: tmpName}, nil
}

func (staged *stagedBuildManifest) commit() error {
	if err := os.Rename(staged.tmpName, staged.filename); err != nil {
		return fmt.Errorf("replace build record %q: %w", staged.filename, err)
	}
	staged.tmpName = ""
	return nil
}

func (staged *stagedBuildManifest) discard() {
	if staged.tmpName != "" {
		_ = os.Remove(staged.tmpName)
	}
}

func sortedManifestPaths(files map[string]string) []string {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func fileHashString(path string) (string, error) {
	hash, err := hashFile(path)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash[:]), nil
}
