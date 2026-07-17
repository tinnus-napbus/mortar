package mortar

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type CleanResult struct {
	Output  string
	Removed bool
}

// Clean removes the configured output only when its files exactly match the
// current build plan and no additional files are present. Mortar's cache is
// retained.
func Clean(_ context.Context, configFile string, _ io.Writer, options BuildOptions) (CleanResult, error) {
	_, _, output, stateDir, err := loadBuildPaths(configFile, options)
	if err != nil {
		return CleanResult{}, err
	}
	var problems []string
	info, err := os.Lstat(output)
	if os.IsNotExist(err) {
		return CleanResult{Output: output}, nil
	}
	if err != nil {
		return CleanResult{}, fmt.Errorf("inspect output directory %q: %w", output, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		problems = append(problems, output+" (expected a real directory, not a file or symlink)")
	} else {
		manifestPath := buildManifestPath(stateDir, output)
		manifest, err := loadBuildManifest(manifestPath, output)
		if err != nil {
			return CleanResult{}, err
		}
		if manifest == nil {
			return CleanResult{}, fmt.Errorf("warning: cannot safely clean output %q because no successful build record exists at %q", output, manifestPath)
		}
		walkErr := filepath.WalkDir(output, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == output || entry.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(output, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			expectedHash, wanted := manifest.Files[rel]
			if !wanted {
				problems = append(problems, path+" (extra file)")
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				problems = append(problems, path+" (expected a regular file)")
				return nil
			}
			hash, err := fileHashString(path)
			if err != nil {
				return err
			}
			if hash != expectedHash {
				problems = append(problems, path+" (contents differ from the last successful build)")
			}
			return nil
		})
		if walkErr != nil {
			return CleanResult{}, fmt.Errorf("inspect output directory %q before cleaning: %w", output, walkErr)
		}
	}
	if len(problems) != 0 {
		sort.Strings(problems)
		return CleanResult{}, fmt.Errorf("warning: output has been modified or contains unexpected files, so it was not removed:\n  - %s", strings.Join(problems, "\n  - "))
	}
	if err := os.RemoveAll(output); err != nil {
		return CleanResult{}, fmt.Errorf("remove output directory %q: %w", output, err)
	}
	return CleanResult{Output: output, Removed: true}, nil
}
