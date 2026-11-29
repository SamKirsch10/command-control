package main

import (
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/opener"
)

func newMigrateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Apply pending database migrations",
		Long: "Apply pending database migrations. Servers do this on startup unless\n" +
			"database.auto_migrate is false.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()
			applied, err := st.Migrate(cmd.Context())
			if err != nil {
				return err
			}
			if len(applied) == 0 {
				printf(cmd, "Database is up to date.\n")
				return nil
			}
			for _, m := range applied {
				printf(cmd, "Applied %05d %s\n", m.Version, m.Name)
			}
			return nil
		},
	}
	withConfigFlags(cmd, config.DefaultServer())

	status := &cobra.Command{
		Use:   "status",
		Short: "Show which migrations are applied",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()
			migrations, err := st.MigrationStatus(cmd.Context())
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "VERSION\tNAME\tSTATE\tAPPLIED AT")
			for _, m := range migrations {
				applied := "-"
				if !m.AppliedAt.IsZero() {
					applied = m.AppliedAt.UTC().Format(time.RFC3339)
				}
				fmt.Fprintf(tw, "%05d\t%s\t%s\t%s\n", m.Version, m.Name, m.State, applied)
			}
			return tw.Flush()
		},
	}
	withConfigFlags(status, config.DefaultServer())
	cmd.AddCommand(status)
	return cmd
}

func openStore(cmd *cobra.Command) (store.Store, error) {
	res, err := loadConfig(cmd, config.DefaultServer())
	if err != nil {
		return nil, err
	}
	return opener.Open(cmd.Context(), res.Config.DatabaseDSN(), nil)
}
