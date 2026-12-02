package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tk-425/Codegraph/internal/config"
	"github.com/tk-425/Codegraph/internal/db"
)

// Re-execute the test binary in a fresh process, entering the real main().
// Exit directly so Go's test-status text cannot contaminate CLI stdout.
func TestCLIHelperProcess(t *testing.T) {
	if os.Getenv("CODEGRAPH_CLI_CHILD") != "1" {
		return
	}
	separator := slices.Index(os.Args, "--")
	if separator < 0 {
		os.Exit(2)
	}
	os.Args = append([]string{"codegraph"}, os.Args[separator+1:]...)
	main()
	os.Exit(0)
}

func cliCommand(t *testing.T, root string, args ...string) *exec.Cmd {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	childArgs := append([]string{"-test.run=^TestCLIHelperProcess$", "--"}, args...)
	command := exec.Command(binary, childArgs...)
	command.Dir = root
	command.Env = append(os.Environ(), "CODEGRAPH_CLI_CHILD=1", "HOME="+root)
	command.WaitDelay = time.Second
	return command
}

type cliResult struct {
	stdout, stderr []byte
	exit           int
}

func runCLI(t *testing.T, root string, args ...string) cliResult {
	t.Helper()
	command := cliCommand(t, root, args...)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- command.Wait() }()
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
		_ = command.Process.Kill()
		<-waited
		t.Fatalf("CLI watchdog expired for %v; stderr=%s", args, stderr.String())
	}
	return cliResult{stdout.Bytes(), stderr.Bytes(), command.ProcessState.ExitCode()}
}

type envelope struct {
	Command string            `json:"command"`
	Count   int               `json:"count"`
	Results []json.RawMessage `json:"results"`
	Errors  []struct {
		Code string `json:"code"`
	} `json:"errors"`
}

// requireOneEnvelope asserts stdout holds exactly one envelope with every key.
func requireOneEnvelope(t *testing.T, result cliResult) envelope {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(result.stdout))
	var raw map[string]json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		t.Fatalf("stdout is not one JSON envelope: %v; stdout=%q; stderr=%q; exit=%d", err, result.stdout, result.stderr, result.exit)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		t.Fatalf("extra stdout after envelope: value=%v, err=%v", extra, err)
	}
	for _, key := range []string{"command", "query", "count", "results", "errors"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("envelope missing %q", key)
		}
	}
	var decoded envelope
	if err := json.Unmarshal(result.stdout, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Count != len(decoded.Results) {
		t.Errorf("count=%d does not equal result records=%d", decoded.Count, len(decoded.Results))
	}
	return decoded
}

