package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Each visible worker hosts its own authenticated loopback API. The descriptor
// is private run data, never a prompt, layout argument, or public diagnostic.
type OpenCodeEndpoint struct {
	URL       string `json:"url"`
	Password  string `json:"password"`
	Directory string `json:"directory"`
	SurfaceID string `json:"surface_id"`
}

func openCodeEndpointPath(dir, agent string) string {
	return filepath.Join(dir, "opencode-api-"+agent+".json")
}

// PrepareOpenCodeAPI is called by the seat wrapper before exec, so the HTTP
// server and the interactive TUI have exactly the same process lifetime.
func PrepareOpenCodeAPI(dir, agent, cwd, surface string, command Command, env []string) (Command, []string, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return command, env, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	e := OpenCodeEndpoint{URL: "http://127.0.0.1:" + strconv.Itoa(port), Password: rand.Text(), Directory: cwd, SurfaceID: surface}
	if err := writePrivateJSON(openCodeEndpointPath(dir, agent), e, true); err != nil {
		return command, env, err
	}
	args := make([]string, 0, len(command.Args)+4)
	for i := 0; i < len(command.Args); i++ {
		if command.Args[i] == "--prompt" && i+1 < len(command.Args) {
			i++ // Startup is inert; role instructions arrive with the assignment.
			continue
		}
		args = append(args, command.Args[i])
	}
	command.Args = append(args, "--hostname", "127.0.0.1", "--port", strconv.Itoa(port))
	clean := make([]string, 0, len(env)+2)
	for _, entry := range env {
		if !strings.HasPrefix(entry, "OPENCODE_SERVER_PASSWORD=") && !strings.HasPrefix(entry, "OPENCODE_SERVER_USERNAME=") {
			clean = append(clean, entry)
		}
	}
	return command, append(clean, "OPENCODE_SERVER_USERNAME=opencode", "OPENCODE_SERVER_PASSWORD="+e.Password), nil
}

func writePrivateJSON(path string, value any, exclusive bool) error {
	if err := privateParent(path); err != nil {
		return err
	}
	if exclusive {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		err = json.NewEncoder(f).Encode(value)
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err != nil {
			return err
		}
		return closeErr
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".opencode-api-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func readOpenCodeEndpoint(dir, agent string) (OpenCodeEndpoint, error) {
	var e OpenCodeEndpoint
	path := openCodeEndpointPath(dir, agent)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return e, fmt.Errorf("OpenCode API descriptor missing or not private; this run requires API-enabled worker seats")
	}
	body, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(body, &e) != nil {
		return e, fmt.Errorf("OpenCode API descriptor invalid")
	}
	u, err := url.Parse(e.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || e.Password == "" {
		return e, fmt.Errorf("OpenCode API endpoint must be an authenticated loopback address")
	}
	return e, nil
}

func (e OpenCodeEndpoint) call(ctx context.Context, method, path string, body, result any) error {
	var input io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		input = bytes.NewReader(data)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	req, err := http.NewRequestWithContext(ctx, method, e.URL+path+separator+"directory="+url.QueryEscape(e.Directory), input)
	if err != nil {
		return fmt.Errorf("OpenCode API request invalid")
	}
	req.SetBasicAuth("opencode", e.Password)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("OpenCode API %s %s: connection failed or timed out", method, strings.Split(path, "?")[0])
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Provider bodies can contain private input; only expose HTTP metadata.
		return fmt.Errorf("OpenCode API %s %s: HTTP %d", method, strings.Split(path, "?")[0], resp.StatusCode)
	}
	if result == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024+1))
	if err != nil || len(data) > 4*1024*1024 || json.Unmarshal(data, result) != nil {
		return fmt.Errorf("OpenCode API %s %s: invalid or oversized response", method, strings.Split(path, "?")[0])
	}
	return nil
}
