package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
	"github.com/tk-425/Codegraph/internal/db"
	"github.com/tk-425/Codegraph/internal/terminal"
)

var statsCompact bool

type statsLangRecord struct {
	Language string  `json:"language"`
	Count    int     `json:"count"`
	Percent  float64 `json:"percent"`
}

type statsRecord struct {
	TotalSymbols  int               `json:"total_symbols"`
	Functions     int               `json:"functions"`
	Methods       int               `json:"methods"`
	Classes       int               `json:"classes"`
	Interfaces    int               `json:"interfaces"`
	Structs       int               `json:"structs"`
	Types         int               `json:"types"`
	Enums         int               `json:"enums"`
	Variables     int               `json:"variables"`
	Constants     int               `json:"constants"`
	Modules       int               `json:"modules"`
	CallEdges     int               `json:"call_edges"`
	Languages     []statsLangRecord `json:"languages"`
	LastBuildTime *time.Time        `json:"last_build_time"`
	FilesIndexed  int               `json:"files_indexed"`
	DatabasePath  string            `json:"database_path"`
	DatabaseSize  int64             `json:"database_size"`
}

var statsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show codegraph statistics for current project",
	Long: `Display comprehensive statistics about the indexed codebase.

Shows symbol counts by kind, call graph edges, language breakdown,
last build time, and database information.`,
	RunE: runStats,
}

func init() {
	supportJSON(statsCmd)
	rootCmd.AddCommand(statsCmd)
	statsCmd.Flags().BoolVar(&statsCompact, "compact", false, "Compact output format")
}

func runStats(cmd *cobra.Command, args []string) error {
	if jsonOutputFlag {
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		return runStatsJSON(cmd)
	}

	cwd, _, dbManager, _, err := openProject(commandContext(cmd))
	if err != nil {
		return err
	}
	defer dbManager.Close()

	// Get detailed stats
	stats, err := dbManager.GetDetailedStats()
	if err != nil {
		return fmt.Errorf("failed to get stats: %w", err)
	}

	// Output based on flags
	if statsCompact {
		return outputStatsCompact(stats)
	}

	// Default formatted output
	printStats(cmd.OutOrStdout(), stats, cwd)
	if err := printQueryMetadata(cmd, dbManager); err != nil {
		return err
	}
	return nil
}

func runStatsJSON(cmd *cobra.Command) error {
	out := cmd.OutOrStdout()
	emitErr := func(code string, err error) error {
		_ = EmitJSON(out, "stats", nil, []statsRecord{}, []EnvelopeError{{Code: code, Message: err.Error()}})
		return err
	}

	_, _, dbManager, code, err := openProject(commandContext(cmd))
	if err != nil {
		return emitErr(code, err)
	}
	defer dbManager.Close()

	stats, err := dbManager.GetDetailedStats()
	if err != nil {
		return emitErr("stats_failed", fmt.Errorf("failed to get stats: %w", err))
	}

	langs := make([]statsLangRecord, 0, len(stats.Languages))
	for _, l := range stats.Languages {
		langs = append(langs, statsLangRecord{Language: l.Language, Count: l.Count, Percent: l.Percent})
	}

	rec := statsRecord{
		TotalSymbols:  stats.TotalSymbols,
		Functions:     stats.Functions,
		Methods:       stats.Methods,
		Classes:       stats.Classes,
		Interfaces:    stats.Interfaces,
		Structs:       stats.Structs,
		Types:         stats.Types,
		Enums:         stats.Enums,
		Variables:     stats.Variables,
		Constants:     stats.Constants,
		Modules:       stats.Modules,
		CallEdges:     stats.CallEdges,
		Languages:     langs,
		LastBuildTime: stats.LastBuildTime,
		FilesIndexed:  stats.FilesIndexed,
		DatabasePath:  stats.DatabasePath,
		DatabaseSize:  stats.DatabaseSize,
	}

	metadata, err := queryMetadata(dbManager)
	if err != nil {
		return emitErr("stats_failed", err)
	}
	return EmitJSON(out, "stats", nil, []statsRecord{rec}, nil, metadata)
}

