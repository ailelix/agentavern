package cmd

import (
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:           "agentavern",
	Short:         "An AI roleplay agent inspired by SillyTavern",
	Long:          `An AI roleplay agent inspired by SillyTavern, start with "agentavern start"`,
	SilenceErrors: true,
	SilenceUsage:  true,
}

func Execute() error {
	return rootCmd.Execute()
}
