package worker

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/subst"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// stepEnv is what a step's templates can reference on one node.
type stepEnv struct {
	plan    *workerapi.Plan
	node    workerapi.Node
	outputs func(stepID, node string) (map[string]string, bool) // captured step outputs
}

func (e stepEnv) resolve(r subst.Ref) (string, error) {
	fail := func(reason string) (string, error) { return "", &subst.ErrUnresolved{Ref: r, Reason: reason} }
	switch r.Namespace {
	case "option":
		for _, o := range e.plan.Spec.Options {
			if o.Name == r.Path {
				return e.plan.Options[r.Path], nil
			}
		}
		return fail("no such option")
	case "job":
		switch r.Path {
		case "name":
			return e.plan.JobName, nil
		case "project":
			return e.plan.Project, nil
		}
	case "execution":
		switch r.Path {
		case "id":
			return e.plan.ExecutionID, nil
		case "trigger":
			return e.plan.Trigger, nil
		case "user":
			return e.plan.TriggeredBy, nil
		}
	case "node":
		switch r.Path {
		case "name":
			return e.node.Name, nil
		case "hostname":
			return e.node.Hostname, nil
		case "port":
			return strconv.Itoa(e.node.Port), nil
		case "username":
			return e.node.Username, nil
		case "tags":
			return strings.Join(e.node.Tags, ","), nil
		}
		if key, ok := strings.CutPrefix(r.Path, "attr."); ok {
			if v, ok := e.node.Attributes[key]; ok {
				return v, nil
			}
			return fail("node " + e.node.Name + " has no attribute " + key)
		}
	case "steps":
		// steps.<id>.outputs.<key> (same node) or steps.<id>.nodes.<node>.outputs.<key>
		parts := strings.Split(r.Path, ".")
		switch {
		case len(parts) == 3 && parts[1] == "outputs":
			if outs, ok := e.outputs(parts[0], e.node.Name); ok {
				if v, ok := outs[parts[2]]; ok {
					return v, nil
				}
			}
			return fail("step " + parts[0] + " set no output " + parts[2] + " on " + e.node.Name)
		case len(parts) == 5 && parts[1] == "nodes" && parts[3] == "outputs":
			if outs, ok := e.outputs(parts[0], parts[2]); ok {
				if v, ok := outs[parts[4]]; ok {
					return v, nil
				}
			}
			return fail("step " + parts[0] + " set no output " + parts[4] + " on " + parts[2])
		}
	}
	return fail("not available here")
}

var envUnsafe = regexp.MustCompile(`[^A-Z0-9_]`)

// exports sets COMMAND_CONTROL_* variables for the remote command (TPL-9).
// They are set in the command itself, because sshd usually rejects SetEnv.
func (e stepEnv) exports() string {
	vars := map[string]string{
		"COMMAND_CONTROL_EXECUTION_ID": e.plan.ExecutionID,
		"COMMAND_CONTROL_JOB":          e.plan.JobName,
		"COMMAND_CONTROL_PROJECT":      e.plan.Project,
		"COMMAND_CONTROL_NODE":         e.node.Name,
	}
	for _, o := range e.plan.Spec.Options {
		vars["COMMAND_CONTROL_OPTION_"+envUnsafe.ReplaceAllString(strings.ToUpper(o.Name), "_")] = e.plan.Options[o.Name]
	}
	names := make([]string, 0, len(vars))
	for k := range vars {
		names = append(names, k)
	}
	slices.Sort(names)
	var b strings.Builder
	b.WriteString("export")
	for _, k := range names {
		fmt.Fprintf(&b, " %s=%s", k, subst.ShellQuote(vars[k]))
	}
	return b.String()
}

// remoteCommand is one SSH exec: the command line plus optional stdin.
type remoteCommand struct {
	Line  string
	Stdin string
}

// wrap runs body with sh, escalating privileges if asked (D-048). The
// become password goes to sudo's stdin; "exec </dev/null" keeps it from
// reaching the command if sudo didn't need it.
func wrap(body string, become bool, user string, cred *workerapi.Credential) (remoteCommand, error) {
	if !become {
		return remoteCommand{Line: "sh -c " + subst.ShellQuote(body)}, nil
	}
	method, password := "sudo", ""
	if cred != nil {
		if m := cred.Fields["become_method"]; m != "" {
			method = m
		}
		password = cred.Secrets["become_password"]
	}
	inner := subst.ShellQuote("exec </dev/null; " + body)
	u := subst.ShellQuote(user)
	switch method {
	case "sudo":
		if password == "" {
			return remoteCommand{Line: "sudo -n -u " + u + " -- sh -c " + inner}, nil
		}
		return remoteCommand{Line: "sudo -S -p '' -u " + u + " -- sh -c " + inner, Stdin: password + "\n"}, nil
	case "doas":
		if password != "" {
			return remoteCommand{}, fmt.Errorf("doas with a password needs a terminal, which isn't supported; allow the user with 'permit nopass'")
		}
		return remoteCommand{Line: "doas -n -u " + u + " sh -c " + inner}, nil
	default:
		return remoteCommand{}, fmt.Errorf("become method %q isn't supported yet; use sudo", method)
	}
}

// commandStep builds the exec for a command step.
func commandStep(e stepEnv, sp jobs.Spec, st jobs.Step) (remoteCommand, error) {
	cmd, err := subst.Expand(st.Command, true, e.resolve)
	if err != nil {
		return remoteCommand{}, err
	}
	become, user := sp.BecomeFor(st)
	return wrap(e.exports()+"\n"+cmd, become, user, e.node.Credential)
}

// Script steps take three execs: upload as the login user, run (maybe
// escalated), and clean up as the login user.

func uploadScript(worldReadable bool) remoteCommand {
	mode := "0700"
	if worldReadable {
		mode = "0755"
	}
	return remoteCommand{Line: "sh -c " + subst.ShellQuote(
		`umask 077; f=$(mktemp "${TMPDIR:-/tmp}/command-control.XXXXXXXX") && cat > "$f" && chmod `+mode+` "$f" && printf '%s' "$f"`)}
}

func runScript(e stepEnv, sp jobs.Spec, st jobs.Step, path string) (remoteCommand, error) {
	args := []string{st.Script.Interpreter, subst.ShellQuote(path)}
	for _, a := range st.Script.Args {
		// Each argument is one word: expand it unquoted, then quote it whole.
		v, err := subst.Expand(a, false, e.resolve)
		if err != nil {
			return remoteCommand{}, err
		}
		args = append(args, subst.ShellQuote(v))
	}
	become, user := sp.BecomeFor(st)
	return wrap(e.exports()+"\n"+strings.Join(args, " "), become, user, e.node.Credential)
}

func removeScript(path string) remoteCommand {
	return remoteCommand{Line: "rm -f " + subst.ShellQuote(path)}
}
