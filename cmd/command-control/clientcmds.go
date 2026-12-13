package main

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/samkirsch10/command-control/pkg/client"
)

// clientCmd is a client command with connection and output flags.
func clientCmd(use, short string, args cobra.PositionalArgs, run func(cmd *cobra.Command, s *session, args []string) error) *cobra.Command {
	var f clientFlags
	cmd := &cobra.Command{
		Use: use, Short: short, Args: args,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := f.connect()
			if err != nil {
				return err
			}
			return run(cmd, s, args)
		},
	}
	f.bind(cmd, true)
	return cmd
}

func joinOr(vals []string, empty string) string {
	if len(vals) == 0 {
		return empty
	}
	return strings.Join(vals, ",")
}

// --- projects

func newProjectCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "project", Short: "List projects and choose the default one"}
	list := clientCmd("list", "List the projects you can see", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		var items []client.Project
		var cursor *string
		for {
			r, err := s.api.ListProjectsWithResponse(cmd.Context(), &client.ListProjectsParams{Cursor: cursor})
			if err := check(r, bodyOf(r), err); err != nil {
				return err
			}
			items = append(items, r.JSON200.Items...)
			if r.JSON200.NextCursor == nil || *r.JSON200.NextCursor == "" {
				break
			}
			cursor = r.JSON200.NextCursor
		}
		return s.render(cmd.OutOrStdout(), items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "NAME\tDESCRIPTION")
			for _, p := range items {
				mark := ""
				if p.Name == s.project {
					mark = " *"
				}
				fmt.Fprintf(tw, "%s%s\t%s\n", p.Name, mark, p.Description)
			}
		})
	})
	use := clientCmd("use <project>", "Set the default project for client commands", cobra.ExactArgs(1), func(cmd *cobra.Command, s *session, args []string) error {
		r, err := s.api.GetProjectWithResponse(cmd.Context(), args[0])
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		c, path, err := readCLIConfig()
		if err != nil {
			return err
		}
		c.Project = args[0]
		if err := writeCLIConfig(path, c); err != nil {
			return err
		}
		printf(cmd, "Default project: %s\n", args[0])
		return nil
	})
	cmd.AddCommand(list, use)
	return cmd
}

// --- jobs

func newJobCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "job", Short: "List, show and run jobs"}
	list := clientCmd("list", "List a project's jobs", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.ListJobsWithResponse(cmd.Context(), p)
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.render(cmd.OutOrStdout(), r.JSON200.Items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "NAME\tTARGETS\tSTEPS\tOPTIONS\tSOURCE\tDESCRIPTION")
			for _, j := range r.JSON200.Items {
				var opts []string
				for _, o := range deref(j.Spec.Options) {
					opts = append(opts, o.Name)
				}
				target := j.Spec.Targets.Inventory
				if f := deref(j.Spec.Targets.Filter); f != "" {
					target += " " + f
				}
				src := "local"
				if j.Origin != nil {
					src = j.Origin.Repository
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\n", j.Name, target, len(j.Spec.Steps), joinOr(opts, "-"), src, j.Description)
			}
		})
	})
	get := clientCmd("get <job>", "Show a job", cobra.ExactArgs(1), func(cmd *cobra.Command, s *session, args []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.GetJobWithResponse(cmd.Context(), p, args[0])
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		j := r.JSON200
		return s.render(cmd.OutOrStdout(), j, func(tw *tabwriter.Writer) {
			fmt.Fprintf(tw, "Name:\t%s\n", j.Name)
			if j.Description != "" {
				fmt.Fprintf(tw, "Description:\t%s\n", j.Description)
			}
			fmt.Fprintf(tw, "Version:\t%d\n", j.Version)
			fmt.Fprintf(tw, "Targets:\t%s %s\n", j.Spec.Targets.Inventory, deref(j.Spec.Targets.Filter))
			for _, o := range deref(j.Spec.Options) {
				req := ""
				if deref(o.Required) {
					req = " (required)"
				}
				fmt.Fprintf(tw, "Option:\t%s %s%s %s\n", o.Name, firstSet(string(deref(o.Type)), "string"), req, deref(o.Description))
			}
			for i, st := range j.Spec.Steps {
				what := deref(st.Command)
				switch {
				case st.Script != nil:
					what = "script " + firstSet(deref(st.Script.Path), "(inline)")
				case st.Ansible != nil:
					what = "ansible " + st.Ansible.Playbook
				case st.Job != nil:
					what = "run job " + st.Job.Name
				case st.Sync != nil:
					what = "sync " + firstSet(deref(st.Sync.Repository), "the job's repository")
				case st.Refresh != nil:
					what = "refresh inventory " + st.Refresh.Inventory
				}
				fmt.Fprintf(tw, "Step %d:\t%s\t%s\n", i+1, firstSet(deref(st.Name), deref(st.Id)), what)
			}
			if j.Origin != nil {
				fmt.Fprintf(tw, "Defined in:\t%s %s @ %.10s\n", j.Origin.Repository, j.Origin.Path, j.Origin.Commit)
			}
		})
	})
	cmd.AddCommand(list, get, newJobRunCmd())
	return cmd
}