// TestHealthCLITracer reaches the real command through a compatible database,
// with a missing executable reported as a diagnostic rather than a CLI failure.
func TestHealthCLITracer(t *testing.T) {
	root := t.TempDir()
	cfg := config.DefaultConfig()
	missing := filepath.Join(root, "missing-gopls")
	cfg.LSP["go"] = config.LSPConfig{Command: missing, Args: []string{"serve"}}
	if err := config.Save(root, cfg); err != nil {
		t.Fatal(err)
	}
	manager, err := db.NewManager(cfg.GetDatabasePath(root))
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Initialize(); err != nil {
		_ = manager.Close()
		t.Fatal(err)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}

	result := runCLI(t, root, "health", "--json")
	output := requireOneEnvelope(t, result)
	if result.exit != 0 || len(result.stderr) != 0 || output.Command != "health" || len(output.Errors) != 0 {
		t.Fatalf("health: exit=%d stdout=%s stderr=%s", result.exit, result.stdout, result.stderr)
	}
	found := false
	for _, raw := range output.Results {
		var record struct {
			Category, Name, Detail string
			OK                     bool
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			t.Fatal(err)
		}
		if record.Category == "lsp" && record.Name == "go" {
			if found || record.OK || !strings.Contains(record.Detail, missing) {
				t.Fatalf("missing executable diagnostic: %+v", record)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("no Go executable diagnostic: %s", result.stdout)
	}
}

func TestHealthJavaSelectionProcess(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	workspaces := make(map[string]bool)
	for _, test := range []struct {
		name, command string
		automatic     bool
		legacy        bool
	}{
		{name: "automatic first project", command: "jdtls", automatic: true},
		{name: "automatic second project", command: "jdtls", automatic: true},
		{name: "custom workspace", command: "jdtls"},
		{name: "legacy shared workspace", command: "jdtls", legacy: true},
		{name: "custom command", command: "custom-java"},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent := t.TempDir()
			project := filepath.Join(parent, "java project #😀")
			if err := os.MkdirAll(project, 0o755); err != nil {
				t.Fatal(err)
			}
			root, err := filepath.EvalSymlinks(project)
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(root, "bin")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			marker := filepath.Join(root, "server-started")
			if err := os.WriteFile(filepath.Join(bin, test.command), []byte(fmt.Sprintf("#!/bin/sh\nprintf started > %q\n", marker)), 0o755); err != nil {
				t.Fatal(err)
			}
			cfg := config.DefaultConfig()
			workspace := filepath.Join(root, ".codegraph", "jdtls-workspace")
			args := []string{"-data", filepath.Join(root, "custom java workspace")}
			switch {
			case test.automatic:
				args = []string{"-data", workspace}
				workspaces[workspace] = true
			case test.legacy:
				args = []string{"-data", "/tmp/jdtls-workspace"}
			}
			if !test.automatic {
				cfg.LSP["java"] = config.LSPConfig{Command: test.command, Args: args}
			}
			if err := config.Save(root, cfg); err != nil {
				t.Fatal(err)
			}
			manager, err := db.NewManager(cfg.GetDatabasePath(root))
			if err != nil {
				t.Fatal(err)
			}
			if err := manager.Initialize(); err != nil {
				_ = manager.Close()
				t.Fatal(err)
			}
			if err := manager.Close(); err != nil {
				t.Fatal(err)
			}
			configPath := filepath.Join(root, ".codegraph", "config.toml")
			read := func(path string) []byte {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			configBefore, dbBefore := read(configPath), read(cfg.GetDatabasePath(root))
			detail := fmt.Sprintf("command=%q; args=%q; executable available; initialization unchecked; capabilities unchecked", test.command, args)
			for _, jsonMode := range []bool{true, false} {
				cliArgs := []string{"health"}
				if jsonMode {
					cliArgs = append(cliArgs, "--json")
				}
				result := runCLI(t, root, cliArgs...)
				if result.exit != 0 || len(result.stderr) != 0 {
					t.Fatalf("health %v: exit=%d stdout=%s stderr=%s", cliArgs, result.exit, result.stdout, result.stderr)
				}
				if jsonMode {
					output := requireOneEnvelope(t, result)
					if output.Command != "health" || len(output.Errors) != 0 {
						t.Fatalf("unexpected health envelope: %s", result.stdout)
					}
					found := false
					for _, raw := range output.Results {
						var record struct {
							Category, Name, Detail string
							OK                     bool
						}
						if err := json.Unmarshal(raw, &record); err != nil {
							t.Fatal(err)
						}
						if record.Category == "lsp" && record.Name == "java" {
							if found || !record.OK || record.Detail != detail {
								t.Fatalf("unexpected Java server: %+v, want %s", record, detail)
							}
							found = true
						}
					}
					if !found {
						t.Fatalf("missing Java diagnostic: %s", result.stdout)
					}
				} else if !bytes.Contains(result.stdout, []byte("java: "+detail)) {
					t.Fatalf("human output missing effective Java server: %s", result.stdout)
				}
				for _, path := range []string{marker, filepath.Join(root, "custom java workspace"), workspace} {
					if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("health created %s: stat=%v", path, err)
					}
				}
				if !bytes.Equal(configBefore, read(configPath)) || !bytes.Equal(dbBefore, read(cfg.GetDatabasePath(root))) {
					t.Fatal("health changed config or database bytes")
				}
			}
		})
	}
	if len(workspaces) != 2 {
		t.Fatalf("automatic projects share a workspace: %v", workspaces)
	}
}

