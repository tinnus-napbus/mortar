package mortar

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Result struct {
	Files   int
	Modules int
	Output  string
}

// BuildOptions override paths from the top-level configuration. Relative
// override paths are resolved from the process working directory.
type BuildOptions struct {
	Output string
	State  string
}

type candidate struct {
	source   string
	module   string
	priority *int
	mode     fs.FileMode
}

func Build(ctx context.Context, configFile string, log io.Writer, options BuildOptions) (Result, error) {
	return build(ctx, configFile, log, &buildState{
		github:          newGitHubClient(),
		activeRecursive: make(map[string]bool),
	}, options)
}

type buildState struct {
	github          *githubClient
	activeRecursive map[string]bool
}

type buildPlan struct {
	files    map[string]candidate
	output   string
	manifest string
	modules  int
}

func build(ctx context.Context, configFile string, log io.Writer, state *buildState, options BuildOptions) (Result, error) {
	plan, err := planBuild(ctx, configFile, log, state, true, options)
	if err != nil {
		return Result{}, err
	}
	return applyBuildPlan(plan)
}

func planBuild(ctx context.Context, configFile string, log io.Writer, state *buildState, autoPin bool, options BuildOptions) (*buildPlan, error) {
	if autoPin {
		if _, err := updateWithClient(ctx, configFile, log, state.github, "", true); err != nil {
			return nil, err
		}
	}
	return createBuildPlan(ctx, configFile, log, state, options)
}

func createBuildPlan(ctx context.Context, configFile string, log io.Writer, state *buildState, options BuildOptions) (*buildPlan, error) {
	cfg, base, output, cache, err := loadBuildPaths(configFile, options)
	if err != nil {
		return nil, err
	}
	providers := make(map[string][]candidate)

	for _, module := range cfg.Modules {
		if module.GitHub == nil {
			fmt.Fprintf(log, "Collecting local module %q from %q\n", module.Name, module.Path)
		} else {
			ref := "revision " + module.GitHub.Revision
			if module.GitHub.Revision == "" {
				ref = "branch " + module.GitHub.Branch
			}
			fmt.Fprintf(log, "Collecting GitHub module %q from github.com/%s at %s\n", module.Name, module.GitHub.Repo, ref)
		}
		source := ""
		revision := ""
		if module.Path != "" {
			source, err = projectPath(base, module.Path, true)
		} else {
			source, revision, err = state.github.source(ctx, *module.GitHub, cache)
		}
		if err != nil {
			return nil, fmt.Errorf("module %q: %w", module.Name, err)
		}
		if module.Path != "" && (pathWithin(cache, source) || pathWithin(output, source)) {
			return nil, fmt.Errorf("module %q: local source %q must not be inside output %q or state %q", module.Name, source, output, cache)
		}
		if module.GitHub != nil && module.GitHub.Recursive {
			configName := module.GitHub.Config
			if configName == "" {
				configName = "mortar.yaml"
			}
			identity := module.GitHub.Repo + "@" + revision + "#" + configName
			if state.activeRecursive[identity] {
				return nil, fmt.Errorf("module %q: recursive dependency cycle detected at %s", module.Name, identity)
			}
			state.activeRecursive[identity] = true
			workspaceSource, workspaceErr := recursiveWorkspace(source, cache, module.GitHub.Repo, revision, configName)
			if workspaceErr != nil {
				delete(state.activeRecursive, identity)
				return nil, fmt.Errorf("module %q: prepare recursive build workspace: %w", module.Name, workspaceErr)
			}
			source = workspaceSource
			nestedConfig := filepath.Join(source, filepath.FromSlash(configName))
			if !pathWithin(source, nestedConfig) {
				delete(state.activeRecursive, identity)
				return nil, fmt.Errorf("module %q: recursive config path %q escapes the repository", module.Name, configName)
			}
			fmt.Fprintf(log, "Building recursive module %q using %q\n", module.Name, configName)
			nested, nestedErr := build(ctx, nestedConfig, log, state, BuildOptions{})
			delete(state.activeRecursive, identity)
			if nestedErr != nil {
				return nil, fmt.Errorf("module %q: recursive build failed: %w", module.Name, nestedErr)
			}
			source = nested.Output
		}
		root := filepath.Join(source, filepath.FromSlash(module.Root))
		if !pathWithin(source, root) {
			return nil, fmt.Errorf("module %q: root %q escapes the module source", module.Name, module.Root)
		}
		if info, statErr := os.Stat(root); statErr != nil || !info.IsDir() {
			if statErr == nil {
				statErr = fmt.Errorf("not a directory")
			}
			rootName := module.Root
			if rootName == "" {
				rootName = "."
			}
			return nil, fmt.Errorf("module %q: root %q is unavailable: %w", module.Name, rootName, statErr)
		}
		var ignored []string
		if module.Path != "" {
			ignored = []string{cache, output}
		}
		found, collectErr := collectModule(root, module, source, ignored...)
		if collectErr != nil {
			return nil, fmt.Errorf("module %q: %w", module.Name, collectErr)
		}
		for dest, item := range found {
			if module.Prefix != "" {
				dest = filepath.ToSlash(filepath.Join(filepath.FromSlash(module.Prefix), filepath.FromSlash(dest)))
			}
			providers[dest] = append(providers[dest], item)
		}
	}
	files, err := resolveProviders(providers)
	if err != nil {
		return nil, err
	}
	if err := validateCandidateTree(files); err != nil {
		return nil, err
	}

	return &buildPlan{
		files:    files,
		output:   output,
		manifest: buildManifestPath(cache, output),
		modules:  len(cfg.Modules),
	}, nil
}

