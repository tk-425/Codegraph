package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tk-425/Codegraph/internal/config"
	"github.com/tk-425/Codegraph/internal/db"
	"github.com/tk-425/Codegraph/internal/indexer"
	"github.com/tk-425/Codegraph/internal/lsp"
	"github.com/tk-425/Codegraph/internal/terminal"
)

var forceFlag bool

type buildDiagnosticRecord struct {
	Language         string `json:"language"`
	Executable       string `json:"executable"`
	Category         string `json:"category"`
	Severity         string `json:"severity"`
	Reason           string `json:"reason"`
	Command          string `json:"command,omitempty"`
	DocumentationURL string `json:"documentation_url,omitempty"`
	ExplicitOverride bool   `json:"explicit_override"`
}

func buildDiagnosticRecords(diagnostics []lsp.LSPDiagnostic) []buildDiagnosticRecord {
	records := make([]buildDiagnosticRecord, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		record := buildDiagnosticRecord{Language: diagnostic.Language, Executable: diagnostic.Executable, Category: string(diagnostic.Category), Severity: string(diagnostic.Severity), Reason: diagnostic.Reason, ExplicitOverride: diagnostic.Overridden}
		if diagnostic.Guidance != nil {
			record.Command = diagnostic.Guidance.Command
			record.DocumentationURL = diagnostic.Guidance.Documentation
		}
		records = append(records, record)
	}
	return records
}

var buildCmd = &cobra.Command{
	Use:   "build",
	Short: "Build or rebuild the symbol database",
	Long: "Build the codegraph database by indexing all source files.\n\n" +
		"This command:\n" +
		"1. Scans for source files (respecting .codegraph/.cgignore)\n" +
		"2. Starts LSP servers for detected languages\n" +
		"3. Extracts symbols from all source files\n" +
		"4. Stores symbols in the database\n\n" +
		"Edit `.codegraph/.cgignore` and rerun `codegraph build` to change what gets indexed.\n\n" +
		"Use --force to recompute every file from the current inputs and replace the index atomically.",
	RunE: runBuild,
}

func init() {
	buildCmd.SetErrPrefix("Build failed:")
	buildCmd.Flags().BoolVar(&forceFlag, "force", false, "Recompute every file and replace the index atomically")
	supportJSON(buildCmd)
	rootCmd.AddCommand(buildCmd)
}

