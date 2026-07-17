package mortar

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	revisionPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}([0-9a-fA-F]{24})?$`)
	ownerPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)
	repoPattern     = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

type Config struct {
	Output  string
	Modules []Module
}

type Module struct {
	Name     string
	Path     string
	GitHub   *GitHubSource
	Root     string
	Include  []string
	Exclude  []string
	Priority *int
	Prefix   string
}

type GitHubSource struct {
	Repo      string
	Branch    string
	Revision  string
	Recursive bool
	Config    string
}

func loadConfig(filename string) (Config, string, error) {
	abs, err := filepath.Abs(filename)
	if err != nil {
		return Config{}, "", fmt.Errorf("resolve configuration path %q: %w", filename, err)
	}
	f, err := os.Open(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, "", fmt.Errorf("configuration file %q was not found", abs)
		}
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return Config{}, "", fmt.Errorf("open configuration %q: %w", abs, err)
	}
	defer f.Close()

	var document yaml.Node
	dec := yaml.NewDecoder(f)
	if err := dec.Decode(&document); err != nil {
		return Config{}, "", fmt.Errorf("parse configuration %q: %w", abs, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("multiple YAML documents are not supported")
		}
		return Config{}, "", fmt.Errorf("parse configuration %q: %w", abs, err)
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return Config{}, "", fmt.Errorf("parse configuration %q: top level must be a YAML mapping", abs)
	}

	var cfg Config
	root := document.Content[0]
	seenKeys := make(map[string]bool)
	for i := 0; i < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if seenKeys[key.Value] {
			return Config{}, "", fmt.Errorf("parse configuration %q: duplicate top-level key %q", abs, key.Value)
		}
		seenKeys[key.Value] = true
		if key.Value == "output" {
			if value.Kind != yaml.ScalarNode {
				return Config{}, "", fmt.Errorf("parse configuration %q: output must be a directory path", abs)
			}
			if err := value.Decode(&cfg.Output); err != nil {
				return Config{}, "", fmt.Errorf("parse configuration %q: output: %w", abs, err)
			}
			continue
		}
		kind, name, ok := strings.Cut(key.Value, " ")
		if !ok || name == "" || (kind != "local" && kind != "github") {
			return Config{}, "", fmt.Errorf("parse configuration %q: unknown top-level key %q; expected output, %q, or %q", abs, key.Value, "local <name>", "github <name>")
		}
		module, err := decodeModule(kind, name, value)
		if err != nil {
			return Config{}, "", fmt.Errorf("parse configuration %q: %w", abs, err)
		}
		cfg.Modules = append(cfg.Modules, module)
	}

	if len(cfg.Modules) == 0 {
		return Config{}, "", fmt.Errorf("configuration %q: at least one local or GitHub module is required", abs)
	}
	if cfg.Output == "" {
		return Config{}, "", fmt.Errorf("configuration %q: output is required", abs)
	}
	names := make(map[string]bool)
	for i := range cfg.Modules {
		if err := validateModule(&cfg.Modules[i]); err != nil {
			return Config{}, "", fmt.Errorf("configuration %q: %w", abs, err)
		}
		if names[cfg.Modules[i].Name] {
			return Config{}, "", fmt.Errorf("configuration %q: module name %q is duplicated", abs, cfg.Modules[i].Name)
		}
		names[cfg.Modules[i].Name] = true
	}
	return cfg, filepath.Dir(abs), nil
}

type rawModule struct {
	Path      string   `yaml:"path"`
	Repo      string   `yaml:"repo"`
	Branch    string   `yaml:"branch"`
	Revision  string   `yaml:"revision"`
	Recursive bool     `yaml:"recursive"`
	Config    string   `yaml:"config"`
	Root      string   `yaml:"root"`
	Include   []string `yaml:"include"`
	Exclude   []string `yaml:"exclude"`
	Priority  *int     `yaml:"priority"`
	Prefix    string   `yaml:"prefix"`
}

func decodeModule(kind, name string, node *yaml.Node) (Module, error) {
	if node.Kind != yaml.MappingNode {
		return Module{}, fmt.Errorf("module %q must be a mapping", name)
	}
	common := map[string]bool{"root": true, "include": true, "exclude": true, "priority": true, "prefix": true}
	allowed := make(map[string]bool, len(common)+5)
	for key := range common {
		allowed[key] = true
	}
	if kind == "local" {
		allowed["path"] = true
	} else {
		for _, key := range []string{"repo", "branch", "revision", "recursive", "config"} {
			allowed[key] = true
		}
	}
	seen := make(map[string]bool)
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if seen[key] {
			return Module{}, fmt.Errorf("module %q has duplicate field %q", name, key)
		}
		if !allowed[key] {
			return Module{}, fmt.Errorf("module %q: field %q is not valid for a %s module", name, key, kind)
		}
		seen[key] = true
	}
	var raw rawModule
	if err := node.Decode(&raw); err != nil {
		return Module{}, fmt.Errorf("module %q: %w", name, err)
	}
	m := Module{Name: name, Root: raw.Root, Include: raw.Include, Exclude: raw.Exclude, Priority: raw.Priority, Prefix: raw.Prefix}
	if kind == "local" {
		m.Path = raw.Path
	} else {
		m.GitHub = &GitHubSource{Repo: raw.Repo, Branch: raw.Branch, Revision: raw.Revision, Recursive: raw.Recursive, Config: raw.Config}
	}
	return m, nil
}

func validateModule(m *Module) error {
	label := fmt.Sprintf("module %q", m.Name)
	if m.GitHub == nil && m.Path == "" {
		return fmt.Errorf("%s: path is required for local modules", label)
	}
	for _, field := range []struct {
		name, value string
	}{{"root", m.Root}, {"prefix", m.Prefix}} {
		if field.value == "" {
			continue
		}
		if err := validateRelativePath(field.value); err != nil {
			return fmt.Errorf("%s: %s: %w", label, field.name, err)
		}
	}
	for _, field := range []struct {
		name   string
		values []string
	}{{"include", m.Include}, {"exclude", m.Exclude}} {
		for i, value := range field.values {
			if value == "" {
				continue
			}
			if err := validateRelativePath(value); err != nil {
				return fmt.Errorf("%s: %s[%d]: %w", label, field.name, i, err)
			}
		}
	}
	if m.GitHub != nil {
		g := m.GitHub
		parts := strings.Split(g.Repo, "/")
		ownerOK := len(parts) == 2 && ownerPattern.MatchString(parts[0])
		repoOK := len(parts) == 2 && repoPattern.MatchString(parts[1]) && parts[1] != "." && parts[1] != ".."
		if !ownerOK || !repoOK {
			return fmt.Errorf("%s: repo must be in owner/repository form", label)
		}
		if g.Branch == "" {
			return fmt.Errorf("%s: branch is required for GitHub modules", label)
		}
		if g.Revision != "" && !revisionPattern.MatchString(g.Revision) {
			return fmt.Errorf("%s: revision must be a full 40- or 64-character commit hash", label)
		}
		if g.Config != "" {
			if !g.Recursive {
				return fmt.Errorf("%s: config requires recursive: true", label)
			}
			if err := validateRelativePath(g.Config); err != nil {
				return fmt.Errorf("%s: config: %w", label, err)
			}
			if strings.HasSuffix(filepath.ToSlash(g.Config), "/") || filepath.Clean(g.Config) == "." {
				return fmt.Errorf("%s: config must name a YAML file", label)
			}
		}
	}
	return nil
}

func validateRelativePath(p string) error {
	p = filepath.ToSlash(p)
	if strings.HasPrefix(p, "/") || p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") {
		return fmt.Errorf("path %q must stay within the module", p)
	}
	return nil
}
