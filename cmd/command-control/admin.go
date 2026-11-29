package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

// newAdminCmd groups offline administration commands. They open the
// database directly, so whoever can run them already has full control; they
// exist for headless setup and for recovering from a lockout.
func newAdminCmd() *cobra.Command {
	admin := &cobra.Command{
		Use:   "admin",
		Short: "Offline administration with direct database access",
	}
	user := &cobra.Command{Use: "user", Short: "Manage local users"}
	user.AddCommand(newAdminUserCreateCmd(), newAdminUserSetPasswordCmd(), newAdminUserListCmd())
	admin.AddCommand(user)
	return admin
}

func newAdminUserCreateCmd() *cobra.Command {
	var isAdmin, passwordStdin bool
	var displayName string
	cmd := &cobra.Command{
		Use:   "create <username>",
		Short: "Create a user",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openMigratedStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()
			password, err := readPassword(cmd, passwordStdin)
			if err != nil {
				return err
			}
			u, err := service.CreateUserUnchecked(cmd.Context(), st, service.CreateUserInput{
				Username: args[0], DisplayName: displayName, Password: password, IsAdmin: isAdmin,
			})
			if err != nil {
				return err
			}
			kind := "user"
			if u.IsAdmin {
				kind = "admin user"
			}
			printf(cmd, "Created %s %s.\n", kind, u.Username)
			return nil
		},
	}
	cmd.Flags().BoolVar(&isAdmin, "admin", false, "make the user a global admin")
	cmd.Flags().StringVar(&displayName, "display-name", "", "display name")
	cmd.Flags().BoolVar(&passwordStdin, "password-stdin", false, "read the password from the first line of stdin")
	withConfigFlags(cmd, config.DefaultServer())
	return cmd
}

func newAdminUserSetPasswordCmd() *cobra.Command {
	var passwordStdin bool
	cmd := &cobra.Command{
		Use:   "set-password <username>",
		Short: "Set a user's password and sign them out everywhere",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openMigratedStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()
			u, err := st.GetUserByUsername(cmd.Context(), auth.NormalizeUsername(args[0]))
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("no user named %s", args[0])
			}
			if err != nil {
				return err
			}
			password, err := readPassword(cmd, passwordStdin)
			if err != nil {
				return err
			}
			if _, err := service.SetPasswordUnchecked(cmd.Context(), st, u.ID, password); err != nil {
				return err
			}
			printf(cmd, "Password set for %s; their sessions were revoked.\n", u.Username)
			return nil
		},
	}
	cmd.Flags().BoolVar(&passwordStdin, "password-stdin", false, "read the password from the first line of stdin")
	withConfigFlags(cmd, config.DefaultServer())
	return cmd
}

func newAdminUserListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List users",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := openMigratedStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "USERNAME\tDISPLAY NAME\tADMIN\tDISABLED\tLAST LOGIN")
			for page := (store.Page{Limit: store.MaxPageSize}); ; {
				users, err := st.ListUsers(cmd.Context(), page)
				if err != nil {
					return err
				}
				for _, u := range users {
					last := "-"
					if u.LastLoginAt != nil {
						last = u.LastLoginAt.Format(time.RFC3339)
					}
					fmt.Fprintf(tw, "%s\t%s\t%v\t%v\t%s\n", u.Username, u.DisplayName, u.IsAdmin, u.Disabled, last)
				}
				if len(users) < page.Limit {
					break
				}
				page.After = users[len(users)-1].ID
			}
			return tw.Flush()
		},
	}
	withConfigFlags(cmd, config.DefaultServer())
	return cmd
}

// openMigratedStore opens the configured database and refuses to touch one
// whose schema is behind this binary.
func openMigratedStore(cmd *cobra.Command) (store.Store, error) {
	st, err := openStore(cmd)
	if err != nil {
		return nil, err
	}
	pending, err := st.HasPendingMigrations(cmd.Context())
	if err == nil && pending {
		err = errors.New("database has pending migrations: run `command-control migrate` first")
	}
	if err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

// readPassword reads a password from stdin (--password-stdin) or prompts
// twice on a terminal without echo.
func readPassword(cmd *cobra.Command, fromStdin bool) (string, error) {
	if fromStdin {
		line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("stdin is not a terminal: pass --password-stdin and pipe the password in")
	}
	prompt := func(label string) (string, error) {
		fmt.Fprint(cmd.ErrOrStderr(), label)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(cmd.ErrOrStderr())
		return string(b), err
	}
	pw, err := prompt("Password: ")
	if err != nil {
		return "", err
	}
	again, err := prompt("Repeat password: ")
	if err != nil {
		return "", err
	}
	if pw != again {
		return "", errors.New("passwords do not match")
	}
	return pw, nil
}
