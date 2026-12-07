// Package openspec implements the OpenSpec v1 artifact schema contract.
// Agent bindings and durable execution belong to AgentFlow, not OpenSpec.
package openspec

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

type Schema struct {
	Name        string     `yaml:"name" json:"name"`
	Version     int        `yaml:"version" json:"version"`
	Description string     `yaml:"description" json:"description"`
	Artifacts   []Artifact `yaml:"artifacts" json:"artifacts"`
	Apply       Apply      `yaml:"apply" json:"apply"`
}

type Artifact struct {
	ID           string   `yaml:"id" json:"id"`
	Generates    string   `yaml:"generates" json:"generates"`
	Description  string   `yaml:"description" json:"description"`
	Template     string   `yaml:"template" json:"template"`
	Instruction  string   `yaml:"instruction,omitempty" json:"instruction,omitempty"`
	Requires     []string `yaml:"requires" json:"requires"`
	TemplateText string   `yaml:"template_text,omitempty" json:"template_text,omitempty"`
}

type Apply struct {
	Requires    []string `yaml:"requires" json:"requires"`
	Tracks      string   `yaml:"tracks,omitempty" json:"tracks,omitempty"`
	Instruction string   `yaml:"instruction,omitempty" json:"instruction,omitempty"`
}

var ID = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

func RelativePath(path string) bool {
	if path == "" || len(path) > 512 || len(strings.Split(path, "/")) > 32 || filepath.IsAbs(path) || strings.ContainsAny(path, "\\\x00") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == ".." || part == "." || part == "" {
			return false
		}
	}
	return true
}

func (s Schema) Validate() error {
	if s.Version != 1 || !ID.MatchString(s.Name) || len(s.Artifacts) == 0 || len(s.Artifacts) > 64 {
		return fmt.Errorf("OpenSpec requires version 1, a schema name and 1–64 artifacts")
	}
	known := map[string]bool{}
	for _, a := range s.Artifacts {
		if !ID.MatchString(a.ID) || a.ID == "apply" || a.ID == "verify" || known[a.ID] || !RelativePath(a.Generates) || !RelativePath(a.Template) {
			return fmt.Errorf("invalid or duplicate OpenSpec artifact %q", a.ID)
		}
		if _, err := filepath.Match(a.Generates, "placeholder"); err != nil {
			return fmt.Errorf("invalid output pattern for %s", a.ID)
		}
		known[a.ID] = true
	}
	deps := func(id string, requires []string) error {
		seen := map[string]bool{}
		for _, dep := range requires {
			if !known[dep] || dep == id || seen[dep] {
				return fmt.Errorf("invalid dependency %q for %s", dep, id)
			}
			seen[dep] = true
		}
		return nil
	}
	for _, a := range s.Artifacts {
		if err := deps(a.ID, a.Requires); err != nil {
			return err
		}
	}
	if err := deps("apply", s.Apply.Requires); err != nil {
		return err
	}
	if len(s.Apply.Requires) == 0 || s.Apply.Tracks != "" && !RelativePath(s.Apply.Tracks) {
		return fmt.Errorf("OpenSpec apply requires dependencies and a relative tracks path")
	}
	done := map[string]bool{}
	for len(done) < len(s.Artifacts) {
		progress := false
		for _, a := range s.Artifacts {
			if done[a.ID] {
				continue
			}
			ready := true
			for _, dep := range a.Requires {
				ready = ready && done[dep]
			}
			if ready {
				done[a.ID] = true
				progress = true
			}
		}
		if !progress {
			return fmt.Errorf("OpenSpec artifact dependencies contain a cycle")
		}
	}
	return nil
}

// Load freezes templates alongside the standard schema. There is no model call
// and no global CLI installation or skill modification.
func Load(path string) (*Schema, error) {
	body, err := ReadFile(path)
	if err != nil {
		return nil, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(body))
	decoder.KnownFields(true)
	var schema Schema
	if err := decoder.Decode(&schema); err != nil {
		return nil, fmt.Errorf("OpenSpec schema: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("OpenSpec schema requires exactly one document")
	}
	if err := schema.Validate(); err != nil {
		return nil, err
	}
	for i := range schema.Artifacts {
		a := &schema.Artifacts[i]
		if a.Requires == nil {
			a.Requires = []string{}
		}
		if a.TemplateText != "" {
			return nil, fmt.Errorf("template_text is reserved for the frozen snapshot")
		}
		root := filepath.Join(filepath.Dir(path), "templates")
		templatePath := filepath.Join(root, filepath.FromSlash(a.Template))
		realRoot, rootErr := filepath.EvalSymlinks(root)
		realPath, pathErr := filepath.EvalSymlinks(templatePath)
		if rootErr != nil || pathErr != nil || !Within(realRoot, realPath) {
			return nil, fmt.Errorf("template for %s escapes or is missing from templates/", a.ID)
		}
		text, err := ReadFile(realPath)
		if err != nil {
			return nil, err
		}
		a.TemplateText = string(text)
	}
	return &schema, nil
}

func Within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func ReadFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("OpenSpec input must be a regular file: %s", path)
	}
	body, err := io.ReadAll(io.LimitReader(f, 256*1024+1))
	if err != nil || len(body) > 256*1024 || len(bytes.TrimSpace(body)) == 0 {
		return nil, fmt.Errorf("OpenSpec file empty, unreadable or exceeds 256 KiB: %s", path)
	}
	return body, nil
}
