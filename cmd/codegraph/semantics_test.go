package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tk-425/Codegraph/internal/config"
	"github.com/tk-425/Codegraph/internal/db"
)

// newSyntaxProject creates an initialized project whose language servers are
// all absent, so builds use tree-sitter only.
func newSyntaxProject(t *testing.T, files map[string]string) string {
	t.Helper()
	return newSyntaxProjectAt(t, t.TempDir(), files)
}

func newSyntaxProjectAt(t *testing.T, root string, files map[string]string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	for language := range cfg.LSP {
		cfg.LSP[language] = config.LSPConfig{Command: filepath.Join(root, "unavailable-lsp")}
	}
	if err := config.Save(root, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".codegraph", ".cgignore"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func requireBuild(t *testing.T, root string, args ...string) {
	t.Helper()
	result := runCLI(t, root, append([]string{"build", "--json"}, args...)...)
	if result.exit != 0 {
		t.Fatalf("build exit=%d; stdout=%s; stderr=%s", result.exit, result.stdout, result.stderr)
	}
}

func userVersion(t *testing.T, root string) int {
	t.Helper()
	conn, err := sql.Open("sqlite3", filepath.Join(root, ".codegraph", "graphs", "codegraph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var version int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}

// Tracer: a build through the CLI stores receiver-distinct identities in the
// current format, and a query reads both back.
func TestBuildStoresReceiverMethodsAsDistinctSymbols(t *testing.T) {
	root := newSyntaxProject(t, map[string]string{
		"receivers.go": "package fixture\n\ntype First struct{}\ntype Second struct{}\n\nfunc (First) Run() {}\n\nfunc (*Second) Run() {}\n",
	})
	requireBuild(t, root)

	result := runCLI(t, root, "search", "Run", "--json", "--exact")
	if result.exit != 0 {
		t.Fatalf("search exit=%d; stderr=%s", result.exit, result.stderr)
	}
	if found := requireOneEnvelope(t, result); found.Count != 2 {
		t.Errorf("search Run found %d symbols, want 2 (one per receiver): %s", found.Count, result.stdout)
	}
	if got := userVersion(t, root); got != db.FormatVersion {
		t.Errorf("user_version=%d, want %d", got, db.FormatVersion)
	}
}

// S4b.3 tracer: the real build/query path preserves known signature information
// from the snapshot, even if the source on disk changes after publication.
func TestSignatureCLITracer(t *testing.T) {
	root := newSyntaxProject(t, map[string]string{
		"source.go": "package fixture\n\nfunc SignatureTracer(\n input string,\n) bool { return input != \"\" }\n",
	})
	requireBuild(t, root)
	dbPath := filepath.Join(root, ".codegraph", "graphs", "codegraph.db")
	before := fileDigest(t, dbPath)
	if err := os.WriteFile(filepath.Join(root, "source.go"), []byte("package fixture\n\nfunc ChangedOnDisk() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := runCLI(t, root, "signature", "SignatureTracer", "--lang=go", "--json")
	if result.exit != 0 {
		t.Fatalf("signature exit=%d stdout=%s stderr=%s", result.exit, result.stdout, result.stderr)
	}
	env := requireOneEnvelope(t, result)
	if env.Count != 1 {
		t.Fatalf("count=%d, want one stored symbol: %s", env.Count, result.stdout)
	}
	var record struct {
		ID, Name, Source, Origin, Kind, Language, Signature, Documentation string
		SignatureStatus                                                    string `json:"signature_status"`
		DocumentationStatus                                                string `json:"documentation_status"`
	}
	if err := json.Unmarshal(env.Results[0], &record); err != nil {
		t.Fatal(err)
	}
	if record.ID == "" || record.Name != "SignatureTracer" || record.Source != "tree-sitter" || record.Origin != "stored" || record.Kind != "function" || record.Language != "go" {
		t.Fatalf("stored result lost identity, filters or provenance: %+v", record)
	}
	want := "func SignatureTracer(\n input string,\n) bool"
	if record.Signature != want || record.SignatureStatus != "available" || record.Documentation != "" || record.DocumentationStatus != "unavailable" {
		t.Fatalf("known stored signature/availability not preserved: %+v", record)
	}
	human := runCLI(t, root, "signature", "SignatureTracer", "--lang=go")
	const humanSignature = "📝 Signature information: func SignatureTracer(\n📝 input string,\n📝 ) bool"
	if human.exit != 0 || !strings.Contains(string(human.stdout), humanSignature) || !strings.Contains(string(human.stdout), "📚 Documentation: unavailable") || strings.Contains(string(human.stdout), "ChangedOnDisk") {
		t.Fatalf("human stored signature failed: exit=%d stdout=%s stderr=%s", human.exit, human.stdout, human.stderr)
	}
	for _, args := range [][]string{
		{"signature", "MissingName", "--json"},
		{"signature", "SignatureTracer", "--lang=rust", "--json"},
	} {
		empty := runCLI(t, root, args...)
		env := requireOneEnvelope(t, empty)
		if empty.exit != 0 || env.Count != 0 || len(env.Errors) != 0 || len(empty.stderr) != 0 {
			t.Fatalf("expected valid empty result for %v: exit=%d stdout=%s stderr=%s", args, empty.exit, empty.stdout, empty.stderr)
		}
	}
	emptyHuman := runCLI(t, root, "signature", "MissingName")
	if emptyHuman.exit != 0 || !strings.Contains(string(emptyHuman.stdout), "No function/method/variable") {
		t.Fatalf("empty human result: exit=%d stdout=%s stderr=%s", emptyHuman.exit, emptyHuman.stdout, emptyHuman.stderr)
	}
	help := runCLI(t, root, "signature", "--help")
	if help.exit != 0 || !strings.Contains(string(help.stdout), "not that a signature is complete") || !strings.Contains(string(help.stdout), "marked unavailable") {
		t.Fatalf("signature help overclaims: exit=%d stdout=%s stderr=%s", help.exit, help.stdout, help.stderr)
	}
	if fileDigest(t, dbPath) != before {
		t.Fatal("signature queries modified the published database")
	}
}

// S4b.1 tracer: the real CLI preserves stored identity and provenance without
// changing the published database while answering a filtered search.
func TestSearchCLITracer(t *testing.T) {
	root := newSyntaxProject(t, map[string]string{
		"source.go": "package fixture\n\nfunc SearchTracer() {}\n",
	})
	requireBuild(t, root)
	dbPath := filepath.Join(root, ".codegraph", "graphs", "codegraph.db")
	before := fileDigest(t, dbPath)
	result := runCLI(t, root, "search", "SearchTracer", "--exact", "--kind=function", "--lang=go", "--json")
	if result.exit != 0 {
		t.Fatalf("search exit=%d stdout=%s stderr=%s", result.exit, result.stdout, result.stderr)
	}
	env := requireOneEnvelope(t, result)
	if env.Count != 1 {
		t.Fatalf("count=%d, want one stored symbol: %s", env.Count, result.stdout)
	}
	var record struct {
		ID, Name, Source, Origin, Kind, Language string
	}
	if err := json.Unmarshal(env.Results[0], &record); err != nil {
		t.Fatal(err)
	}
	if record.ID == "" || record.Name != "SearchTracer" || record.Source != "tree-sitter" || record.Origin != "stored" || record.Kind != "function" || record.Language != "go" {
		t.Fatalf("stored result lost identity, filters or provenance: %+v", record)
	}
	if fileDigest(t, dbPath) != before {
		t.Fatal("search modified the published database")
	}
}

func TestSearchFilteredMissReportsSkippedFallback(t *testing.T) {
	root := newSyntaxProject(t, map[string]string{
		"source.go": "package fixture\n// OnlyTextMarker is not a declaration.\n",
	})
	requireBuild(t, root)
	for _, filter := range []string{"--exact", "--kind=class"} {
		result := runCLI(t, root, "search", "OnlyTextMarker", filter, "--json")
		if result.exit != 0 {
			t.Fatalf("filtered miss exit=%d: %s", result.exit, result.stderr)
		}
		if env := requireOneEnvelope(t, result); env.Count != 0 || len(env.Errors) != 0 {
			t.Fatalf("filtered miss fabricated symbol results or failed: %s", result.stdout)
		}
		var env struct {
			Metadata struct {
				Search struct {
					Skipped []struct{ Tier, Reason string } `json:"skipped_tiers"`
				}
			}
		}
		if err := json.Unmarshal(result.stdout, &env); err != nil {
			t.Fatal(err)
		}
		if len(env.Metadata.Search.Skipped) != 1 || env.Metadata.Search.Skipped[0].Tier != "ripgrep" || env.Metadata.Search.Skipped[0].Reason == "" {
			t.Fatalf("missing structured skip: %s", result.stdout)
		}
		if !strings.Contains(string(result.stderr), "skipped") {
			t.Fatalf("missing stderr skip notice: %s", result.stderr)
		}
		human := runCLI(t, root, "search", "OnlyTextMarker", filter)
		if human.exit != 0 || !strings.Contains(string(human.stderr), "skipped") || !strings.Contains(string(human.stdout), "No results") {
			t.Fatalf("human filtered miss: exit=%d stdout=%s stderr=%s", human.exit, human.stdout, human.stderr)
		}
	}
}

func TestSearchRejectsNegativeLimitBeforeSetup(t *testing.T) {
	root := t.TempDir()
	requireErrorCode(t, runCLI(t, root, "search", "x", "--limit=-1", "--json"), "invalid_arguments")
	human := runCLI(t, root, "search", "x", "--limit=-1")
	if human.exit == 0 || !strings.Contains(string(human.stderr), "limit") {
		t.Fatalf("negative limit: exit=%d stdout=%s stderr=%s", human.exit, human.stdout, human.stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".codegraph")); !os.IsNotExist(err) {
		t.Fatalf("invalid argument created project state: %v", err)
	}
}

func TestSearchTextUsesCodegraphEligibility(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("real ripgrep unavailable; CLI text eligibility not verified")
	}
	name := "space #é:line\nbreak.go"
	root := newSyntaxProject(t, map[string]string{
		name:          "package fixture\n// -literal[marker]\n",
		"excluded.go": "package fixture\n// -literal[marker]\n",
		"other.py":    "# -literal[marker]\n",
		".git/HEAD":   "ref: refs/heads/main\n",
		".gitignore":  "*.go\n",
	})
	if err := os.WriteFile(filepath.Join(root, ".codegraph", ".cgignore"), []byte("excluded.go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireBuild(t, root)
	dbPath := filepath.Join(root, ".codegraph", "graphs", "codegraph.db")
	before := fileDigest(t, dbPath)
	result := runCLI(t, root, "search", "--json", "--lang=go", "--limit=1", "--", "-literal[marker]")
	if result.exit != 0 {
		t.Fatalf("text query exit=%d stdout=%s stderr=%s", result.exit, result.stdout, result.stderr)
	}
	env := requireOneEnvelope(t, result)
	if env.Count != 1 {
		t.Fatalf("count=%d want 1: %s", env.Count, result.stdout)
	}
	var record struct {
		ID, File, Kind, Source, Origin, Context, Language string
		Line                                              int
	}
	if err := json.Unmarshal(env.Results[0], &record); err != nil {
		t.Fatal(err)
	}
	if record.ID != "" || record.File != name || record.Kind != "match" || record.Source != "ripgrep" || record.Origin != "text" || record.Language != "go" || record.Line != 2 || !strings.Contains(record.Context, "-literal[marker]") {
		t.Fatalf("text eligibility/path/provenance mismatch: %+v", record)
	}
	if fileDigest(t, dbPath) != before {
		t.Fatal("text fallback modified the published database")
	}
}

func TestSearchStoredLimitsAndCaseCompatibility(t *testing.T) {
	var source strings.Builder
	source.WriteString("package fixture\n")
	for i := 0; i < 25; i++ {
		source.WriteString("func SearchLimit" + strconv.Itoa(i) + "() {}\n")
	}
	root := newSyntaxProject(t, map[string]string{"source.go": source.String()})
	requireBuild(t, root)
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, 20},
		{[]string{"--limit=1"}, 1},
		{[]string{"--limit=0"}, 25},
		{[]string{"--exact"}, 0},
		{[]string{"--kind=class"}, 0},
		{[]string{"--lang=python"}, 0},
	} {
		args := append([]string{"search", "searchlimit", "--json"}, tc.args...)
		result := runCLI(t, root, args...)
		if result.exit != 0 {
			t.Fatalf("%v: exit=%d stdout=%s stderr=%s", args, result.exit, result.stdout, result.stderr)
		}
		if env := requireOneEnvelope(t, result); env.Count != tc.want {
			t.Fatalf("%v: count=%d want=%d", args, env.Count, tc.want)
		}
	}
}

// T41: depth 1 remains a one-hop, read-only query, not transitive traversal.
func TestCallQueriesDepthOnePreservesDirectResults(t *testing.T) {
	root := newSyntaxProject(t, map[string]string{
		"source.go": "package fixture\nfunc First() { Middle() }\nfunc Middle() { Last() }\nfunc Last() {}\n",
	})
	requireBuild(t, root)
	dbPath := filepath.Join(root, ".codegraph", "graphs", "codegraph.db")
	before := fileDigest(t, dbPath)
	for _, tc := range []struct{ command, symbol string }{
		{"callers", "Last"},
		{"callees", "First"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			for _, jsonMode := range []bool{false, true} {
				args := []string{tc.command, tc.symbol, "--lang=go"}
				if jsonMode {
					args = append(args, "--json")
				}
				implicit := runCLI(t, root, args...)
				explicit := runCLI(t, root, append(args, "--depth=1")...)
				if implicit.exit != 0 || explicit.exit != 0 {
					t.Fatalf("depth 1 failed: implicit=%+v explicit=%+v", implicit, explicit)
				}
				if !bytes.Equal(implicit.stdout, explicit.stdout) || !bytes.Equal(implicit.stderr, explicit.stderr) {
					t.Fatalf("explicit depth changed output: implicit=%+v explicit=%+v", implicit, explicit)
				}
				if jsonMode {
					env := requireOneEnvelope(t, explicit)
					if env.Count != 1 || len(env.Errors) != 0 {
						t.Fatalf("expected one direct result: %s", explicit.stdout)
					}
					var record struct{ Name, ID, Source, Origin string }
					if err := json.Unmarshal(env.Results[0], &record); err != nil {
						t.Fatal(err)
					}
					if record.Name != "Middle" || record.ID == "" || record.Source != "tree-sitter" || record.Origin != "stored" {
						t.Fatalf("direct result lost identity/provenance: %+v", record)
					}
				} else if !strings.Contains(string(explicit.stdout), "Middle") || strings.Count(string(explicit.stdout), "[function]") != 1 {
					t.Fatalf("missing direct human result: %s", explicit.stdout)
				}
			}
		})
	}
	if fileDigest(t, dbPath) != before {
		t.Fatal("depth 1 queries modified the published database")
	}
}

func TestCallQueriesRejectUnsupportedAndMalformedDepth(t *testing.T) {
	indexed := newSyntaxProject(t, map[string]string{"source.go": "package fixture\nfunc Target() {}\n"})
	requireBuild(t, indexed)
	dbPath := filepath.Join(indexed, ".codegraph", "graphs", "codegraph.db")
	before := fileDigest(t, dbPath)
	for _, command := range []string{"callers", "callees"} {
		for _, tc := range []struct{ depth, code string }{
			{"2", "not_implemented"},
			{"0", "not_implemented"},
			{"-1", "not_implemented"},
			{"2147483647", "not_implemented"},
			{"bad", "invalid_arguments"},
			{"1.5", "invalid_arguments"},
			{"", "invalid_arguments"},
			{"999999999999999999999999999999", "invalid_arguments"},
		} {
			t.Run(command+"/"+tc.depth, func(t *testing.T) {
				empty := t.TempDir()
				for _, root := range []string{empty, indexed} {
					args := []string{command, "Target", "--depth=" + tc.depth}
					result := runCLI(t, root, append(args, "--json")...)
					env := requireErrorCode(t, result, tc.code)
					if env.Command != command || env.Count != 0 || len(result.stderr) != 0 {
						t.Fatalf("unexpected rejection envelope: stdout=%s stderr=%s", result.stdout, result.stderr)
					}
					if tc.code == "not_implemented" && !bytes.Contains(result.stdout, []byte("only --depth=1")) {
						t.Fatalf("missing supported-depth guidance: %s", result.stdout)
					}
					human := runCLI(t, root, args...)
					wantStdout := expectedCLIBanner()
					if tc.code == "invalid_arguments" {
						wantStdout = nil
					}
					if human.exit == 0 || !bytes.Equal(human.stdout, wantStdout) || !bytes.Contains(human.stderr, []byte("depth")) {
						t.Fatalf("human rejection: exit=%d stdout=%s stderr=%s", human.exit, human.stdout, human.stderr)
					}
				}
				entries, err := os.ReadDir(empty)
				if err != nil || len(entries) != 0 {
					t.Fatalf("rejected query created project artifacts: entries=%v err=%v", entries, err)
				}
			})
		}
	}
	if fileDigest(t, dbPath) != before {
		t.Fatal("rejected depths modified the published database")
	}
}

func TestTypesAlwaysReportsUnsupported(t *testing.T) {
	indexed := newSyntaxProject(t, map[string]string{"source.go": "package fixture\ntype Reader struct{}\n"})
	requireBuild(t, indexed)
	dbPath := filepath.Join(indexed, ".codegraph", "graphs", "codegraph.db")
	before := fileDigest(t, dbPath)
	for _, flags := range [][]string{
		nil,
		{"--supertypes"},
		{"--subtypes"},
		{"--supertypes", "--subtypes"},
		{"--lang=go,java"},
		{"--supertypes", "--subtypes", "--lang=go,java"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			empty := t.TempDir()
			for _, root := range []string{empty, indexed} {
				args := append([]string{"types", "Reader"}, flags...)
				result := runCLI(t, root, append(args, "--json")...)
				env := requireErrorCode(t, result, "not_implemented")
				if env.Command != "types" || env.Count != 0 || len(result.stderr) != 0 {
					t.Fatalf("unexpected types envelope: stdout=%s stderr=%s", result.stdout, result.stderr)
				}
				var query struct{ Query string }
				if err := json.Unmarshal(result.stdout, &query); err != nil {
					t.Fatal(err)
				}
				if query.Query != "Reader" {
					t.Fatalf("types lost its query: %s", result.stdout)
				}
				human := runCLI(t, root, args...)
				if human.exit == 0 || !bytes.Equal(human.stdout, expectedCLIBanner()) || !bytes.Contains(human.stderr, []byte("types command not yet implemented")) {
					t.Fatalf("human types: exit=%d stdout=%s stderr=%s", human.exit, human.stdout, human.stderr)
				}
			}
			entries, err := os.ReadDir(empty)
			if err != nil || len(entries) != 0 {
				t.Fatalf("unsupported types created project artifacts: entries=%v err=%v", entries, err)
			}
		})
	}
	if fileDigest(t, dbPath) != before {
		t.Fatal("unsupported types modified the published database")
	}
}

func fileDigest(t *testing.T, path string) [32]byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(content)
}

// SC12 (D06): a graph from an earlier index format is never read or extended
// as if current; only build --force replaces it.
func TestLegacyIndexFormatRequiresExplicitRebuild(t *testing.T) {
	root := newSyntaxProject(t, map[string]string{
		"source.go": "package fixture\n\nfunc Target() {}\n\nfunc Caller() { Target() }\n",
	})
	requireBuild(t, root)
	dbPath := filepath.Join(root, ".codegraph", "graphs", "codegraph.db")
	conn, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec("PRAGMA user_version = 0"); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	legacy := fileDigest(t, dbPath)

	for _, args := range [][]string{
		{"callers", "Target", "--json"},
		{"search", "Target", "--json"},
		{"stats", "--json"},
		{"build", "--json"},
	} {
		requireErrorCode(t, runCLI(t, root, args...), "index_format_incompatible")
		if fileDigest(t, dbPath) != legacy {
			t.Fatalf("%v modified the legacy database", args)
		}
	}
	if human := runCLI(t, root, "callers", "Target"); human.exit == 0 || !bytes.Contains(human.stderr, []byte("build --force")) {
		t.Errorf("human query on legacy index: exit=%d stderr=%s", human.exit, human.stderr)
	}

	// Health is diagnostic: it exits 0 but must not call this database healthy.
	health := runCLI(t, root, "health", "--json")
	if health.exit != 0 {
		t.Errorf("health exit=%d, want 0", health.exit)
	}
	databaseOK, sawDatabase := false, false
	for _, raw := range requireOneEnvelope(t, health).Results {
		var record struct {
			Category string `json:"category"`
			OK       bool   `json:"ok"`
			Detail   string `json:"detail"`
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			t.Fatal(err)
		}
		switch record.Category {
		case "database":
			databaseOK, sawDatabase = record.OK, true
			if !strings.Contains(record.Detail, "build --force") {
				t.Errorf("health database detail=%q, want build --force guidance", record.Detail)
			}
		case "stats":
			t.Errorf("health reported stats from a legacy index: %s", raw)
		}
	}
	if !sawDatabase || databaseOK {
		t.Errorf("health database record present=%v ok=%v, want ok=false; stdout=%s", sawDatabase, databaseOK, health.stdout)
	}
	if human := runCLI(t, root, "health"); human.exit != 0 || bytes.Contains(human.stdout, []byte("accessible")) || !bytes.Contains(human.stdout, []byte("build --force")) {
		t.Errorf("human health on legacy index: exit=%d stdout=%s", human.exit, human.stdout)
	}
	if fileDigest(t, dbPath) != legacy {
		t.Fatal("health modified the legacy database")
	}

	requireBuild(t, root, "--force")
	if got := userVersion(t, root); got != db.FormatVersion {
		t.Errorf("after force rebuild user_version=%d, want %d", got, db.FormatVersion)
	}
	if found := requireOneEnvelope(t, runCLI(t, root, "search", "Target", "--json", "--exact")); found.Count != 1 {
		t.Errorf("search after rebuild = %d, want 1", found.Count)
	}
}

// T40: a project whose path needs percent-encoding builds and answers queries.
func TestAwkwardProjectPathBuildsAndQueries(t *testing.T) {
	root := newSyntaxProjectAt(t, filepath.Join(t.TempDir(), "a ?#é𝔘 b"), map[string]string{
		"dir #1/source.go": "package fixture\n\nfunc Target() {}\n",
	})
	requireBuild(t, root)
	result := runCLI(t, root, "search", "Target", "--json", "--exact")
	if found := requireOneEnvelope(t, result); found.Count != 1 {
		t.Fatalf("search in awkward path found %d: %s; stderr=%s", found.Count, result.stdout, result.stderr)
	}
	if !bytes.Contains(result.stdout, []byte("dir #1/source.go")) {
		t.Errorf("result path not preserved: %s", result.stdout)
	}
}

// T23: a forced rebuild of a legacy index that fails before it can publish
// leaves the legacy database byte-for-byte intact — data and version stamp
// — because nothing writes a legacy graph until a publication succeeds.
func TestFailedForceRebuildPreservesLegacyIndex(t *testing.T) {
	root := newSyntaxProject(t, map[string]string{
		"source.go": "package fixture\n\nfunc Target() {}\n\nfunc Caller() { Target() }\n",
	})
	requireBuild(t, root)
	dbPath := filepath.Join(root, ".codegraph", "graphs", "codegraph.db")
	conn, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec("PRAGMA user_version = 0"); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	legacy := fileDigest(t, dbPath)

	// A rebuild that cannot finish: its source is unreadable, so the
	// attempt fails before any publication could run.
	source := filepath.Join(root, "source.go")
	if err := os.Chmod(source, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(source, 0o644) })
	result := runCLI(t, root, "build", "--json", "--force")
	if result.exit == 0 {
		t.Fatalf("T23: failed rebuild reported success: %s", result.stdout)
	}

	if fileDigest(t, dbPath) != legacy {
		t.Error("T23: failed forced rebuild modified the legacy database")
	}
	if got := userVersion(t, root); got != 0 {
		t.Errorf("T23: legacy version stamp after failed rebuild = %d, want 0", got)
	}
	// The transition outcome stays explicit: the legacy index still refuses.
	requireErrorCode(t, runCLI(t, root, "search", "Target", "--json"), "index_format_incompatible")
}