func loadBuildPaths(configFile string, options BuildOptions) (Config, string, string, string, error) {
	cfg, base, err := loadConfig(configFile)
	if err != nil {
		return Config{}, "", "", "", err
	}
	cache := filepath.Join(base, ".mortar")
	if options.State != "" {
		cache, err = overridePath(options.State)
		if err != nil {
			return Config{}, "", "", "", fmt.Errorf("invalid --state directory %q: %w", options.State, err)
		}
	}
	var output string
	if options.Output != "" {
		output, err = overridePath(options.Output)
	} else {
		output, err = projectPath(base, cfg.Output, false)
	}
	if err != nil {
		if options.Output != "" {
			return Config{}, "", "", "", fmt.Errorf("invalid --output directory %q: %w", options.Output, err)
		}
		return Config{}, "", "", "", fmt.Errorf("invalid output directory %q: %w", cfg.Output, err)
	}
	if pathWithin(output, cache) || pathWithin(cache, output) {
		return Config{}, "", "", "", fmt.Errorf("output directory %q must not overlap state directory %q", output, cache)
	}
	return cfg, base, output, cache, nil
}

func overridePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if filepath.Dir(abs) == abs {
		return "", fmt.Errorf("the filesystem root cannot be used")
	}
	return abs, nil
}