func runBuild(cmd *cobra.Command, args []string) error {
	out := cmd.OutOrStdout()
	if !jsonOutputFlag {
		if forceFlag {
			terminal.Printf(out, "🔄", "%s\n", Bold("Force rebuilding database..."))
		} else {
			terminal.Printf(out, "🔨", "%s\n", Bold("Building database..."))
		}
	}

	// Get current directory
	cwd, err := os.Getwd()
	if err != nil {
		return withCode("cwd_failed", fmt.Errorf("failed to get current directory: %w", err))
	}

	// Check if codegraph is initialized
	codegraphDir := filepath.Join(cwd, ".codegraph")
	if _, err := os.Stat(codegraphDir); os.IsNotExist(err) {
		return withCode("not_initialized", fmt.Errorf("codegraph not initialized. Run 'codegraph init' first"))
	}

	// Load config
	cfg, err := config.Load(cwd)
	if err != nil {
		return withCode("config_load_failed", fmt.Errorf("failed to load config: %w", err))
	}
	if !jsonOutputFlag {
		printBuildContext(cmd.OutOrStdout(), cfg)
	}

	ctx := commandContext(cmd)

	// Scan for files
	cgignorePath := filepath.Join(codegraphDir, ".cgignore")
	scanner, err := indexer.NewScanner(cwd, cgignorePath)
	if err != nil {
		return withCode("scan_failed", fmt.Errorf("failed to prepare scanner: %w", err))
	}
	files, err := scanner.Scan(ctx)
	if err != nil {
		return failure("scan_failed", fmt.Errorf("failed to scan files: %w", err))
	}

	languages := indexer.DetectedLanguages(files)
	if !jsonOutputFlag {
		if len(languages) == 0 {
			terminal.Printf(out, "⚠️", "%s\n", Warning("No supported source files found"))
		} else {
			terminal.Printf(out, "🔍", "Found %s files in %s languages (%s)\n", Info(len(files)), Info(len(languages)), Keyword(strings.Join(languages, ", ")))
		}
	}

	// Open database
	dbPath := cfg.GetDatabasePath(cwd)
	dbManager, err := db.NewManager(dbPath)
	if err != nil {
		return withCode("db_open_failed", fmt.Errorf("failed to open database: %w", err))
	}
	defer dbManager.Close()

	// A graph in another index format is never extended: only an explicitly
	// requested rebuild replaces it (D06), and the replacement runs inside
	// the publication transaction so a failed rebuild leaves the legacy
	// snapshot intact (R05, T23). Initialization is likewise deferred to
	// that publication — nothing writes a legacy database before it.
	formatErr := dbManager.CheckFormat()
	if formatErr != nil {
		var incompatible *db.IncompatibleFormatError
		if !errors.As(formatErr, &incompatible) {
			return withCode("database_init_failed", formatErr)
		}
		if !forceFlag {
			return withCode("index_format_incompatible", formatErr)
		}
	} else if err := dbManager.Initialize(); err != nil {
		return withCode("database_init_failed", fmt.Errorf("failed to initialize database: %w", err))
	}

	// Create indexer and run
	idx := indexer.NewIndexer(cfg, dbManager, cwd)
	if jsonOutputFlag {
		idx.SetProgressWriter(io.Discard)
	} else {
		idx.SetProgressWriter(out)
	}
	defer func() {
		// IndexProject shuts servers down itself; this covers early returns.
		if err := idx.Close(); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: LSP cleanup: %v\n", err)
		}
	}()

	if err := idx.IndexProject(ctx, files, forceFlag); err != nil {
		failureErr := failure("index_failed", fmt.Errorf("indexing failed: %w", err))
		if jsonOutputFlag {
			if writeErr := EmitJSON(cmd.OutOrStdout(), "build", nil, buildDiagnosticRecords(idx.Diagnostics()), []EnvelopeError{{Code: failureCode("index_failed", err), Message: failureErr.Error()}}, &OutputMetadata{Snapshot: idx.Snapshot(), Attempt: idx.Attempt(), Freshness: "unchecked"}); writeErr != nil {
				return writeErr
			}
		}
		return failureErr
	}

	diagnostics := idx.Diagnostics()
	if jsonOutputFlag {
		return EmitJSON(cmd.OutOrStdout(), "build", nil, buildDiagnosticRecords(diagnostics), nil, &OutputMetadata{Snapshot: idx.Snapshot(), Attempt: idx.Attempt(), Freshness: "unchecked"})
	}
	printDiagnostics(out, diagnostics)
	outcome := "Build succeeded."
	if snapshot := idx.Snapshot(); snapshot != nil {
		terminal.Printf(out, "📸", "Snapshot %s: %s (freshness unchecked)\n", snapshot.ID, snapshot.Quality)
		if snapshot.Quality == db.SnapshotQualityPartial {
			outcome = fmt.Sprintf("Build succeeded (snapshot quality: %s).", snapshot.Quality)
			// Explain the published snapshot, including phases retained on a no-op.
			for _, phase := range snapshot.Phases {
				if phase.Provider != "tree-sitter" && phase.Status != "failed" && phase.Status != "unsupported" && phase.Status != "fallback" {
					continue
				}
				reason := ""
				if phase.Reason != "" {
					reason = " — " + phase.Reason
				}
				terminal.Printf(out, "⚠️", "%s %s / %s: %s%s\n", phase.Language, phase.Phase, phase.Provider, phase.Status, reason)
			}
		}
	}
	terminal.Printf(out, "✅", "%s\n", outcome)
	return nil
}

// printBuildContext shows the effective Go build context once, when the
// project configures one. The JSON path never decorates.
func printBuildContext(out io.Writer, cfg *config.Config) {
	if flags := lsp.BuildFlags(cfg, "go"); len(flags) > 0 {
		terminal.Printf(out, "🏷️", "Go build context: %s\n", Info(strings.Join(flags, " ")))
	}
}

// printDiagnostics renders each condition without confusing a phase failure
// or a server-reported problem with startup unavailability.
func printDiagnostics(out io.Writer, diagnostics []lsp.LSPDiagnostic) {
	for _, diagnostic := range diagnostics {
		label := "diagnostic"
		switch diagnostic.Category {
		case lsp.ServerLog:
			terminal.Printf(out, "⚠️", "%s LSP server reported a problem (%s) [%s]: %s\n", diagnostic.Language, diagnostic.Executable, diagnostic.Severity, diagnostic.Reason)
			continue
		case lsp.MissingExecutable, lsp.InitializationFailure:
			label = "unavailable"
		case lsp.RequestFailed:
			label = "request failure"
		case lsp.CleanupFailed:
			label = "cleanup failure"
		}
		terminal.Printf(out, "⚠️", "%s LSP %s (%s): %s\n", diagnostic.Language, label, diagnostic.Executable, diagnostic.Reason)
		if diagnostic.Guidance == nil {
			continue
		}
		if diagnostic.Guidance.Command != "" {
			terminal.Printf(out, "💡", "Installation guidance: %s\n", diagnostic.Guidance.Command)
		}
		if diagnostic.Guidance.Documentation != "" {
			terminal.Printf(out, "📚", "Documentation: %s\n", diagnostic.Guidance.Documentation)
		}
	}
}
