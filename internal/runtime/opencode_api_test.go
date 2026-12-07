package runtime

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestOpenCodeAPIStartupKeepsCredentialsOutOfArgvAndOmitsModelHandshake(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	command := Command{Binary: "/opt/bin/opencode", Args: []string{"/project", "--auto", "--prompt", "STARTUP READY"}}
	command, env, err := PrepareOpenCodeAPI(dir, "builder", "/project", "surface-one", command, []string{"OPENCODE_SERVER_PASSWORD=old", "OPENCODE_SERVER_USERNAME=old", "KEEP=yes"})
	if err != nil {
		t.Fatal(err)
	}
	e, err := readOpenCodeEndpoint(dir, "builder")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(command.Args, " ")
	if strings.Contains(args, "--prompt") || strings.Contains(args, e.Password) || strings.Contains(args, "READY") || !strings.Contains(args, "--port") {
		t.Fatal("startup leaked credentials or invokes model")
	}
	passwords := 0
	for _, entry := range env {
		if strings.HasPrefix(entry, "OPENCODE_SERVER_PASSWORD=") {
			passwords++
			if entry != "OPENCODE_SERVER_PASSWORD="+e.Password {
				t.Fatal("wrong server credential")
			}
		}
	}
	if passwords != 1 {
		t.Fatal("duplicate server credential")
	}
}

func TestOpenCodeAPIDiagnosticDoesNotExposeEndpointOrCredential(t *testing.T) {
	e := OpenCodeEndpoint{URL: "http://127.0.0.1:1", Password: "do-not-print-this", Directory: "/project"}
	err := e.call(context.Background(), "POST", "/session/ses_test/prompt_async", map[string]string{"private": "body"}, nil)
	if err == nil || strings.Contains(err.Error(), e.Password) || strings.Contains(err.Error(), e.URL) || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), "prompt_async") {
		t.Fatal("unsafe or missing diagnostic")
	}
}
