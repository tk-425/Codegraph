package cli

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tk-425/Codegraph/internal/terminal"
)

var (
	calleesDepthFlag int
	calleesLangFlag  string
)

var calleesCmd = &cobra.Command{
	Use:   "callees <symbol>",
	Short: "Find all functions called by a given symbol",
	Long: `Find direct callees of the specified symbol in the stored call graph.
Only one hop is supported; --depth must be 1.

Examples:
  codegraph callees main
  codegraph callees handleRequest --depth=1
  codegraph callees process --lang=go`,
	Args: cobra.ExactArgs(1),
	RunE: runCallees,
}

func init() {
	calleesCmd.Flags().IntVar(&calleesDepthFlag, "depth", 1, "Call-chain depth (only 1 is supported)")
	calleesCmd.Flags().StringVar(&calleesLangFlag, "lang", "", "Filter by language(s), comma-separated")
	supportJSON(calleesCmd)
	rootCmd.AddCommand(calleesCmd)
}

type calleeRecord struct {
	ID       string   `json:"id"`
	Source   string   `json:"source"`
	Origin   string   `json:"origin"`
	Evidence []string `json:"evidence"`
	Column   int      `json:"column"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
}

func runCallees(cmd *cobra.Command, args []string) error {
	if calleesDepthFlag != 1 {
		return withCode("not_implemented", fmt.Errorf("--depth=%d is not supported; only --depth=1 (direct callees) is implemented", calleesDepthFlag))
	}
	symbol := args[0]
	if jsonOutputFlag {
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		return runCalleesJSON(cmd, symbol)
	}

	cwd, _, dbManager, _, err := openProject(commandContext(cmd))
	if err != nil {
		return err
	}
	defer dbManager.Close()
	if err := printQueryMetadata(cmd, dbManager); err != nil {
		return err
	}

	// Parse languages filter
	var languages []string
	if calleesLangFlag != "" {
		languages = strings.Split(calleesLangFlag, ",")
	}

	// Find callees
	callees, err := dbManager.GetCallees(symbol, languages)
	if err != nil {
		return fmt.Errorf("failed to find callees: %w", err)
	}

	out := cmd.OutOrStdout()
	if len(callees) == 0 {
		terminal.Printf(out, "📤", "No callees found for: %s\n", Warning(symbol))
		return nil
	}

	terminal.Printf(out, "📤", "Callees of %s (%s found):\n\n", Symbol(symbol), Info(len(callees)))
	for _, c := range callees {
		relPath, _ := filepath.Rel(cwd, c.CallFile)
		terminal.Printf(out, "📤", "%s [%s] (%s; %s)\n", Symbol(c.Name), Keyword(c.Kind), c.Source, c.Evidence)
		terminal.Printf(out, "📍", "%s\n", Path(fmt.Sprintf("%s:%d", relPath, c.CallLine)))

		// Show the actual source line
		if line := getSourceLine(c.CallFile, c.CallLine); line != "" {
			terminal.Printf(out, "📝", "%s\n", Dim(line))
		}
		fmt.Fprintln(out)
	}

	return nil
}

func runCalleesJSON(cmd *cobra.Command, symbol string) error {
	out := cmd.OutOrStdout()
	emitErr := func(code string, err error) error {
		_ = EmitJSON(out, "callees", &symbol, []calleeRecord{}, []EnvelopeError{{Code: code, Message: err.Error()}})
		return err
	}

	cwd, _, dbManager, code, err := openProject(commandContext(cmd))
	if err != nil {
		return emitErr(code, err)
	}
	defer dbManager.Close()

	var languages []string
	if calleesLangFlag != "" {
		languages = strings.Split(calleesLangFlag, ",")
	}

	callees, err := dbManager.GetCallees(symbol, languages)
	if err != nil {
		return emitErr("callees_lookup_failed", fmt.Errorf("failed to find callees: %w", err))
	}

	records := make([]calleeRecord, 0, len(callees))
	for _, c := range callees {
		relPath, rerr := filepath.Rel(cwd, c.CallFile)
		if rerr != nil {
			relPath = c.CallFile
		}
		records = append(records, calleeRecord{
			ID: c.ID, Source: c.Source, Origin: "stored", Evidence: evidenceKinds(c.Evidence), Column: c.CallColumn,
			Name: c.Name,
			Kind: c.Kind,
			File: relPath,
			Line: c.CallLine,
		})
	}

	metadata, err := queryMetadata(dbManager)
	if err != nil {
		return emitErr("callees_lookup_failed", err)
	}
	return EmitJSON(out, "callees", &symbol, records, nil, metadata)
}