func resolveProviders(providers map[string][]candidate) (map[string]candidate, error) {
	files := make(map[string]candidate, len(providers))
	paths := make([]string, 0, len(providers))
	for path := range providers {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var missingPriority []string
	var equalPriority []string
	for _, path := range paths {
		items := providers[path]
		if len(items) == 1 {
			files[path] = items[0]
			continue
		}
		var modules, missing []string
		for _, item := range items {
			modules = append(modules, item.module)
			if item.priority == nil {
				missing = append(missing, item.module)
			}
		}
		sort.Strings(modules)
		sort.Strings(missing)
		if len(missing) != 0 {
			missingPriority = append(missingPriority, fmt.Sprintf("%s (modules: %s; missing priority: %s)", path, strings.Join(modules, ", "), strings.Join(missing, ", ")))
			continue
		}
		winner := items[0]
		winners := []string{winner.module}
		for _, item := range items[1:] {
			switch {
			case *item.priority > *winner.priority:
				winner = item
				winners = []string{item.module}
			case *item.priority == *winner.priority:
				winners = append(winners, item.module)
			}
		}
		if len(winners) != 1 {
			sort.Strings(winners)
			equalPriority = append(equalPriority, fmt.Sprintf("%s (modules: %s; priority: %d)", path, strings.Join(winners, ", "), *winner.priority))
			continue
		}
		files[path] = winner
	}
	if len(missingPriority) != 0 {
		return nil, fmt.Errorf("warning: priority is required for colliding files when any provider lacks one:\n  - %s", strings.Join(missingPriority, "\n  - "))
	}
	if len(equalPriority) != 0 {
		return nil, fmt.Errorf("file collisions cannot be resolved because multiple modules have equal priority:\n  - %s", strings.Join(equalPriority, "\n  - "))
	}
	return files, nil
}

func validateCandidateTree(files map[string]candidate) error {
	for _, path := range sortedCandidatePaths(files) {
		parent := filepath.ToSlash(filepath.Dir(filepath.FromSlash(path)))
		for parent != "." && parent != "" {
			if item, exists := files[parent]; exists {
				return fmt.Errorf("output path conflict: module %q provides %q as a file, but module %q needs it as a directory for %q", item.module, parent, files[path].module, path)
			}
			parent = filepath.ToSlash(filepath.Dir(filepath.FromSlash(parent)))
		}
	}
	return nil
}

func applyBuildPlan(plan *buildPlan) (Result, error) {
	output := plan.output
	files := plan.files
	totalFiles := len(files)
	manifest, err := loadBuildManifest(plan.manifest, output)
	if err != nil {
		return Result{}, err
	}
	oldFiles := make(map[string]string)
	if manifest != nil {
		oldFiles = manifest.Files
	}

	rootInfo, err := os.Lstat(output)
	outputMissing := os.IsNotExist(err)
	if err != nil && !outputMissing {
		return Result{}, fmt.Errorf("inspect output directory %q: %w", output, err)
	}
	if !outputMissing && (!rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0) {
		return Result{}, fmt.Errorf("warning: output path %q is not a real directory", output)
	}

	oldPresent := make(map[string]bool, len(oldFiles))
	var modifiedOld []string
	for _, path := range sortedManifestPaths(oldFiles) {
		target := filepath.Join(output, filepath.FromSlash(path))
		parentsSafe, err := destinationParentsSafe(output, path)
		if err != nil {
			return Result{}, fmt.Errorf("inspect previously built file %q: %w", target, err)
		}
		if !parentsSafe {
			// A missing or replaced parent means the tracked file itself is gone.
			// Deleted files are allowed and will be recreated only if still needed.
			continue
		}
		info, err := os.Lstat(target)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return Result{}, fmt.Errorf("inspect previously built file %q: %w", target, err)
		}
		if !info.Mode().IsRegular() {
			modifiedOld = append(modifiedOld, target+" (expected a regular file)")
			continue
		}
		hash, err := fileHashString(target)
		if err != nil {
			return Result{}, fmt.Errorf("hash previously built file %q: %w", target, err)
		}
		if hash != oldFiles[path] {
			modifiedOld = append(modifiedOld, target+" (contents differ from the last successful build)")
		} else {
			oldPresent[path] = true
		}
	}
	if len(modifiedOld) != 0 {
		sort.Strings(modifiedOld)
		return Result{}, fmt.Errorf("warning: files from the last successful build have been modified; no output was changed:\n  - %s", strings.Join(modifiedOld, "\n  - "))
	}

	newHashes := make(map[string]string, len(files))
	for _, path := range sortedCandidatePaths(files) {
		hash, err := fileHashString(files[path].source)
		if err != nil {
			return Result{}, fmt.Errorf("hash source for output file %q from module %q: %w", path, files[path].module, err)
		}
		newHashes[path] = hash
	}

	remove := make(map[string]bool, len(oldFiles))
	keep := make(map[string]bool, len(files))
	for path, oldHash := range oldFiles {
		if newHash, exists := newHashes[path]; exists && newHash == oldHash && oldPresent[path] {
			keep[path] = true
		} else {
			remove[path] = true
		}
	}

	var conflicts []string
	for _, path := range sortedCandidatePaths(files) {
		if keep[path] {
			continue
		}
		keepExisting, conflict, err := canPlaceOutputFile(output, path, newHashes[path], remove)
		if err != nil {
			return Result{}, err
		}
		if conflict != "" {
			conflicts = append(conflicts, conflict)
		} else if keepExisting {
			keep[path] = true
		}
	}
	if len(conflicts) != 0 {
		sort.Strings(conflicts)
		return Result{}, fmt.Errorf("warning: output has been modified; files conflict with the new build, so no output was changed:\n  - %s", strings.Join(conflicts, "\n  - "))
	}
	stagedManifest, err := stageBuildManifest(plan.manifest, buildManifest{Output: output, Files: newHashes})
	if err != nil {
		return Result{}, fmt.Errorf("prepare successful build record: %w", err)
	}
	defer stagedManifest.discard()

	if err := os.MkdirAll(output, 0o755); err != nil {
		return Result{}, fmt.Errorf("create output directory %q: %w", output, err)
	}
	for _, path := range sortedManifestPaths(oldFiles) {
		if !remove[path] {
			continue
		}
		target := filepath.Join(output, filepath.FromSlash(path))
		parentsSafe, err := destinationParentsSafe(output, path)
		if err != nil {
			return Result{}, fmt.Errorf("inspect old output file %q before removal: %w", target, err)
		}
		if !parentsSafe {
			continue
		}
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return Result{}, fmt.Errorf("remove file %q from the previous build: %w", target, err)
		}
	}
	for _, path := range sortedManifestPaths(oldFiles) {
		if remove[path] {
			if err := removeEmptyParents(output, filepath.Dir(filepath.Join(output, filepath.FromSlash(path)))); err != nil {
				return Result{}, err
			}
		}
	}
	for _, path := range sortedCandidatePaths(files) {
		if keep[path] {
			continue
		}
		target := filepath.Join(output, filepath.FromSlash(path))
		if err := removeEmptyDirectoryTree(target); err != nil {
			return Result{}, fmt.Errorf("prepare output path %q: %w", target, err)
		}
		item := files[path]
		if err := copyFile(item.source, target, item.mode); err != nil {
			return Result{}, fmt.Errorf("copy %q from module %q: %w", target, item.module, err)
		}
	}
	if err := stagedManifest.commit(); err != nil {
		return Result{}, fmt.Errorf("save successful build: %w", err)
	}
	return Result{Files: totalFiles, Modules: plan.modules, Output: output}, nil
}