func newJobRunCmd() *cobra.Command {
	var opts []string
	var follow bool
	cmd := clientCmd("run <job>", "Run a job", cobra.ExactArgs(1), func(cmd *cobra.Command, s *session, args []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		values := client.StringMap{}
		for _, o := range opts {
			k, v, ok := strings.Cut(o, "=")
			if !ok || k == "" {
				return fmt.Errorf("--opt %q: want name=value", o)
			}
			if prev, ok := values[k]; ok {
				v = prev + "," + v // several values for a multi-valued option
			}
			values[k] = v
		}
		r, err := s.api.RunJobWithResponse(cmd.Context(), p, args[0], client.RunJobJSONRequestBody{Options: &values})
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.started(cmd, p, *r.JSON201, follow)
	})
	cmd.Flags().StringArrayVar(&opts, "opt", nil, "option value as name=value (repeat; repeat a name for several values)")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "stream the output until it finishes; exit non-zero unless it succeeds")
	return cmd
}

// started reports a queued execution, and follows it if asked.
func (s *session) started(cmd *cobra.Command, project string, ex client.Execution, follow bool) error {
	execURL := s.webURL("/projects/" + url.PathEscape(project) + "/executions/" + url.PathEscape(ex.Id))
	structured := s.output == "json" || s.output == "yaml"
	if !follow {
		if structured {
			return s.render(cmd.OutOrStdout(), ex, nil)
		}
		printf(cmd, "Queued execution %s\n%s\n", ex.Id, execURL)
		return nil
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Execution %s (%s)\n", ex.Id, execURL)
	followErr := s.followToEnd(cmd, project, ex.Id)
	if !structured {
		return followErr
	}
	var ee *exitError
	if followErr != nil && (!errors.As(followErr, &ee) || ee.code != exitNotSucceeded) {
		return followErr
	}
	r, err := s.api.GetExecutionWithResponse(cmd.Context(), project, ex.Id)
	if checkErr := check(r, bodyOf(r), err); checkErr != nil {
		if followErr != nil {
			return followErr
		}
		return checkErr
	}
	if err := s.render(cmd.OutOrStdout(), r.JSON200, nil); err != nil {
		return err
	}
	return followErr
}

// --- executions

func newExecCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "exec", Short: "List executions, show their output, cancel them"}
	var job, status string
	var limit int
	list := clientCmd("list", "List recent executions, newest first", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		params := &client.ListExecutionsParams{Limit: &limit}
		if job != "" {
			params.Job = &job
		}
		if status != "" {
			st := client.ExecutionStatus(status)
			params.Status = &st
		}
		r, err := s.api.ListExecutionsWithResponse(cmd.Context(), p, params)
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.render(cmd.OutOrStdout(), r.JSON200.Items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "ID\tJOB\tSTATUS\tTRIGGER\tBY\tQUEUED")
			for _, e := range r.JSON200.Items {
				by := firstSet(deref(e.TriggerName), e.TriggeredBy, "-")
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", e.Id, firstSet(deref(e.Job), string(e.Kind)), e.Status, e.Trigger, by, ago(&e.QueuedAt))
			}
		})
	})
	list.Flags().StringVar(&job, "job", "", "only this job's executions")
	list.Flags().StringVar(&status, "status", "", "only executions with this status")
	list.Flags().IntVar(&limit, "limit", 20, "how many")

	get := clientCmd("get <id>", "Show an execution's status and per-node results", cobra.ExactArgs(1), func(cmd *cobra.Command, s *session, args []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.GetExecutionWithResponse(cmd.Context(), p, args[0])
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		d := r.JSON200
		return s.render(cmd.OutOrStdout(), d, func(tw *tabwriter.Writer) {
			fmt.Fprintf(tw, "ID:\t%s\n", d.Id)
			fmt.Fprintf(tw, "Job:\t%s\n", firstSet(deref(d.Job), string(d.Kind)))
			fmt.Fprintf(tw, "Status:\t%s\n", d.Status)
			fmt.Fprintf(tw, "Trigger:\t%s %s\n", d.Trigger, firstSet(deref(d.TriggerName), d.TriggeredBy))
			fmt.Fprintf(tw, "Queued:\t%s\n", ago(&d.QueuedAt))
			if d.FinishedAt != nil {
				fmt.Fprintf(tw, "Finished:\t%s\n", ago(d.FinishedAt))
			}
			if d.Error != "" {
				fmt.Fprintf(tw, "Error:\t%s\n", d.Error)
			}
			for _, k := range sortedKeys(d.Options) {
				fmt.Fprintf(tw, "Option:\t%s=%s\n", k, d.Options[k])
			}
			for _, k := range sortedKeys(deref(d.Outputs)) {
				fmt.Fprintf(tw, "Output:\t%s=%s\n", k, deref(d.Outputs)[k])
			}
			for _, n := range d.Nodes {
				line := n.Status
				if n.Error != "" {
					line += ": " + n.Error
				}
				fmt.Fprintf(tw, "Node %s:\t%s\n", n.Name, line)
			}
			if d.ParentExecution != nil {
				fmt.Fprintf(tw, "Started by:\t%s\n", *d.ParentExecution)
			}
			for _, c := range deref(d.Chained) {
				fmt.Fprintf(tw, "Chained:\t%s %s (%s)\n", c.Id, deref(c.Job), c.Status)
			}
		})
	})

	var follow bool
	logs := clientCmd("logs <id>", "Print an execution's output", cobra.ExactArgs(1), func(cmd *cobra.Command, s *session, args []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		if follow {
			return s.followToEnd(cmd, p, args[0])
		}
		return s.printOutput(cmd, p, args[0])
	})
	logs.Flags().BoolVarP(&follow, "follow", "f", false, "keep streaming until it finishes; exit non-zero unless it succeeds")

	cancel := clientCmd("cancel <id>", "Cancel a queued or running execution", cobra.ExactArgs(1), func(cmd *cobra.Command, s *session, args []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.CancelExecutionWithResponse(cmd.Context(), p, args[0])
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		printf(cmd, "Cancel requested for %s\n", args[0])
		return nil
	})

	var failedOnly, retryFollow bool
	retry := clientCmd("retry <id>", "Run a finished ad-hoc command again", cobra.ExactArgs(1), func(cmd *cobra.Command, s *session, args []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.RetryExecutionWithResponse(cmd.Context(), p, args[0], client.RetryExecutionJSONRequestBody{FailedOnly: &failedOnly})
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.started(cmd, p, *r.JSON201, retryFollow)
	})
	retry.Flags().BoolVar(&failedOnly, "failed-only", false, "only on the nodes that failed")
	retry.Flags().BoolVarP(&retryFollow, "follow", "f", false, "stream the output until it finishes")

	cmd.AddCommand(list, get, logs, cancel, retry)
	return cmd
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// --- ad-hoc commands