func printStats(out io.Writer, stats *db.DetailedStats, projectPath string) {
	terminal.Printf(out, "📁", "CodeGraph Status for: %s\n\n", Path(projectPath))

	terminal.Printf(out, "📊", "%s\n", Bold("Index Statistics"))
	terminal.Printf(out, "📊", "Symbols:      %s\n", Info(formatNumber(stats.TotalSymbols)))
	terminal.Printf(out, "📊", "Functions:    %s\n", Info(formatNumber(stats.Functions)))
	terminal.Printf(out, "📊", "Methods:      %s\n", Info(formatNumber(stats.Methods)))
	terminal.Printf(out, "📊", "Classes:      %s\n", Info(formatNumber(stats.Classes)))
	terminal.Printf(out, "📊", "Interfaces:   %s\n", Info(formatNumber(stats.Interfaces)))
	terminal.Printf(out, "📊", "Structs:      %s\n", Info(formatNumber(stats.Structs)))
	terminal.Printf(out, "📊", "Types:        %s\n", Info(formatNumber(stats.Types)))
	terminal.Printf(out, "📊", "Variables:    %s\n", Info(formatNumber(stats.Variables)))
	terminal.Printf(out, "📊", "Constants:    %s\n", Info(formatNumber(stats.Constants)))
	terminal.Printf(out, "📊", "Call edges:   %s\n", Info(formatNumber(stats.CallEdges)))
	fmt.Fprintln(out)

	if len(stats.Languages) > 0 {
		terminal.Printf(out, "🗂️", "%s\n", Bold("Languages"))
		for _, lang := range stats.Languages {
			terminal.Printf(out, "🗂️", "%-12s %s symbols (%s)\n",
				Keyword(lang.Language)+":",
				Info(formatNumber(lang.Count)),
				Info(fmt.Sprintf("%.1f%%", lang.Percent)))
		}
		fmt.Fprintln(out)
	}

	terminal.Printf(out, "📅", "%s\n", Bold("Last Build"))
	if stats.LastBuildTime != nil {
		terminal.Printf(out, "📅", "Time:    %s\n", Info(formatTime(stats.LastBuildTime)))
		terminal.Printf(out, "📅", "Files:   %s tracked\n", Info(formatNumber(stats.FilesIndexed)))
	} else {
		terminal.Printf(out, "📅", "%s\n", Dim("No build data available"))
	}
	fmt.Fprintln(out)

	terminal.Printf(out, "💾", "%s\n", Bold("Database"))
	terminal.Printf(out, "💾", "Path:    %s\n", Path(stats.DatabasePath))
	terminal.Printf(out, "💾", "Size:    %s\n", Info(formatBytes(stats.DatabaseSize)))
}

func outputStatsCompact(stats *db.DetailedStats) error {
	fmt.Printf("symbols:%d functions:%d methods:%d classes:%d edges:%d\n",
		stats.TotalSymbols, stats.Functions, stats.Methods,
		stats.Classes, stats.CallEdges)
	return nil
}

func formatNumber(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	if n < 1000000 {
		return fmt.Sprintf("%d,%03d", n/1000, n%1000)
	}
	return fmt.Sprintf("%d,%03d,%03d", n/1000000, (n/1000)%1000, n%1000)
}

func formatTime(t *time.Time) string {
	if t == nil {
		return "Never"
	}
	return t.Format("2006-01-02 15:04:05")
}

func formatBytes(bytes int64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(bytes)/1024)
	}
	if bytes < 1024*1024*1024 {
		return fmt.Sprintf("%.1f MB", float64(bytes)/(1024*1024))
	}
	return fmt.Sprintf("%.1f GB", float64(bytes)/(1024*1024*1024))
}
