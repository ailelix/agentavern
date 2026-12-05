// Package cmd defines the CLI.
package cmd

import (
	"github.com/spf13/cobra"

	"github.com/ailelix/AgenTavern/internal/version"
)

var configPath string

var rootCmd = &cobra.Command{
	Use:           "agentavern",
	Short:         "AgenTavern — an agentic, SillyTavern-compatible roleplay frontend",
	Version:       version.Version,
	SilenceUsage:  true,
	SilenceErrors: false,
}

func init() {
	rootCmd.PersistentFlags().StringVarP(&configPath, "config", "c", "config.toml", "path to config file (missing file = defaults)")
}

func Execute() error { return rootCmd.Execute() }