func newAdhocCmd() *cobra.Command {
	var inventory, filter, timeout string
	var parallelism int
	var become, detach bool
	cmd := clientCmd("run -i <inventory> [--filter <expr>] -- <command>", "Run an ad-hoc command and stream its output",
		cobra.MinimumNArgs(1), func(cmd *cobra.Command, s *session, args []string) error {
			p, err := s.needProject()
			if err != nil {
				return err
			}
			if inventory == "" {
				return errors.New("--inventory (-i) is required")
			}
			body := client.RunAdhocJSONRequestBody{Inventory: inventory, Command: strings.Join(args, " "), Become: &become}
			if filter != "" {
				body.Filter = &filter
			}
			if parallelism > 0 {
				body.Parallelism = &parallelism
			}
			if timeout != "" {
				body.Timeout = &timeout
			}
			r, err := s.api.RunAdhocWithResponse(cmd.Context(), p, body)
			if err := check(r, bodyOf(r), err); err != nil {
				return err
			}
			return s.started(cmd, p, *r.JSON201, !detach)
		})
	cmd.Long = "Run a one-off command on the nodes an inventory filter matches, and stream\n" +
		"its output. Put the command after --. Exits non-zero unless it succeeds."
	cmd.Example = "  command-control run -p web -i production --filter 'tags:web' -- uptime"
	cmd.Flags().StringVarP(&inventory, "inventory", "i", "", "inventory")
	cmd.Flags().StringVar(&filter, "filter", "", "node filter (default: every node)")
	cmd.Flags().IntVar(&parallelism, "parallelism", 0, "nodes at once (default 5)")
	cmd.Flags().StringVar(&timeout, "timeout", "", "time limit, such as 5m")
	cmd.Flags().BoolVar(&become, "become", false, "run with privilege escalation (sudo)")
	cmd.Flags().BoolVar(&detach, "detach", false, "don't wait for it; print the execution ID")
	return cmd
}

