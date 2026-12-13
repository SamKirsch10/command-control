package service

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/resources"
)

// exportKinds are the kinds Export writes, in an order that reads well and
// applies cleanly: inventories before the jobs that target them, jobs
// before their triggers.
var exportKinds = []string{resources.KindInventory, resources.KindJob, resources.KindSchedule, resources.KindWebhook, resources.KindChainRule}

// Export writes a project's resources as YAML documents in the format
// `apply` and repositories read (D-112): every job, inventory, schedule,
// webhook and chain rule, or the ones refs name ("job/Deploy web app",
// "inventory/prod"; the kind is case-insensitive and "jobs" names them
// all). No secrets are written: credentials are named, and webhooks with a
// generated secret are flagged in a comment, because Git can't hold one.
func (s *Service) Export(ctx context.Context, project string, refs []string) (string, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return "", err
	}
	want, err := parseExportRefs(refs)
	if err != nil {
		return "", err
	}
	names, err := s.jobNames(ctx, p.ID)
	if err != nil {
		return "", err
	}
	credNames, err := s.credentialNames(ctx, p.ID)
	if err != nil {
		return "", err
	}
	repoNames, err := s.repoNames(ctx, p.ID)
	if err != nil {
		return "", err
	}
	type doc struct {
		kind, name string
		yaml       []byte
	}
	var docs []doc
	var notes []string
	add := func(kind, name string, y []byte, err error) error {
		if err != nil {
			return fmt.Errorf("%s %s: %w", kind, name, err)
		}
		docs = append(docs, doc{kind, name, y})
		return nil
	}
	for _, kind := range exportKinds {
		if !want.kind(kind) {
			continue
		}
		switch kind {
		case resources.KindInventory:
			invs, err := s.store.ListInventories(ctx, p.ID)
			if err != nil {
				return "", err
			}
			for _, inv := range invs {
				if want.has(kind, inv.Name) {
					y, err := s.inventoryYAMLWith(ctx, inv, credNames)
					if err := add(kind, inv.Name, y, err); err != nil {
						return "", err
					}
				}
			}
		case resources.KindJob:
			js, err := s.store.ListJobs(ctx, p.ID)
			if err != nil {
				return "", err
			}
			for _, j := range js {
				if want.has(kind, j.Name) {
					v, err := toJobView(j)
					if err != nil {
						return "", err
					}
					y, err := resources.Marshal(kind, jobs.Metadata{Name: j.Name, Description: j.Description}, v.Spec)
					if err := add(kind, j.Name, y, err); err != nil {
						return "", err
					}
				}
			}
		case resources.KindSchedule:
			scs, err := s.store.ListSchedules(ctx, p.ID)
			if err != nil {
				return "", err
			}
			for _, sc := range scs {
				if want.has(kind, sc.Name) {
					v := s.scheduleViewFrom(sc, names, repoNames)
					y, err := resources.Marshal(kind, jobs.Metadata{Name: sc.Name, Description: sc.Description}, v.Spec)
					if err := add(kind, sc.Name, y, err); err != nil {
						return "", err
					}
				}
			}
		case resources.KindWebhook:
			whs, err := s.store.ListWebhooks(ctx, p.ID)
			if err != nil {
				return "", err
			}
			for _, w := range whs {
				if want.has(kind, w.Name) {
					v := s.webhookViewFrom(w, names, credNames, repoNames)
					if v.Spec.Auth.Credential == "" {
						notes = append(notes, fmt.Sprintf("Webhook %s has a generated secret, which can't go into Git: give it auth.credential (a generic credential holding the secret) before committing it.", w.Name))
					}
					y, err := resources.Marshal(kind, jobs.Metadata{Name: w.Name, Description: w.Description}, v.Spec)
					if err := add(kind, w.Name, y, err); err != nil {
						return "", err
					}
				}
			}
		case resources.KindChainRule:
			crs, err := s.store.ListChainRules(ctx, p.ID)
			if err != nil {
				return "", err
			}
			for _, cr := range crs {
				if want.has(kind, cr.Name) {
					v := s.chainRuleViewFrom(cr, names, repoNames)
					y, err := resources.Marshal(kind, jobs.Metadata{Name: cr.Name}, v.Spec)
					if err := add(kind, cr.Name, y, err); err != nil {
						return "", err
					}
				}
			}
		}
	}
	for _, r := range want.named {
		if !slices.ContainsFunc(docs, func(d doc) bool { return d.kind == r.kind && strings.EqualFold(d.name, r.name) }) {
			return "", notFound(strings.ToLower(r.kind) + " " + r.name)
		}
	}

	var b bytes.Buffer
	fmt.Fprintf(&b, "# Exported from project %s by command-control. Apply with `command-control apply -f`,\n", p.Name)
	b.WriteString("# or commit under .command-control/ in a repository.\n")
	for _, n := range notes {
		b.WriteString("# " + n + "\n")
	}
	for i, d := range docs {
		if i > 0 {
			b.WriteString("---\n")
		}
		b.Write(d.yaml)
	}
	return b.String(), nil
}

type exportRef struct{ kind, name string }

// exportSelection is what Export writes: everything, or kinds and names.
type exportSelection struct {
	all   bool
	kinds map[string]bool // every resource of these kinds
	named []exportRef
}

func (w exportSelection) kind(kind string) bool {
	return w.all || w.kinds[kind] || slices.ContainsFunc(w.named, func(r exportRef) bool { return r.kind == kind })
}

func (w exportSelection) has(kind, name string) bool {
	return w.all || w.kinds[kind] || slices.ContainsFunc(w.named, func(r exportRef) bool { return r.kind == kind && strings.EqualFold(r.name, name) })
}

func parseExportRefs(refs []string) (exportSelection, error) {
	sel := exportSelection{all: len(refs) == 0, kinds: map[string]bool{}}
	var v validator
	for _, ref := range refs {
		kindText, name, hasName := strings.Cut(strings.TrimSpace(ref), "/")
		kind := exportKind(kindText)
		switch {
		case kind == "":
			v.add("resources", "%q: start with job/, inventory/, schedule/, webhook/ or chainrule/", ref)
		case !hasName || strings.TrimSpace(name) == "":
			sel.kinds[kind] = true
		default:
			sel.named = append(sel.named, exportRef{kind, strings.TrimSpace(name)})
		}
	}
	if err := v.err(); err != nil {
		return sel, err
	}
	return sel, nil
}

// exportKind maps "job", "jobs", "Job", "chain-rule" and the like to a kind.
func exportKind(s string) string {
	k := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(s, "-", ""), "_", ""))
	for _, form := range []string{k, strings.TrimSuffix(k, "s"), strings.TrimSuffix(k, "ies") + "y"} {
		for _, kind := range exportKinds {
			if strings.ToLower(kind) == form {
				return kind
			}
		}
	}
	return ""
}
