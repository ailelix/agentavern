package cmd

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/ailelix/AgenTavern/internal/app"
	"github.com/ailelix/AgenTavern/internal/conf"
)

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the AgenTavern server",
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := conf.Load(configPath)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return app.Run(ctx, cfg)
	},
}

func init() { rootCmd.AddCommand(startCmd) }
