package cli

var (
	Version = "dev"
)

func init() {
	rootCmd.Version = Version
	rootCmd.SetVersionTemplate(`{{if not (.Flags.GetBool "json")}}🏷️ {{end}}codegraph version {{.Version}}` + "\n")
}
