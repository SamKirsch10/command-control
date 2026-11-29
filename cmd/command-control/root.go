package main

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/spf13/cobra"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/obs"
)

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "command-control",
		Short: "Run commands, scripts and Ansible across your servers",
		Long: "command-control is an automation and job runner: run ad-hoc and scheduled\n" +
			"commands, scripts and Ansible playbooks over SSH, and follow their output live.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(
		newServerCmd(),
		newStandaloneCmd(),
		newWorkerCmd(),
		newMigrateCmd(),
		newAdminCmd(),
		newConfigCmd(),
		newVersionCmd(),
	)
	return root
}

// withConfigFlags adds --config plus one flag per field of T to cmd.
func withConfigFlags[T any](cmd *cobra.Command, defaults T) {
	cmd.Flags().String("config", "", "config file (env "+config.EnvConfigPath+"; default ./command-control.yaml, then /etc/command-control/config.yaml)")
	config.BindFlags(cmd.Flags(), defaults)
}

// loadConfig loads T for cmd from defaults, file, env and the flags bound by withConfigFlags.
func loadConfig[T any](cmd *cobra.Command, defaults T) (*config.Result[T], error) {
	path, err := cmd.Flags().GetString("config")
	if err != nil {
		return nil, err
	}
	return config.Load(defaults, config.Options{ConfigPath: path, Flags: cmd.Flags()})
}

// setupLogger builds the process logger and logs which config file was used.
func setupLogger[T any](res *config.Result[T], cfg config.Log, mode string) (*slog.Logger, error) {
	logger, err := obs.NewLogger(cfg, os.Stderr)
	if err != nil {
		return nil, err
	}
	logger = logger.With("mode", mode)
	if res.File != "" {
		logger.Info("loaded config file", "path", res.File)
	}
	return logger, nil
}

func printf(cmd *cobra.Command, format string, args ...any) {
	fmt.Fprintf(cmd.OutOrStdout(), format, args...)
}
