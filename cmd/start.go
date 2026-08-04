package cmd

import (
	"fmt"

	"github.com/ailelix/AgenTavern/internal/conf"
	"github.com/ailelix/AgenTavern/internal/log"
	"github.com/spf13/cobra"
)

var confPath string

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the web server",
	Long:  "Start the AgenTavern web server, specify config file path using -c",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := conf.LoadConfig(confPath)
		if err != nil {
			return err
		}

		if err := log.SetLogLevel(cfg.Log.Level); err != nil {
			return fmt.Errorf("configure logging: %v", err)
		}

		return nil
	},
}

func init() {
	startCmd.Flags().StringVarP(&confPath, "config", "c", "config.toml", "config file path")
	rootCmd.AddCommand(startCmd)
}
