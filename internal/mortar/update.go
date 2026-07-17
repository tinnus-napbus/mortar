package mortar

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

type UpdateResult struct {
	Modules []string
}

// Update resolves branch-based GitHub modules and writes their current commit
// hashes back to the configuration file. The file is unchanged if any lookup
// fails.
func Update(ctx context.Context, configFile, moduleName string, log io.Writer) (UpdateResult, error) {
	return updateWithClient(ctx, configFile, log, newGitHubClient(), moduleName, false)
}

func updateWithClient(ctx context.Context, configFile string, log io.Writer, client *githubClient, moduleName string, onlyMissing bool) (UpdateResult, error) {
	cfg, _, err := loadConfig(configFile)
	if err != nil {
		return UpdateResult{}, err
	}

	revisions := make(map[string]string)
	targetFound := moduleName == ""
	for _, module := range cfg.Modules {
		if module.Name == moduleName {
			targetFound = true
			if module.GitHub == nil {
				return UpdateResult{}, fmt.Errorf("module %q is not a GitHub module", moduleName)
			}
		}
		if module.GitHub == nil || (moduleName != "" && module.Name != moduleName) || (onlyMissing && module.GitHub.Revision != "") {
			continue
		}
		fmt.Fprintf(log, "Resolving branch %q for GitHub module %q (github.com/%s)\n", module.GitHub.Branch, module.Name, module.GitHub.Repo)
		revision, err := client.resolve(ctx, module.GitHub.Repo, module.GitHub.Branch)
		if err != nil {
			return UpdateResult{}, fmt.Errorf("module %q: %w", module.Name, err)
		}
		revisions[module.Name] = revision
	}
	if !targetFound {
		return UpdateResult{}, fmt.Errorf("module %q does not exist", moduleName)
	}
	if len(revisions) == 0 {
		return UpdateResult{}, nil
	}

	abs, err := filepath.Abs(configFile)
	if err != nil {
		return UpdateResult{}, fmt.Errorf("resolve configuration path %q: %w", configFile, err)
	}
	contents, err := os.ReadFile(abs)
	if err != nil {
		return UpdateResult{}, fmt.Errorf("read configuration %q before updating it: %w", abs, err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(contents, &document); err != nil {
		return UpdateResult{}, fmt.Errorf("parse configuration %q before updating it: %w", abs, err)
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return UpdateResult{}, fmt.Errorf("cannot update configuration %q: top level is not a YAML mapping", abs)
	}
	root := document.Content[0]
	updatedContents, err := updateRevisionText(contents, root, revisions)
	if err != nil {
		return UpdateResult{}, fmt.Errorf("update revisions in configuration %q: %w", abs, err)
	}

	info, err := os.Stat(abs)
	if err != nil {
		return UpdateResult{}, fmt.Errorf("inspect configuration %q before updating it: %w", abs, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".mortar-update-*.yaml")
	if err != nil {
		return UpdateResult{}, fmt.Errorf("create temporary configuration beside %q: %w", abs, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_, writeErr := tmp.Write(updatedContents)
	chmodErr := tmp.Chmod(info.Mode().Perm())
	closeErr := tmp.Close()
	for _, err := range []error{writeErr, chmodErr, closeErr} {
		if err != nil {
			return UpdateResult{}, fmt.Errorf("write updated configuration %q: %w", abs, err)
		}
	}
	if err := os.Rename(tmpName, abs); err != nil {
		return UpdateResult{}, fmt.Errorf("replace configuration %q with updated revisions: %w", abs, err)
	}

	names := make([]string, 0, len(revisions))
	for name := range revisions {
		names = append(names, name)
	}
	sort.Strings(names)
	return UpdateResult{Modules: names}, nil
}

type textEdit struct {
	start, end  int
	replacement string
}

func updateRevisionText(contents []byte, root *yaml.Node, revisions map[string]string) ([]byte, error) {
	var edits []textEdit
	for i := 0; i < len(root.Content); i += 2 {
		moduleKey, mapping := root.Content[i], root.Content[i+1]
		kind, name, ok := strings.Cut(moduleKey.Value, " ")
		revision, update := revisions[name]
		if !ok || kind != "github" || !update {
			continue
		}

		var revisionValue *yaml.Node
		for j := 0; j < len(mapping.Content); j += 2 {
			if mapping.Content[j].Value == "revision" {
				revisionValue = mapping.Content[j+1]
				break
			}
		}
		if revisionValue != nil {
			start, err := nodeOffset(contents, revisionValue.Line, revisionValue.Column)
			if err != nil {
				return nil, fmt.Errorf("module %q revision: %w", name, err)
			}
			valueStart, valueEnd, err := scalarValueBounds(contents, start, revisionValue.Value)
			if err != nil {
				return nil, fmt.Errorf("module %q revision: %w", name, err)
			}
			edits = append(edits, textEdit{start: valueStart, end: valueEnd, replacement: revision})
			continue
		}

		if mapping.Style&yaml.FlowStyle != 0 {
			start, err := nodeOffset(contents, mapping.Line, mapping.Column)
			if err != nil {
				return nil, fmt.Errorf("module %q: %w", name, err)
			}
			end, err := flowMappingEnd(contents, start)
			if err != nil {
				return nil, fmt.Errorf("module %q: %w", name, err)
			}
			edits = append(edits, textEdit{start: end, end: end, replacement: ", revision: " + revision})
			continue
		}

		lineEnd, newline, err := endOfLine(contents, moduleKey.Line)
		if err != nil {
			return nil, fmt.Errorf("module %q: %w", name, err)
		}
		indent := 2
		if len(mapping.Content) != 0 && mapping.Content[0].Column > 1 {
			indent = mapping.Content[0].Column - 1
		}
		edits = append(edits, textEdit{
			start:       lineEnd,
			end:         lineEnd,
			replacement: strings.Repeat(" ", indent) + "revision: " + revision + newline,
		})
	}

	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	updated := append([]byte(nil), contents...)
	for _, edit := range edits {
		updated = append(updated[:edit.start], append([]byte(edit.replacement), updated[edit.end:]...)...)
	}
	return updated, nil
}

func nodeOffset(contents []byte, line, column int) (int, error) {
	if line < 1 || column < 1 {
		return 0, fmt.Errorf("invalid YAML source position")
	}
	offset := 0
	for current := 1; current < line; current++ {
		next := strings.IndexByte(string(contents[offset:]), '\n')
		if next < 0 {
			return 0, fmt.Errorf("YAML source position is past the end of the file")
		}
		offset += next + 1
	}
	lineBytes := contents[offset:]
	for current := 1; current < column; current++ {
		if len(lineBytes) == 0 || lineBytes[0] == '\n' {
			return 0, fmt.Errorf("YAML source column is past the end of the line")
		}
		_, size := utf8.DecodeRune(lineBytes)
		offset += size
		lineBytes = lineBytes[size:]
	}
	return offset, nil
}

func scalarValueBounds(contents []byte, start int, value string) (int, int, error) {
	if start >= len(contents) {
		return 0, 0, fmt.Errorf("value is past the end of the file")
	}
	switch contents[start] {
	case '\'', '"':
		valueStart := start + 1
		valueEnd := valueStart + len(value)
		if valueEnd >= len(contents) || contents[valueEnd] != contents[start] {
			return 0, 0, fmt.Errorf("unsupported quoted scalar formatting")
		}
		return valueStart, valueEnd, nil
	default:
		valueEnd := start + len(value)
		if valueEnd > len(contents) || string(contents[start:valueEnd]) != value {
			return 0, 0, fmt.Errorf("unsupported scalar formatting")
		}
		return start, valueEnd, nil
	}
}

func endOfLine(contents []byte, line int) (int, string, error) {
	start, err := nodeOffset(contents, line, 1)
	if err != nil {
		return 0, "", err
	}
	for i := start; i < len(contents); i++ {
		if contents[i] == '\n' {
			if i > start && contents[i-1] == '\r' {
				return i + 1, "\r\n", nil
			}
			return i + 1, "\n", nil
		}
	}
	return 0, "", fmt.Errorf("module declaration must be followed by a newline")
}

func flowMappingEnd(contents []byte, start int) (int, error) {
	for start < len(contents) && contents[start] != '{' {
		start++
	}
	if start == len(contents) {
		return 0, fmt.Errorf("flow-style module mapping has no opening brace")
	}
	depth := 0
	var quote byte
	escaped := false
	for i := start; i < len(contents); i++ {
		char := contents[i]
		if quote != 0 {
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && char == '\\' {
				escaped = true
				continue
			}
			if char == quote {
				if quote == '\'' && i+1 < len(contents) && contents[i+1] == '\'' {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		switch char {
		case '\'', '"':
			quote = char
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, nil
			}
		}
	}
	return 0, fmt.Errorf("flow-style module mapping has no closing brace")
}
