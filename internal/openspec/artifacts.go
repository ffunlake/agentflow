package openspec

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

func ValidateMetadata(project, change, schema string) error {
	files, err := OutputFiles(project, change, ".openspec.yaml")
	if err != nil {
		return err
	}
	body, err := ReadFile(files[0])
	if err != nil {
		return err
	}
	var metadata struct {
		Schema string `yaml:"schema"`
	}
	if err := yaml.Unmarshal(body, &metadata); err != nil {
		return fmt.Errorf("invalid OpenSpec change metadata: %w", err)
	}
	if metadata.Schema != schema {
		return fmt.Errorf("OpenSpec change metadata must declare schema: %s", schema)
	}
	return nil
}

// OutputFiles supports OpenSpec's documented ** output glob without depending on
// shell expansion. Every observed output must remain within the change directory.
func OutputFiles(project, change, pattern string) ([]string, error) {
	root := filepath.Join(project, "openspec", "changes", change)
	realProject, err := filepath.EvalSymlinks(project)
	if err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if !Within(realProject, realRoot) || realRoot == realProject {
		return nil, fmt.Errorf("OpenSpec change escapes project")
	}
	if !RelativePath(pattern) {
		return nil, fmt.Errorf("invalid artifact output pattern")
	}
	var files []string
	err = filepath.WalkDir(root, func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, _ := filepath.Rel(root, file)
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("OpenSpec change contains symlink: %s", rel)
		}
		if entry.IsDir() {
			return nil
		}
		if !globMatch(strings.Split(pattern, "/"), strings.Split(filepath.ToSlash(rel), "/")) {
			return nil
		}
		if _, err := ReadFile(file); err != nil {
			return err
		}
		files = append(files, file)
		if len(files) > 256 {
			return fmt.Errorf("too many OpenSpec artifact outputs")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("OpenSpec output %s is missing or empty", pattern)
	}
	return files, nil
}

func globMatch(pattern, parts []string) bool {
	if len(pattern) == 0 {
		return len(parts) == 0
	}
	if pattern[0] == "**" {
		if globMatch(pattern[1:], parts) {
			return true
		}
		return len(parts) > 0 && globMatch(pattern, parts[1:])
	}
	if len(parts) == 0 {
		return false
	}
	ok, _ := path.Match(pattern[0], parts[0])
	return ok && globMatch(pattern[1:], parts[1:])
}

var checkbox = regexp.MustCompile(`(?m)^\s*[-*]\s+\[([^\]]*)\]\s+\S.*$`)

func ValidateTasks(project, change, tracks string) error {
	files, err := OutputFiles(project, change, tracks)
	if err != nil {
		return err
	}
	if len(files) != 1 {
		return fmt.Errorf("OpenSpec tracks must identify exactly one tasks file")
	}
	body, err := ReadFile(files[0])
	if err != nil {
		return err
	}
	// Fenced examples are not executable task progress.
	var plain strings.Builder
	fence := ""
	for _, line := range strings.Split(string(body), "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			prefix := trim[:3]
			if fence == "" {
				fence = prefix
			} else if fence == prefix {
				fence = ""
			}
			continue
		}
		if fence == "" {
			plain.WriteString(line)
			plain.WriteByte('\n')
		}
	}
	tasks := checkbox.FindAllStringSubmatch(plain.String(), -1)
	if len(tasks) == 0 {
		return fmt.Errorf("OpenSpec tasks file has no tracked checkboxes")
	}
	for _, task := range tasks {
		if !strings.EqualFold(strings.TrimSpace(task[1]), "x") {
			return fmt.Errorf("OpenSpec implementation has unfinished tasks")
		}
	}
	return nil
}
