package openspec

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStandardSchemaAndFrozenTemplates(t *testing.T) {
	s, err := Load("../../openspec/schemas/agentflow/schema.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "agentflow" || len(s.Artifacts) != 4 || s.Artifacts[0].TemplateText == "" || s.Apply.Tracks != "tasks.md" {
		t.Fatal(s)
	}
	s.Artifacts[0].Requires = []string{"tasks"}
	if s.Validate() == nil {
		t.Fatal("accepted cycle")
	}
	s.Artifacts[0].Requires = nil
	s.Artifacts[0].Generates = "../outside.md"
	if s.Validate() == nil {
		t.Fatal("accepted traversal")
	}
}

func TestOutputsDoubleStarAndTaskCompletion(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, "openspec", "changes", "sample", "specs", "feature")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "spec.md"), []byte("requirements"), 0600); err != nil {
		t.Fatal(err)
	}
	files, err := OutputFiles(project, "sample", "specs/**/*.md")
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	root := filepath.Join(project, "openspec", "changes", "sample")
	for _, text := range []string{"- [ ] pending", "- [x] done\n- [-] pending", "```md\n- [x] example\n```"} {
		if err := os.WriteFile(filepath.Join(root, "tasks.md"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if ValidateTasks(project, "sample", "tasks.md") == nil {
			t.Fatal("accepted unfinished or example tasks", text)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "tasks.md"), []byte("- [x] done\n- [ X ] also done"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTasks(project, "sample", "tasks.md"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if _, err := OutputFiles(project, "sample", "specs/**/*.md"); err == nil {
		t.Fatal("accepted symlink")
	}
}