func canPlaceOutputFile(output, relative, expectedHash string, remove map[string]bool) (bool, string, error) {
	parts := strings.Split(filepath.Clean(filepath.FromSlash(relative)), string(filepath.Separator))
	current := output
	for _, part := range parts[:len(parts)-1] {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return false, "", nil
		}
		if err != nil {
			return false, "", fmt.Errorf("inspect output parent %q: %w", current, err)
		}
		if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		rel, err := filepath.Rel(output, current)
		if err != nil {
			return false, "", fmt.Errorf("inspect output parent %q: %w", current, err)
		}
		if remove[filepath.ToSlash(rel)] && info.Mode().IsRegular() {
			return false, "", nil
		}
		return false, current + " (must be a directory for " + relative + ")", nil
	}

	target := filepath.Join(output, filepath.FromSlash(relative))
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("inspect output path %q: %w", target, err)
	}
	if info.Mode().IsRegular() {
		if remove[relative] {
			return false, "", nil
		}
		hash, err := fileHashString(target)
		if err != nil {
			return false, "", fmt.Errorf("hash existing output file %q: %w", target, err)
		}
		if hash == expectedHash {
			return true, "", nil
		}
		return false, target + " (contents differ from the new build)", nil
	}
	if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		var conflict string
		err := filepath.WalkDir(target, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == target || entry.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(output, path)
			if err != nil {
				return err
			}
			if !remove[filepath.ToSlash(rel)] && conflict == "" {
				conflict = path + " (prevents replacing directory " + target + " with a file)"
			}
			return nil
		})
		if err != nil {
			return false, "", fmt.Errorf("inspect output directory %q: %w", target, err)
		}
		return false, conflict, nil
	}
	return false, target + " (expected a regular file)", nil
}

func removeEmptyParents(output, dir string) error {
	for pathWithin(output, dir) && filepath.Clean(dir) != filepath.Clean(output) {
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			dir = filepath.Dir(dir)
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect old output directory %q: %w", dir, err)
		}
		if len(entries) != 0 {
			return nil
		}
		if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove empty old output directory %q: %w", dir, err)
		}
		dir = filepath.Dir(dir)
	}
	return nil
}

func removeEmptyDirectoryTree(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) || (err == nil && !info.IsDir()) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("directory contains unexpected file %q", filepath.Join(path, entry.Name()))
		}
		if err := removeEmptyDirectoryTree(filepath.Join(path, entry.Name())); err != nil {
			return err
		}
	}
	return os.Remove(path)
}

