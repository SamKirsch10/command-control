package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/pki"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workergw"
)

// newWorkerTokenCmd manages join tokens for enrolling workers (D-040). Like
// the admin commands it opens the server's database directly.
func newWorkerTokenCmd() *cobra.Command {
	tok := &cobra.Command{Use: "token", Short: "Manage join tokens for enrolling workers (direct database access)"}
	tok.AddCommand(newWorkerTokenCreateCmd(), newWorkerTokenListCmd(), newWorkerTokenRevokeCmd())
	return tok
}

func newWorkerTokenCreateCmd() *cobra.Command {
	var uses int
	var ttl time.Duration
	var labels map[string]string
	var description string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a join token and print it",
		Long: "Create a join token and print it (it is shown only once). Give it to a worker as\n" +
			"join_token_file or COMMAND_CONTROL_JOIN_TOKEN; it enrolls on first start.\n\n" +
			"The token carries the server's CA fingerprint, so the worker verifies the server\n" +
			"when it enrolls. Labels set here are pinned on every worker that uses the token.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadConfig(cmd, config.DefaultServer())
			if err != nil {
				return err
			}
			st, err := openMigratedStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()
			c := res.Config.Secrets
			ring, err := secrets.LoadKeyring(secrets.Source{
				Key: c.MasterKey, KeyFile: c.MasterKeyFile, PreviousKeyFiles: c.PreviousMasterKeyFiles,
				DataDir: res.Config.DataDir, Dialect: st.Dialect(),
			}, nil)
			if err != nil {
				return err
			}
			if err := secrets.VerifyCanary(cmd.Context(), st, ring); err != nil {
				return err
			}
			ca, err := pki.LoadOrCreate(cmd.Context(), st, ring, res.Config.GRPC.CA.CertFile, res.Config.GRPC.CA.KeyFile)
			if err != nil {
				return err
			}
			token, t, err := workergw.CreateJoinToken(cmd.Context(), st, ca, workergw.JoinTokenInput{
				Description: description, MaxUses: uses, TTL: ttl, Labels: labels, CreatedByName: "command-control worker token create",
			})
			if err != nil {
				return err
			}
			printf(cmd, "%s\n", token)
			cmd.PrintErrf("join token %s: %s, expires %s\n", shortID(t.ID), usesText(t), t.ExpiresAt.Local().Format(time.DateTime))
			return nil
		},
	}
	cmd.Flags().IntVar(&uses, "uses", 1, "how many workers may enroll with it (0: unlimited)")
	cmd.Flags().DurationVar(&ttl, "ttl", workergw.DefaultJoinTokenTTL, "how long it is valid")
	cmd.Flags().StringToStringVar(&labels, "labels", nil, "labels pinned on enrolled workers, as k=v,k2=v2")
	cmd.Flags().StringVar(&description, "description", "", "what the token is for")
	withConfigFlags(cmd, config.DefaultServer())
	return cmd
}

func newWorkerTokenListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List join tokens",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := loadConfig(cmd, config.DefaultServer()); err != nil {
				return err
			}
			st, err := openMigratedStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()
			toks, err := st.ListJoinTokens(cmd.Context())
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSTATE\tUSES\tEXPIRES\tLABELS\tDESCRIPTION")
			for _, t := range toks {
				state := "active"
				switch {
				case t.RevokedAt != nil:
					state = "revoked"
				case !t.Usable(time.Now()) && time.Now().After(t.ExpiresAt):
					state = "expired"
				case !t.Usable(time.Now()):
					state = "used up"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, state, usesText(t), t.ExpiresAt.Local().Format(time.DateTime), labelText(t.Labels), t.Description)
			}
			return w.Flush()
		},
	}
	withConfigFlags(cmd, config.DefaultServer())
	return cmd
}

func newWorkerTokenRevokeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "revoke <id>",
		Short: "Revoke a join token (enrolled workers stay enrolled)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := loadConfig(cmd, config.DefaultServer()); err != nil {
				return err
			}
			st, err := openMigratedStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()
			ok, err := st.RevokeJoinToken(cmd.Context(), args[0], store.Now())
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("no active join token %s", args[0])
			}
			printf(cmd, "revoked join token %s\n", args[0])
			return nil
		},
	}
	withConfigFlags(cmd, config.DefaultServer())
	return cmd
}

func usesText(t store.JoinToken) string {
	if t.MaxUses == 0 {
		return fmt.Sprintf("%d used, unlimited", t.Uses)
	}
	return fmt.Sprintf("%d of %d used", t.Uses, t.MaxUses)
}

func labelText(m map[string]string) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, ",")
}

func shortID(id string) string {
	if len(id) > 10 {
		return id[len(id)-10:]
	}
	return id
}