func TestHealthEffectiveServersProcess(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, test := range []struct {
		name, version               string
		wrapper, native, available  bool
		nativeMode                  os.FileMode
		override, argsOnly, missing bool
	}{
		{name: "native without wrapper", version: "7.0.2", nativeMode: 0o755, native: true, available: true},
		{name: "older wrapper", version: "5.6.3", nativeMode: 0o755, wrapper: true, available: true},
		{name: "no local package", wrapper: true, available: true},
		{name: "no local binary", version: "7.0.2", wrapper: true, available: true},
		{name: "invalid local version", version: "unknown", nativeMode: 0o755, wrapper: true, available: true},
		{name: "explicit command", version: "7.0.2", nativeMode: 0o755, override: true, available: true},
		{name: "explicit arguments", version: "7.0.2", nativeMode: 0o755, wrapper: true, argsOnly: true, available: true},
		{name: "missing override", version: "7.0.2", nativeMode: 0o755, override: true, missing: true},
		{name: "nonexecutable native", version: "7.0.2", nativeMode: 0o644, native: true},
		{name: "missing wrapper"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(root, "bin")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			marker := filepath.Join(root, "server-started")
			writeServer := func(path string, mode os.FileMode) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(fmt.Sprintf("#!/bin/sh\nprintf started > %q\n", marker)), mode); err != nil {
					t.Fatal(err)
				}
			}
			if test.wrapper {
				writeServer(filepath.Join(bin, "typescript-language-server"), 0o755)
			}
			if test.version != "" {
				pkg := filepath.Join(root, "node_modules", "typescript")
				if err := os.MkdirAll(pkg, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(fmt.Sprintf(`{"version":%q}`, test.version)), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			native := filepath.Join(root, "node_modules", ".bin", "tsc")
			if test.nativeMode != 0 {
				writeServer(native, test.nativeMode)
			}
			cfg := config.DefaultConfig()
			command, args := "typescript-language-server", []string{"--stdio"}
			if test.native {
				command, args = native, []string{"--lsp", "--stdio"}
			}
			if test.override || test.argsOnly {
				command, args = "typescript-language-server", []string{"--stdio", "--workspace", "custom path"}
				if test.override {
					command = filepath.Join(root, "custom-server")
					if !test.missing {
						writeServer(command, 0o755)
					}
				}
				for _, language := range []string{"typescript", "typescriptreact"} {
					cfg.LSP[language] = config.LSPConfig{Command: command, Args: args}
				}
			}
			if err := config.Save(root, cfg); err != nil {
				t.Fatal(err)
			}
			manager, err := db.NewManager(cfg.GetDatabasePath(root))
			if err != nil {
				t.Fatal(err)
			}
			if err := manager.Initialize(); err != nil {
				_ = manager.Close()
				t.Fatal(err)
			}
			if err := manager.Close(); err != nil {
				t.Fatal(err)
			}
			configPath := filepath.Join(root, ".codegraph", "config.toml")
			read := func(path string) []byte {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			configBefore, dbBefore := read(configPath), read(cfg.GetDatabasePath(root))
			prefix := fmt.Sprintf("command=%q; args=%q; executable ", command, args)
			if test.available {
				prefix += "available;"
			} else {
				prefix += "unavailable:"
			}
			for _, jsonMode := range []bool{true, false} {
				cliArgs := []string{"health"}
				if jsonMode {
					cliArgs = append(cliArgs, "--json")
				}
				result := runCLI(t, root, cliArgs...)
				if result.exit != 0 || len(result.stderr) != 0 {
					t.Fatalf("health %v: exit=%d stdout=%s stderr=%s", cliArgs, result.exit, result.stdout, result.stderr)
				}
				if jsonMode {
					output := requireOneEnvelope(t, result)
					if len(output.Errors) != 0 {
						t.Fatalf("diagnostic became query error: %s", result.stdout)
					}
					found := map[string]bool{}
					for _, raw := range output.Results {
						var record struct {
							Category, Name, Detail string
							OK                     bool
						}
						if err := json.Unmarshal(raw, &record); err != nil {
							t.Fatal(err)
						}
						if record.Category != "lsp" || (record.Name != "typescript" && record.Name != "typescriptreact") {
							continue
						}
						if found[record.Name] || record.OK != test.available || !strings.HasPrefix(record.Detail, prefix) || !strings.HasSuffix(record.Detail, "; initialization unchecked; capabilities unchecked") {
							t.Fatalf("unexpected effective server: %+v, want prefix %s available=%v", record, prefix, test.available)
						}
						found[record.Name] = true
					}
					if len(found) != 2 {
						t.Fatalf("missing TS/TSX diagnostics: %s", result.stdout)
					}
				} else {
					for _, language := range []string{"typescript", "typescriptreact"} {
						if !bytes.Contains(result.stdout, []byte(language+": "+prefix)) {
							t.Fatalf("human output missing effective %s: %s", language, result.stdout)
						}
					}
					if !bytes.Contains(result.stdout, []byte("; initialization unchecked; capabilities unchecked")) {
						t.Fatalf("human output claims unchecked work: %s", result.stdout)
					}
				}
				if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("health started a server: marker stat=%v", err)
				}
				if !bytes.Equal(configBefore, read(configPath)) || !bytes.Equal(dbBefore, read(cfg.GetDatabasePath(root))) {
					t.Fatal("health changed project config or database")
				}
			}
		})
	}
}