func sortedCandidatePaths(files map[string]candidate) []string {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func destinationParentsSafe(output, relative string) (bool, error) {
	parts := strings.Split(filepath.Clean(filepath.FromSlash(relative)), string(filepath.Separator))
	current := output
	for _, part := range parts[:len(parts)-1] {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false, nil
		}
	}
	return true, nil
}

func hashFile(path string) ([sha256.Size]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return [sha256.Size]byte{}, err
	}
	var result [sha256.Size]byte
	copy(result[:], hash.Sum(nil))
	return result, nil
}

func recursiveWorkspace(source, cache, repo, revision, configName string) (string, error) {
	parts := strings.Split(repo, "/")
	configKey := fmt.Sprintf("%x", sha256.Sum256([]byte(configName)))
	dir := filepath.Join(cache, "recursive", "github", parts[0], parts[1], revision, configKey)
	workspace := filepath.Join(dir, "source")
	marker := filepath.Join(dir, ".complete")
	if info, err := os.Stat(marker); err == nil && !info.IsDir() {
		return workspace, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return "", err
	}
	files, err := collectModule(source, Module{Name: "recursive-workspace"}, source)
	if err != nil {
		return "", err
	}
	for path, item := range files {
		if err := copyFile(item.source, filepath.Join(workspace, filepath.FromSlash(path)), item.mode); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(marker, []byte(revision+"\n"), 0o644); err != nil {
		return "", err
	}
	return workspace, nil
}

func collectModule(root string, module Module, boundary string, ignored ...string) (map[string]candidate, error) {
	result := make(map[string]candidate)
	active := make(map[string]bool)
	var walk func(string, string) error
	walk = func(actual, dest string) error {
		for _, path := range ignored {
			if filepath.Clean(actual) == filepath.Clean(path) || pathWithin(path, actual) {
				return nil
			}
		}
		resolved, err := filepath.EvalSymlinks(actual)
		if err != nil {
			return fmt.Errorf("resolve symlink %q: %w", actual, err)
		}
		if !pathWithin(boundary, resolved) {
			return fmt.Errorf("symlink %q resolves outside module source", actual)
		}
		for _, path := range ignored {
			if filepath.Clean(resolved) == filepath.Clean(path) || pathWithin(path, resolved) {
				return nil
			}
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return err
		}
		if info.IsDir() {
			key, _ := filepath.Abs(resolved)
			if active[key] {
				return fmt.Errorf("symlink directory cycle at %q", actual)
			}
			active[key] = true
			defer delete(active, key)
			entries, err := os.ReadDir(resolved)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				childDest := entry.Name()
				if dest != "" {
					childDest = filepath.ToSlash(filepath.Join(dest, entry.Name()))
				}
				if err := walk(filepath.Join(resolved, entry.Name()), childDest); err != nil {
					return err
				}
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported non-regular file %q", actual)
		}
		dest = filepath.ToSlash(dest)
		if selected(dest, module.Include, module.Exclude) {
			result[dest] = candidate{source: resolved, module: module.Name, priority: module.Priority, mode: info.Mode()}
		}
		return nil
	}
	if err := walk(root, ""); err != nil {
		return nil, err
	}
	return result, nil
}

func selected(path string, includes, excludes []string) bool {
	included := len(includes) == 0
	for _, pattern := range includes {
		if pathMatches(pattern, path) {
			included = true
			break
		}
	}
	if !included {
		return false
	}
	for _, pattern := range excludes {
		if pathMatches(pattern, path) {
			return false
		}
	}
	return true
}

func pathMatches(pattern, name string) bool {
	pattern = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(pattern)), "./")
	name = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(name)), "./")
	if pattern == "." || pattern == "" {
		return true
	}
	if name == pattern || strings.HasPrefix(name, strings.TrimSuffix(pattern, "/")+"/") {
		return true
	}
	matched, err := filepath.Match(filepath.FromSlash(pattern), filepath.FromSlash(name))
	return err == nil && matched
}

func projectPath(base, rel string, allowRoot bool) (string, error) {
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %q must be relative to the configuration file", rel)
	}
	target := filepath.Clean(filepath.Join(base, rel))
	if !pathWithin(base, target) {
		return "", fmt.Errorf("path %q escapes the project directory", rel)
	}
	if !allowRoot && target == filepath.Clean(base) {
		return "", fmt.Errorf("the project root cannot be used as the output directory")
	}
	return target, nil
}

func pathWithin(base, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func copyFile(source, target string, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
