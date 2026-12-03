package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tk-425/Codegraph/internal/cli"
	"github.com/tk-425/Codegraph/internal/config"
	"github.com/tk-425/Codegraph/internal/registry"
)

func expectedCLIBanner() []byte {
	return []byte(`▄▖   ▌          ▌
▌ ▛▌▛▌█▌▛▌▛▘▀▌▛▌▛▌
▙▖▙▌▙▌▙▖▙▌▌ █▌▙▌▌▌
        ▄▌    ▌   v.` + cli.Version + "\n\n")
}

var humanPrefix = regexp.MustCompile(`^[\x{1F000}-\x{1FAFF}\x{2100}-\x{27BF}\x{2B00}-\x{2BFF}]\x{FE0F}? [^ \t]`)

func requireAlignedOutput(t *testing.T, stream string, output []byte) {
	t.Helper()
	// Each in-place progress update must also start with a prefix.
	for _, line := range strings.Split(strings.ReplaceAll(string(output), "\r", "\n"), "\n") {
		if strings.TrimSpace(line) != "" && !humanPrefix.MatchString(line) {
			t.Errorf("%s line does not start with emoji + one space: %q", stream, line)
		}
	}
}

func TestHumanOutputAlignment(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Existing instruction files make all init output human text, rather than
	// mixing it with the intentional verbatim Markdown copy block.
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("# Instructions\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(t *testing.T, args []string, command string, exit int, stdout, stderr string) {
		t.Helper()
		result := runCLI(t, root, args...)
		payload := result.stdout
		banner := expectedCLIBanner()
		if command != "" {
			var found bool
			payload, found = bytes.CutPrefix(payload, banner)
			if !found || bytes.Contains(payload, banner) {
				t.Fatalf("%v: expected one banner at the start of stdout; stdout=%q", args, result.stdout)
			}
		} else if bytes.Contains(payload, banner) {
			t.Fatalf("%v: unexpected banner on stdout: %q", args, payload)
		}
		if result.exit != exit || !bytes.Contains(payload, []byte(stdout)) || !bytes.Contains(result.stderr, []byte(stderr)) {
			t.Fatalf("%v: exit=%d (want %d); stdout=%q; stderr=%q", args, result.exit, exit, result.stdout, result.stderr)
		}
		if command == "build" && !bytes.HasPrefix(payload, []byte("🔨 Building database...\n")) {
			t.Fatalf("build banner did not precede the existing first line: %q", result.stdout)
		}
		requireAlignedOutput(t, "stdout", payload)
		requireAlignedOutput(t, "stderr", result.stderr)
		t.Logf("%v (exit %d)\nstdout:\n%sstderr:\n%s", args, result.exit, result.stdout, result.stderr)
	}
	check(t, []string{"init"}, "init", 0, "✅ Done.", "")
	newSyntaxProjectAt(t, root, map[string]string{
		"source.go": "package fixture\nfunc Target(\n    value int,\n) {}\nfunc Caller() { Target(1) }\n",
	})
	check(t, []string{"build"}, "build", 0, "✅ Published graph:", "")
	check(t, []string{"build"}, "build", 0, "0 indexed, 1 skipped (unchanged)", "")

	regPath := filepath.Join(root, ".codegraph", registry.RegistryFile)
	seedRegistration(t, regPath, filepath.Join(root, "missing"), "missing", time.Unix(1, 0))
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	seedRegistration(t, regPath, alias, "alias", time.Unix(1, 0))

	for _, test := range []struct {
		args           []string
		command        string
		stdout, stderr string
		exit           int
	}{
		{[]string{"search", "Target"}, "search", "📍 source.go:2", "⚠️ Snapshot ", 0},
		{[]string{"signature", "Target"}, "signature", "📝 value int,", "⚠️ Snapshot ", 0},
		{[]string{"callers", "Target"}, "callers", "📍 source.go:5", "⚠️ Snapshot ", 0},
		{[]string{"callees", "Caller"}, "callees", "📍 source.go:5", "⚠️ Snapshot ", 0},
		{[]string{"implementations", "Unknown"}, "implementations", "🔧 No implementations found", "⚠️ Snapshot ", 0},
		{[]string{"health"}, "health", "📊 Symbols:", "", 0},
		{[]string{"stats"}, "stats", "📊 Call edges:", "⚠️ Snapshot ", 0},
		{[]string{"projects"}, "projects", "📁 NAME", "", 0},
		{[]string{"projects", "--deduplicate"}, "projects", "📋 name:", "", 0},
		{[]string{"prune"}, "prune", "⚠️ Aborted", "", 0},
		{[]string{"types", "Target"}, "types", "", "⚠️ Error: types command not yet implemented", 1},
		{[]string{"--help"}, "", "ℹ️ Available Commands:", "", 0},
		{[]string{"help", "search"}, "search", "ℹ️ Flags:", "", 0},
		{[]string{"search", "--help"}, "search", "ℹ️ Flags:", "", 0},
		{[]string{"--version"}, "", "🏷️ codegraph version " + cli.Version + "\n", "", 0},
		{[]string{"stats", "--unknown"}, "", "", "ℹ️ Usage:", 1},
		{[]string{"serch"}, "", "", "⚠️ Run 'codegraph --help' for usage.", 1},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			check(t, test.args, test.command, test.exit, test.stdout, test.stderr)
		})
	}
}

func TestOutputAlignmentKeepsMachineAndRawFormats(t *testing.T) {
	root := newSyntaxProject(t, map[string]string{"source.go": "package fixture\nfunc Target() {}\n"})
	requireBuild(t, root)

	result := runCLI(t, root, "stats", "--compact")
	const compact = "symbols:1 functions:1 methods:0 classes:0 edges:0\n"
	if result.exit != 0 || string(result.stdout) != compact || len(result.stderr) != 0 {
		t.Errorf("compact stats changed: exit=%d, stdout=%q stderr=%q", result.exit, result.stdout, result.stderr)
	}

	result = runCLI(t, root, "stats", "--json")
	if output := requireOneEnvelope(t, result); result.exit != 0 || output.Command != "stats" || output.Count != 1 || len(result.stderr) != 0 {
		t.Errorf("JSON stats changed: exit=%d stdout=%q stderr=%q", result.exit, result.stdout, result.stderr)
	}

	result = runCLI(t, root, "completion", "bash")
	if result.exit != 0 || !bytes.HasPrefix(result.stdout, []byte("# bash completion")) || len(result.stderr) != 0 {
		t.Errorf("bash completion changed: exit=%d stderr=%q", result.exit, result.stderr)
	}
	result = runCLI(t, root, "__completeNoDesc", "bui")
	if result.exit != 0 || !bytes.HasPrefix(result.stdout, []byte("build\n:")) || !bytes.HasPrefix(result.stderr, []byte("Completion ended with directive:")) {
		t.Errorf("completion protocol changed: exit=%d stdout=%q stderr=%q", result.exit, result.stdout, result.stderr)
	}

	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	const raw = "raw probe marker\n  indented marker\n"
	cfg.LSP["go"] = config.LSPConfig{Command: "/bin/sh", Args: []string{"-c", "printf 'raw probe marker\\n  indented marker\\n' >&2"}}
	if err := config.Save(root, cfg); err != nil {
		t.Fatal(err)
	}
	result = runCLI(t, root, "build", "--force", "--lsp-stderr")
	stderr := string(result.stderr)
	if result.exit != 0 || stderr == "" || strings.ReplaceAll(stderr, raw, "") != "" {
		t.Errorf("raw LSP stderr changed: exit=%d stderr=%q", result.exit, result.stderr)
	}
}
