package cli

import (
	"bytes"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tk-425/Codegraph/internal/terminal"
)

const logo = `▄▖   ▌          ▌
▌ ▛▌▛▌█▌▛▌▛▘▀▌▛▌▛▌
▙▖▙▌▙▌▙▖▙▌▌ █▌▙▌▌▌
        ▄▌    ▌`

func printBanner(cmd *cobra.Command) {
	io.WriteString(cmd.OutOrStdout(), logo+"   v."+Version+"\n\n")
}

func shouldBannerOnRun(cmd *cobra.Command) bool {
	parent := cmd.Parent()
	if parent == nil || parent.Name() == "completion" {
		return false
	}
	switch cmd.Name() {
	case "help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return false
	case "stats":
		return !statsCompact
	default:
		return true
	}
}

func alignedUsage(defaultUsage func(*cobra.Command) error) func(*cobra.Command) error {
	return func(cmd *cobra.Command) error {
		out := cmd.OutOrStderr()
		var usage bytes.Buffer
		cmd.SetOut(&usage)
		err := defaultUsage(cmd)
		cmd.SetOut(out)
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, terminal.Lines("ℹ️", usage.String()))
		return err
	}
}

func printHelp(cmd *cobra.Command) {
	if cmd.Parent() != nil && !cmd.Hidden {
		printBanner(cmd)
	}
	out := cmd.OutOrStdout()
	description := cmd.Long
	if description == "" {
		description = cmd.Short
	}
	if description = strings.TrimRight(description, " \t\r\n"); description != "" {
		terminal.Printf(out, "ℹ️", "%s\n\n", description)
	}
	if cmd.Runnable() || cmd.HasSubCommands() {
		io.WriteString(out, cmd.UsageString())
	}
}

// humanStderr formats diagnostic writes, including Cobra's multiline errors.
// Language server passthrough writes directly to os.Stderr, not here.
type humanStderr struct{ io.Writer }

func (w humanStderr) Write(p []byte) (int, error) {
	if _, err := io.WriteString(w.Writer, terminal.Lines("⚠️", string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
