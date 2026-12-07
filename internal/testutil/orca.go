package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func BuildOrca(t *testing.T, fixture string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "orca fixture ' 中文")
	cmd := exec.Command("go", "build", "-o", binary, fixture)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build Orca fixture: %v %s", err, out)
	}
	return binary
}

func OrcaEnvironment(t *testing.T, dir, cwd string) string {
	t.Helper()
	log := filepath.Join(dir, "orca.calls.jsonl")
	t.Setenv("ORCA_FAKE_STATE", filepath.Join(dir, "orca-state.json"))
	t.Setenv("ORCA_FAKE_LOG", log)
	t.Setenv("ORCA_FAKE_CWD", cwd)
	t.Setenv("ORCA_FAKE_API_DIR", dir)
	t.Setenv("ORCA_FAKE_MODE", "")
	return log
}

func PrivateDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "af-orca-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}