// --- inventories and nodes

func newInventoryCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "inventory", Short: "List inventories"}
	list := clientCmd("list", "List a project's inventories", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.ListInventoriesWithResponse(cmd.Context(), p)
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.render(cmd.OutOrStdout(), r.JSON200.Items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "NAME\tKIND\tNODES\tLAST SYNC\tDESCRIPTION")
			for _, inv := range r.JSON200.Items {
				sync := "-"
				if inv.Sync != nil {
					sync = string(inv.Sync.Status)
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", inv.Name, inv.Kind, inv.NodeCount, sync, inv.Description)
			}
		})
	})
	cmd.AddCommand(list)
	return cmd
}

func newNodeCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "node", Short: "List nodes"}
	var inventory, filter string
	list := clientCmd("list", "List an inventory's nodes, optionally filtered", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		if inventory == "" {
			return errors.New("--inventory (-i) is required")
		}
		params := &client.ListNodesParams{}
		if filter != "" {
			params.Filter = &filter
		}
		r, err := s.api.ListNodesWithResponse(cmd.Context(), p, inventory, params)
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.render(cmd.OutOrStdout(), r.JSON200.Items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "NAME\tHOSTNAME\tUSER\tPORT\tTAGS")
			for _, n := range r.JSON200.Items {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", n.Name, n.Hostname, n.Effective.Username, n.Effective.Port, joinOr(n.Tags, "-"))
			}
		})
	})
	list.Flags().StringVarP(&inventory, "inventory", "i", "", "inventory")
	list.Flags().StringVar(&filter, "filter", "", "node filter, such as 'tags:web && env=prod'")
	cmd.AddCommand(list)
	return cmd
}

// --- repositories

func newRepoCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "repo", Short: "List and sync Git repositories"}
	list := clientCmd("list", "List a project's repositories", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.ListRepositoriesWithResponse(cmd.Context(), p)
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.render(cmd.OutOrStdout(), r.JSON200.Items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "NAME\tURL\tREF\tCOMMIT\tLAST SYNC")
			for _, repo := range r.JSON200.Items {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%.10s\t%s %s\n", repo.Name, repo.Url, repo.Ref, firstSet(repo.LastCommit, "-"),
					deref(repo.LastSyncStatus), ago(repo.LastSyncAt))
			}
		})
	})
	var adopt bool
	sync := clientCmd("sync <repository>", "Sync a repository now and show what changed", cobra.ExactArgs(1), func(cmd *cobra.Command, s *session, args []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.SyncRepositoryWithResponse(cmd.Context(), p, args[0], &client.SyncRepositoryParams{Adopt: &adopt})
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		res := r.JSON200
		if s.output == "json" || s.output == "yaml" {
			if err := s.render(cmd.OutOrStdout(), res, nil); err != nil {
				return err
			}
			if res.Status != client.RepositorySyncStatusSucceeded {
				return &exitError{code: 1}
			}
			return nil
		}
		if res.Status != client.RepositorySyncStatusSucceeded {
			msg := fmt.Sprintf("sync of %s at %.10s failed; nothing changed:\n%s", args[0], res.Commit, deref(res.Error))
			if !adopt && strings.Contains(deref(res.Error), "already exists locally") {
				msg += "\nTo let the repository take over those local resources (keeping their history), sync with --adopt."
			}
			return &exitError{code: 1, msg: msg}
		}
		printf(cmd, "Synced %s at %.10s", args[0], res.Commit)
		if m := deref(res.Message); m != "" {
			printf(cmd, ": %s", m)
		}
		printf(cmd, "\n")
		changes := 0
		for _, c := range []struct {
			mark  string
			items *[]string
		}{{"+", res.Created}, {"~", res.Updated}, {"-", res.Deleted}, {"⇐", res.Adopted}} {
			for _, it := range deref(c.items) {
				printf(cmd, "  %s %s\n", c.mark, it)
				changes++
			}
		}
		if changes == 0 {
			printf(cmd, "  nothing changed\n")
		}
		return nil
	})
	sync.Flags().BoolVar(&adopt, "adopt", false, "take over local resources (made in the UI or with apply) that the repository defines; they keep their history (project-admin)")
	cmd.AddCommand(list, sync)
	return cmd
}