func requireErrorCode(t *testing.T, result cliResult, code string) envelope {
	t.Helper()
	if result.exit == 0 {
		t.Errorf("exit=0, want failure; stdout=%s", result.stdout)
	}
	decoded := requireOneEnvelope(t, result)
	if len(decoded.Errors) != 1 || decoded.Errors[0].Code != code {
		t.Errorf("errors=%+v, want one %q", decoded.Errors, code)
	}
	return decoded
}

func TestJSONRejectsCommandsWithoutJSONOutput(t *testing.T) {
	for _, args := range [][]string{
		{"init", "--json"},
		{"prune", "--json", "--force"},
		{"--json"},
		{"help", "search", "--json"},
		{"search", "--help", "--json"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			root := t.TempDir()
			requireErrorCode(t, runCLI(t, root, args...), "json_unsupported")
			if _, err := os.Stat(filepath.Join(root, ".codegraph")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("rejected JSON invocation still changed the project (stat=%v)", err)
			}
		})
	}
}

func TestJSONReportsInvalidArgumentsAnywhereOnTheLine(t *testing.T) {
	for _, args := range [][]string{
		{"search", "--bogus", "Target", "--json"},
		{"search", "--json"},
		{"--json", "no-such-command"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			requireErrorCode(t, runCLI(t, t.TempDir(), args...), "invalid_arguments")
		})
	}
}

func TestHumanFlagErrorKeepsUsageOnStderr(t *testing.T) {
	result := runCLI(t, t.TempDir(), "search", "x", "--bogus")
	if result.exit == 0 {
		t.Error("unknown flag returned success")
	}
	if len(result.stdout) != 0 {
		t.Errorf("human-mode usage reached stdout: %q", result.stdout)
	}
	if !bytes.Contains(result.stderr, []byte("unknown flag: --bogus")) || !bytes.Contains(result.stderr, []byte("Usage:")) {
		t.Errorf("stderr lacks the error and usage: %q", result.stderr)
	}
}

