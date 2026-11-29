package main

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/samkirsch10/command-control/internal/config"
)

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect configuration",
	}

	show := &cobra.Command{
		Use:   "show",
		Short: "Print the effective server configuration and where each value came from",
		Long: "Print the effective server/standalone configuration, with secrets redacted.\n" +
			"Use `config show worker` for the worker configuration.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadConfig(cmd, config.DefaultServer())
			if err != nil {
				return err
			}
			return printEntries(cmd, res.File, res.Entries())
		},
	}
	withConfigFlags(show, config.DefaultServer())

	showWorker := &cobra.Command{
		Use:   "worker",
		Short: "Print the effective worker configuration and where each value came from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadConfig(cmd, config.DefaultWorker())
			if err != nil {
				return err
			}
			return printEntries(cmd, res.File, res.Entries())
		},
	}
	withConfigFlags(showWorker, config.DefaultWorker())

	show.AddCommand(showWorker)
	cmd.AddCommand(show)
	return cmd
}

func printEntries(cmd *cobra.Command, file string, entries []config.Entry) error {
	if file == "" {
		file = "(none)"
	}
	printf(cmd, "# config file: %s\n", file)
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tVALUE\tSOURCE")
	for _, e := range entries {
		v := e.Value
		if v == "" {
			v = `""`
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", e.Path, v, e.Source)
	}
	return tw.Flush()
}