// --- triggers

func newScheduleCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "schedule", Short: "List schedules"}
	cmd.AddCommand(clientCmd("list", "List a project's schedules", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.ListSchedulesWithResponse(cmd.Context(), p)
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.render(cmd.OutOrStdout(), r.JSON200.Items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "NAME\tJOB\tCRON\tTIME ZONE\tNEXT RUN")
			for _, sc := range r.JSON200.Items {
				next := "paused"
				if sc.NextFireAt != nil {
					next = ago(sc.NextFireAt)
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", sc.Name, sc.Spec.Job, sc.Spec.Cron, firstSet(deref(sc.Spec.Timezone), "UTC"), next)
			}
		})
	}))
	return cmd
}

func newWebhookCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "webhook", Short: "List webhooks"}
	cmd.AddCommand(clientCmd("list", "List a project's webhooks", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.ListWebhooksWithResponse(cmd.Context(), p)
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.render(cmd.OutOrStdout(), r.JSON200.Items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "NAME\tJOB\tAUTH\tENABLED\tURL")
			for _, w := range r.JSON200.Items {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%s\n", w.Name, w.Spec.Job, w.Spec.Auth.Type, deref(w.Spec.Enabled), s.server+w.Url)
			}
		})
	}))
	return cmd
}

func newChainRuleCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "chain-rule", Short: "List chain rules"}
	cmd.AddCommand(clientCmd("list", "List a project's chain rules", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		p, err := s.needProject()
		if err != nil {
			return err
		}
		r, err := s.api.ListChainRulesWithResponse(cmd.Context(), p)
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.render(cmd.OutOrStdout(), r.JSON200.Items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "NAME\tFROM\tON\tTO\tENABLED")
			for _, c := range r.JSON200.Items {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%t\n", c.Name, c.Spec.From, firstSet(string(deref(c.Spec.On)), "succeeded"), c.Spec.To, deref(c.Spec.Enabled))
			}
		})
	}))
	return cmd
}

// --- audit log

func newAuditCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "audit", Short: "Read the audit log (admins)"}
	var actor, action, resource string
	var limit int
	list := clientCmd("list", "List audit events, newest first (-p filters by project)", cobra.NoArgs, func(cmd *cobra.Command, s *session, _ []string) error {
		params := &client.ListAuditEventsParams{Limit: &limit}
		// Filter by project only when -p is given, not by the default one.
		project := ""
		if cmd.Flags().Changed("project") {
			project = s.project
		}
		for _, f := range []struct {
			v   string
			dst **string
		}{{actor, &params.Actor}, {action, &params.Action}, {project, &params.Project}, {resource, &params.Resource}} {
			if f.v != "" {
				v := f.v
				*f.dst = &v
			}
		}
		r, err := s.api.ListAuditEventsWithResponse(cmd.Context(), params)
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		return s.render(cmd.OutOrStdout(), r.JSON200.Items, func(tw *tabwriter.Writer) {
			fmt.Fprintln(tw, "TIME\tACTOR\tACTION\tRESOURCE\tPROJECT")
			for _, e := range r.JSON200.Items {
				who := e.Actor
				if e.ActorType != client.AuditEventActorTypeUser {
					who += " (" + string(e.ActorType) + ")"
				}
				res := e.Resource
				if res != "" && e.ResourceType != "" {
					res = e.ResourceType + " " + res
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", ago(&e.At), who, e.Action, firstSet(res, "-"), firstSet(e.Project, "-"))
			}
		})
	})
	list.Flags().StringVar(&actor, "actor", "", "only this actor")
	list.Flags().StringVar(&action, "action", "", `only this action, or actions starting with it ("job" matches job.update)`)
	list.Flags().StringVar(&resource, "resource", "", "only events about this resource name")
	list.Flags().IntVar(&limit, "limit", 50, "how many")
	cmd.AddCommand(list)
	return cmd
}