func buildProtocolPeer(t *testing.T) string {
	t.Helper()
	fixture, err := filepath.Abs(filepath.Join("..", "..", "testdata", "characterization", "lsp"))
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "scripted-lsp")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "go", "build", "-o", binary, fixture).CombinedOutput(); err != nil {
		t.Fatalf("build protocol peer: %v\n%s", err, output)
	}
	return binary
}

func TestJSONBuildInterruptReportsCancelledAndReapsServer(t *testing.T) {
	root := t.TempDir()
	pidfile := filepath.Join(t.TempDir(), "peer.pid")
	cfg := config.DefaultConfig()
	cfg.LSP["go"] = config.LSPConfig{Command: buildProtocolPeer(t), Args: []string{"-mode", "block-after-initialize", "-pidfile", pidfile}}
	cfg.LSPTimeouts = config.LSPTimeoutsConfig{RequestSeconds: 30, ShutdownGracefulSeconds: 1, ShutdownForceSeconds: 1}
	if err := config.Save(root, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".codegraph", ".cgignore"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "source.go"), []byte("package fixture\n\nfunc Target() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	command := cliCommand(t, root, "build", "--json")
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- command.Wait() }()
	t.Cleanup(func() {
		if command.ProcessState == nil {
			_ = command.Process.Kill()
			<-waited
		}
	})

	// The peer answers initialize, then stops reading: the build is now
	// blocked on a request that the 30-second budget would not end soon.
	var pid int
	deadline := time.Now().Add(10 * time.Second)
	for pid == 0 {
		if data, err := os.ReadFile(pidfile); err == nil && len(data) > 0 {
			pid, _ = strconv.Atoi(string(data))
		}
		if time.Now().After(deadline) {
			t.Fatalf("peer never started; stderr=%s", stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if err := command.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
		t.Fatalf("T35: interrupted build did not exit; stderr=%s", stderr.String())
	}

	decoded := requireErrorCode(t, cliResult{stdout.Bytes(), stderr.Bytes(), command.ProcessState.ExitCode()}, "cancelled")
	if decoded.Command != "build" {
		t.Errorf("command=%q, want build", decoded.Command)
	}
	quality := decodeQuality(t, cliResult{stdout.Bytes(), stderr.Bytes(), command.ProcessState.ExitCode()})
	if quality.Metadata.Attempt == nil || quality.Metadata.Attempt.Outcome != "cancelled" {
		t.Fatalf("cancelled attempt missing from output: %s", stdout.String())
	}
	manager, err := db.OpenReadOnly(cfg.GetDatabasePath(root))
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	attempt, err := manager.LatestAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if attempt == nil || attempt.Outcome != "cancelled" {
		t.Fatalf("cancelled attempt not finalized: %+v", attempt)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("T35: language server %d survived the interrupted build (kill -0: %v)", pid, err)
	}
}

func TestBuildOutcome(t *testing.T) {
	for _, test := range []struct {
		name, source, want string
	}{
		{"complete", "", "✅ Build succeeded."},
		{"partial", "package fixture\nfunc Target() {}\n", "✅ Build succeeded (snapshot quality: partial)."},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			cfg := config.DefaultConfig()
			cfg.LSP["go"] = config.LSPConfig{Command: filepath.Join(root, "missing-lsp")}
			if err := config.Save(root, cfg); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".codegraph", ".cgignore"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if test.source != "" {
				if err := os.WriteFile(filepath.Join(root, "source.go"), []byte(test.source), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			result := runCLI(t, root, "build", "--force")
			last := strings.Split(strings.TrimSpace(string(result.stdout)), "\n")
			for _, want := range []string{"🔄 Force rebuilding", "📊 Extracted", "🔗 Extracted", "📋 Build work:", "✅ Published graph:", "📸 Snapshot "} {
				if !bytes.Contains(result.stdout, []byte(want)) {
					t.Errorf("missing %q in stdout: %s", want, result.stdout)
				}
			}
			if test.source != "" && (!bytes.Contains(result.stdout, []byte("\r📄 [go]")) || !bytes.Contains(result.stdout, []byte("⚠️ go "))) {
				t.Errorf("missing prefixed progress or diagnostic: %s", result.stdout)
			}
			if result.exit != 0 || len(result.stderr) != 0 || last[len(last)-1] != test.want {
				t.Fatalf("want final stdout line %q; got exit=%d stdout=%q stderr=%q", test.want, result.exit, result.stdout, result.stderr)
			}
		})
	}
}

func TestBuildOutcomeFailure(t *testing.T) {
	root := t.TempDir()
	result := runCLI(t, root, "build")
	if result.exit == 0 || !bytes.Contains(result.stderr, []byte("⚠️ Build failed: codegraph not initialized")) ||
		bytes.Contains(result.stdout, []byte("Build failed:")) || bytes.Contains(result.stdout, []byte("Build succeeded")) ||
		bytes.Contains(result.stderr, []byte("Build succeeded")) {
		t.Fatalf("expected build failure on stderr; got exit=%d stdout=%q stderr=%q", result.exit, result.stdout, result.stderr)
	}
	payload, found := bytes.CutPrefix(result.stdout, expectedCLIBanner())
	if !found {
		t.Fatalf("expected build banner on stdout; got %q", result.stdout)
	}
	requireAlignedOutput(t, "stdout", payload)
	requireAlignedOutput(t, "stderr", result.stderr)

	result = runCLI(t, root, "build", "--json")
	envelope := requireOneEnvelope(t, result)
	if result.exit == 0 || len(result.stderr) != 0 || envelope.Command != "build" ||
		len(envelope.Errors) != 1 || envelope.Errors[0].Code != "not_initialized" ||
		bytes.Contains(result.stdout, []byte("Build failed:")) || bytes.Contains(result.stdout, []byte("Build succeeded")) {
		t.Fatalf("expected a JSON build error only; got exit=%d stdout=%q stderr=%q", result.exit, result.stdout, result.stderr)
	}
}

// One real CLI invocation connects extraction, publication and output.
func TestBuildSnapshotTracer(t *testing.T) {
	root := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.LSP["go"] = config.LSPConfig{Command: filepath.Join(root, "missing-lsp")}
	if err := config.Save(root, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".codegraph", ".cgignore"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "source.go"), []byte("package fixture\nfunc Target() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := runCLI(t, root, "build", "--json")
	envelope := requireOneEnvelope(t, result)
	if result.exit != 0 || len(result.stderr) != 0 || envelope.Command != "build" || len(envelope.Errors) != 0 ||
		bytes.Contains(result.stdout, []byte("Build succeeded")) || bytes.Contains(result.stdout, []byte("Build failed:")) {
		t.Fatalf("expected JSON build success only; got exit=%d stdout=%q stderr=%q", result.exit, result.stdout, result.stderr)
	}
	var output struct {
		Metadata struct {
			Snapshot  *db.Snapshot `json:"snapshot"`
			Freshness string       `json:"freshness"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(result.stdout, &output); err != nil {
		t.Fatal(err)
	}
	m, err := db.OpenReadOnly(cfg.GetDatabasePath(root))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	stored, err := m.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil || output.Metadata.Snapshot == nil || stored.ID == "" || stored.ID != output.Metadata.Snapshot.ID || output.Metadata.Freshness != "unchecked" {
		t.Fatalf("output=%+v stored=%+v", output.Metadata, stored)
	}
}

func TestJSONBrokenStdoutFailsWithoutRetry(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	reader.Close()
	defer writer.Close()

	command := cliCommand(t, t.TempDir(), "health", "--json")
	var stderr bytes.Buffer
	command.Stdout, command.Stderr = writer, &stderr
	if err := command.Run(); err == nil {
		t.Fatal("T36: write to a closed stdout reported success")
	}
	if bytes.Contains(stderr.Bytes(), []byte(`"command"`)) {
		t.Errorf("T36: envelope re-sent to stderr after stdout failed: %s", stderr.String())
	}
}
