package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/samkirsch10/command-control/internal/resources"
	"github.com/samkirsch10/command-control/pkg/client"
)

func newApplyCmd() *cobra.Command {
	var files []string
	var dryRun, diff bool
	var f clientFlags
	cmd := &cobra.Command{
		Use:   "apply -f <file|dir> [-f …]",
		Short: "Create or update resources from YAML files",
		Long: "Create or update Job, Inventory, Schedule, Webhook and ChainRule resources from YAML\n" +
			"files (the same format as in Git repositories). A directory is read recursively for\n" +
			"*.yaml and *.yml files; - reads stdin.\n\n" +
			"apply never deletes, and refuses resources defined in a repository. Everything is\n" +
			"validated before anything is written, so it applies all or nothing.",
		Example: "  command-control apply -f .command-control/ --dry-run --diff\n" +
			"  command-control apply -p web -f job.yaml",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(files) == 0 {
				return errors.New("pass at least one -f <file|dir>")
			}
			in, err := readApplyFiles(cmd.InOrStdin(), files)
			if err != nil {
				return err
			}
			if f.project == "" {
				// The files may name their project.
				if p, err := filesProject(in); err != nil {
					return err
				} else if p != "" {
					f.project = p
				}
			}
			s, err := f.connect()
			if err != nil {
				return err
			}
			project, err := s.needProject()
			if err != nil {
				return err
			}
			r, err := s.api.ApplyResourcesWithResponse(cmd.Context(), project, client.ApplyResourcesJSONRequestBody{Files: in, DryRun: &dryRun})
			if err := check(r, bodyOf(r), err); err != nil {
				return err
			}
			if s.output == "json" || s.output == "yaml" {
				return s.render(cmd.OutOrStdout(), r.JSON200, nil)
			}
			w := cmd.OutOrStdout()
			suffix := ""
			if dryRun {
				suffix = " (dry run)"
			}
			for _, it := range r.JSON200.Items {
				fmt.Fprintf(w, "%s/%s %s%s\n", strings.ToLower(it.Kind), it.Name, it.Action, suffix)
				if diff && it.Action != client.ApplyItemActionUnchanged {
					writeDiff(w, deref(it.Before), deref(it.After))
				}
				if sec := deref(it.Secret); sec != "" {
					fmt.Fprintf(w, "  webhook secret (shown once): %s\n", sec)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVarP(&files, "filename", "f", nil, "file or directory to apply (repeat for several; - for stdin)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "validate and show what would change, without changing anything")
	cmd.Flags().BoolVar(&diff, "diff", false, "show each change as a diff")
	f.bind(cmd, true)
	return cmd
}

func readApplyFiles(stdin io.Reader, paths []string) ([]client.ApplyFile, error) {
	var out []client.ApplyFile
	add := func(path string) error {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out = append(out, client.ApplyFile{Path: path, Content: string(b)})
		return nil
	}
	for _, p := range paths {
		if p == "-" {
			b, err := io.ReadAll(stdin)
			if err != nil {
				return nil, err
			}
			out = append(out, client.ApplyFile{Path: "stdin", Content: string(b)})
			continue
		}
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			if err := add(p); err != nil {
				return nil, err
			}
			continue
		}
		err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && path != p && strings.HasPrefix(d.Name(), ".") && d.Name() != ".command-control" {
				return filepath.SkipDir // .git and the like
			}
			if ext := filepath.Ext(path); !d.IsDir() && (ext == ".yaml" || ext == ".yml") {
				return add(path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no .yaml or .yml files found")
	}
	return out, nil
}

// filesProject is the project the files' metadata names, if they agree.
func filesProject(files []client.ApplyFile) (string, error) {
	var projects []string
	for _, f := range files {
		rs, _ := resources.ParseFile(f.Path, []byte(f.Content))
		for _, r := range rs {
			if r.Project != "" && !slices.Contains(projects, r.Project) {
				projects = append(projects, r.Project)
			}
		}
	}
	if len(projects) > 1 {
		return "", fmt.Errorf("the files are for several projects (%s); apply them separately with -p", strings.Join(projects, ", "))
	}
	if len(projects) == 1 {
		return projects[0], nil
	}
	return "", nil
}

// writeDiff writes a line diff of two YAML documents, with three lines of
// context around changes.
func writeDiff(w io.Writer, before, after string) {
	a, b := splitLines(before), splitLines(after)
	ops := diffLines(a, b)
	const context = 3
	keep := make([]bool, len(ops))
	for i, op := range ops {
		if op.kind != ' ' {
			for j := max(0, i-context); j <= min(len(ops)-1, i+context); j++ {
				keep[j] = true
			}
		}
	}
	skipped := false
	for i, op := range ops {
		if !keep[i] {
			skipped = true
			continue
		}
		if skipped {
			fmt.Fprintln(w, "    …")
			skipped = false
		}
		fmt.Fprintf(w, "  %c %s\n", op.kind, op.line)
	}
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

type diffOp struct {
	kind byte // ' ', '-' or '+'
	line string
}

// diffLines is a longest-common-subsequence line diff; resource documents
// are small.
func diffLines(a, b []string) []diffOp {
	n, m := len(a), len(b)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []diffOp
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			out = append(out, diffOp{' ', a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			out = append(out, diffOp{'-', a[i]})
			i++
		default:
			out = append(out, diffOp{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, diffOp{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, diffOp{'+', b[j]})
	}
	return out
}

func newExportCmd() *cobra.Command {
	var f clientFlags
	cmd := &cobra.Command{
		Use:   "export [kind/name ...]",
		Short: "Write resources as YAML, ready to apply or commit to a repository",
		Long: "Write the project's jobs, inventories, schedules, webhooks and chain rules as YAML documents in\n" +
			"the format apply and repositories read: all of them, or the ones named as kind/name (job/Deploy,\n" +
			"inventory/prod), or a kind alone (jobs). No secrets are written; webhooks whose secret was\n" +
			"generated are flagged at the top, since Git can't hold one.\n\n" +
			"To move resources into a repository, commit the output under .command-control/, then sync the\n" +
			"repository with `repo sync --adopt` so it takes over the existing resources.",
		Example: "  command-control export -p web > .command-control/web.yaml\n" +
			"  command-control export \"job/Deploy web app\" job/Backup > .command-control/jobs.yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := f.connect()
			if err != nil {
				return err
			}
			project, err := s.needProject()
			if err != nil {
				return err
			}
			params := &client.ExportResourcesParams{}
			if len(args) > 0 {
				params.Resource = &args
			}
			// The body is YAML to pass through, not to parse.
			resp, err := s.api.ClientInterface.ExportResources(cmd.Context(), project, params)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			if resp.StatusCode != http.StatusOK {
				return apiError(resp.StatusCode, body)
			}
			_, err = cmd.OutOrStdout().Write(body)
			return err
		},
	}
	f.bind(cmd, false)
	return cmd
}
