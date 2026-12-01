package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tk-425/Codegraph/internal/config"
	"github.com/tk-425/Codegraph/internal/ignore"
	"github.com/tk-425/Codegraph/internal/registry"
	"github.com/tk-425/Codegraph/internal/terminal"
)

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Initialize codegraph in the current project",
	Long: `Initialize codegraph by:
1. Creating .codegraph/ directory
2. Creating config.toml with LSP configurations
3. Creating .cgignore seeded from .gitignore
4. Adding .codegraph/ to .gitignore

Existing config.toml and .cgignore files are preserved.
After initialization, edit .codegraph/.cgignore to customize what gets indexed,
then run 'codegraph build' to index your project.`,
	RunE: runInit,
}

func init() {
	rootCmd.AddCommand(initCmd)
}

func runInit(cmd *cobra.Command, args []string) error {
	out := cmd.OutOrStdout()
	terminal.Printf(out, "📁", "%s\n", Bold("Initializing codegraph..."))

	// Get current directory
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("failed to get current directory: %w", err)
	}

	// 1. Create .codegraph directory
	codegraphDir := filepath.Join(cwd, ".codegraph")
	graphsDir := filepath.Join(codegraphDir, "graphs")
	if err := os.MkdirAll(graphsDir, 0755); err != nil {
		return fmt.Errorf("failed to create .codegraph directory: %w", err)
	}

	// 2. Create config.toml
	cfg := config.DefaultConfig()
	switch err := config.SaveIfAbsent(cwd, cfg); {
	case errors.Is(err, os.ErrExist):
		terminal.Printf(out, "📁", "Preserved %s\n", Path(".codegraph/config.toml"))
	case err != nil:
		return fmt.Errorf("failed to create config: %w", err)
	default:
		terminal.Printf(out, "📁", "Created %s\n", Path(".codegraph/config.toml"))
	}

	// 3. Create .cgignore
	switch err := ignore.CreateDefaultCGIgnore(codegraphDir, cwd); {
	case errors.Is(err, os.ErrExist):
		terminal.Printf(out, "📁", "Preserved %s\n", Path(".codegraph/.cgignore"))
	case err != nil:
		return fmt.Errorf("failed to create .cgignore: %w", err)
	default:
		terminal.Printf(out, "📁", "Created %s (seeded from %s when available)\n", Path(".codegraph/.cgignore"), Dim("\".gitignore\""))
	}

	// 4. Update .gitignore
	if added, err := updateGitignore(cwd); err != nil {
		terminal.Printf(out, "⚠️", "%s: %v\n", Warning("Could not update .gitignore"), err)
	} else if added {
		terminal.Printf(out, "📝", "Added %s to .gitignore\n", Dim("\".codegraph/\""))
	} else {
		terminal.Printf(out, "⏭️", "%s already has %s\n", Path(".gitignore"), Dim("\".codegraph/\""))
	}

	// 5. Register project
	if err := registerProject(cmd.Context(), cwd); err != nil {
		terminal.Printf(out, "⚠️", "%s: %v\n", Warning("Failed to register project"), err)
	} else {
		terminal.Printf(out, "📋", "%s\n", Success("Registered project in global registry"))
	}

	reportAgentNoteResult(out, applyAgentNote(cwd))

	terminal.Printf(out, "✅", "%s\n", Success("Done. Edit .codegraph/.cgignore to customize what gets indexed, then run 'codegraph build'."))

	return nil
}

func reportAgentNoteResult(out io.Writer, result agentNoteResult) {
	for _, name := range result.Updated {
		terminal.Printf(out, "📝", "Added %s to %s\n", Success("CodeGraph agent note"), Path(name))
	}
	for _, name := range result.Skipped {
		terminal.Printf(out, "⏭️", "%s already has %s\n", Path(name), Success("CodeGraph agent note"))
	}
	for _, warning := range result.Warnings {
		terminal.Printf(out, "⚠️", "%s: %s\n", Warning("Could not update agent instruction file"), warning)
	}
	if result.ManualCopyBlock != "" {
		terminal.Printf(out, "📋", "%s\n", Success("Manual-copy block"))
		io.WriteString(out, result.ManualCopyBlock)
	}
}

func registerProject(ctx context.Context, cwd string) error {
	regPath, err := registry.DefaultRegistryPath()
	if err != nil {
		return err
	}

	return registry.Update(ctx, regPath, func(reg *registry.Registry) error {
		reg.Add(cwd, filepath.Base(cwd))
		return nil
	})
}

// updateGitignore adds .codegraph/ if absent and reports whether it was added.
func updateGitignore(projectRoot string) (bool, error) {
	gitignorePath := filepath.Join(projectRoot, ".gitignore")
	entry := ".codegraph/"

	// Check if .gitignore exists and already has entry
	if data, err := os.ReadFile(gitignorePath); err == nil {
		scanner := bufio.NewScanner(strings.NewReader(string(data)))
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) == entry {
				return false, nil // Already present
			}
		}
	}

	// Append entry
	f, err := os.OpenFile(gitignorePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return false, err
	}
	defer f.Close()

	// Add newline if file doesn't end with one
	if info, _ := f.Stat(); info.Size() > 0 {
		f.WriteString("\n")
	}
	_, err = f.WriteString(entry + "\n")
	return err == nil, err
}
