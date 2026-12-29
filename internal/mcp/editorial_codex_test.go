package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Start a skill-free client against a private test server. No conversation,
// model request, user config or token on the command line is required.
func testCodexInventory(t *testing.T, endpoint, key string) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(fmt.Sprintf("[mcp_servers.rewind]\nurl = %q\nbearer_token_env_var = \"REWIND_MCP_TOKEN\"\n", endpoint)), 0600))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	exe := "codex"
	if runtime.GOOS == "windows" {
		exe = "codex.cmd"
	}
	cmd := exec.CommandContext(ctx, exe, "app-server")
	cmd.Dir = dir
	cmd.Env = []string{"CODEX_HOME=" + dir, "HOME=" + dir, "REWIND_MCP_TOKEN=" + key}
	for _, v := range []string{"PATH", "PATHEXT", "USERPROFILE", "SYSTEMROOT", "COMSPEC", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA"} {
		if val := os.Getenv(v); val != "" {
			cmd.Env = append(cmd.Env, v+"="+val)
		}
	}
	input, e := cmd.StdinPipe()
	require.NoError(t, e)
	output, e := cmd.StdoutPipe()
	require.NoError(t, e)
	require.NoError(t, cmd.Start())
	defer func() { input.Close(); cancel(); output.Close(); _ = cmd.Wait() }()
	reader := bufio.NewReader(output)
	rpc := func(id int, method string, args any) []byte {
		t.Helper()
		require.NoError(t, json.NewEncoder(input).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": args}))
		for {
			line, e := reader.ReadBytes('\n')
			require.NoError(t, e, method)
			var resp struct {
				ID     int
				Result json.RawMessage
				Error  *struct{ Code int }
			}
			if json.Unmarshal(line, &resp) != nil || resp.ID != id {
				continue
			}
			if resp.Error != nil {
				t.Fatalf("%s error %d", method, resp.Error.Code)
			}
			return resp.Result
		}
	}
	rpc(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "rewind_fixture", "version": "1"}})
	_, e = fmt.Fprintln(input, `{"jsonrpc":"2.0","method":"initialized"}`)
	require.NoError(t, e)
	res := rpc(2, "mcpServerStatus/list", map[string]string{"detail": "toolsAndAuthOnly"})
	if !bytes.Contains(res, []byte("test_agent_connection")) || !bytes.Contains(res, []byte("create_clipping_job")) {
		t.Fatalf("Codex did not discover the assignment tools (%d response bytes)", len(res))
	}
}
