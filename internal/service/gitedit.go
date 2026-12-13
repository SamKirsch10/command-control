package service

import (
	"context"
	"errors"
	"strings"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/resources"
	"github.com/samkirsch10/command-control/internal/store"
)

// ValidateRepositoryJobSpec validates a spec as a job defined in a
// repository, which may use paths in its own repository (D-113).
func (s *Service) ValidateRepositoryJobSpec(ctx context.Context, p store.Project, sp *jobs.Spec) error {
	return s.validateSpec(ctx, p, sp, map[string]bool{})
}

// GitJobFile is the editor's "save" for a job defined in a repository
// (D-113): the job's file at the repository's last synced commit with the
// job's document replaced by desc and spec, to commit in its place. Other
// documents in the file are kept as they are. It returns the file's path
// in the repository.
func (s *Service) GitJobFile(ctx context.Context, project, name, desc string, spec jobs.Spec) (string, []byte, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return "", nil, err
	}
	j, err := s.store.GetJobByName(ctx, p.ID, name)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil, notFound("job " + name)
	}
	if err != nil {
		return "", nil, err
	}
	if !j.Origin.FromGit() {
		return "", nil, conflict("not_from_git", "job "+j.Name+" isn't defined in a repository; save it instead")
	}
	if err := s.ValidateRepositoryJobSpec(ctx, p, &spec); err != nil {
		return "", nil, err
	}
	doc, err := resources.Marshal(resources.KindJob, jobs.Metadata{Name: j.Name, Description: strings.TrimSpace(desc)}, spec)
	if err != nil {
		return "", nil, err
	}
	r, err := s.store.GetRepository(ctx, *j.Origin.RepositoryID)
	if err != nil || s.mirrors == nil || r.LastCommit == "" {
		return j.Origin.Path, doc, nil
	}
	if err := s.ensureMirrorCommit(ctx, r, r.LastCommit); err != nil {
		return j.Origin.Path, doc, nil
	}
	files, err := s.mirrors.ResourceFiles(r.ID, r.LastCommit, r.ResourceDir)
	if err != nil {
		return j.Origin.Path, doc, nil
	}
	for _, f := range files {
		if f.Path == j.Origin.Path {
			if out, ok := replaceDocument(f.Data, resources.KindJob, j.Name, doc); ok {
				return f.Path, out, nil
			}
		}
	}
	return j.Origin.Path, doc, nil
}

// replaceDocument replaces the YAML document of a resource in a file of
// several, keeping the others and the comments above it byte for byte.
func replaceDocument(file []byte, kind, name string, doc []byte) ([]byte, bool) {
	type chunk struct {
		sep  string // the "---" line that starts it ("" for the first)
		body []string
	}
	var chunks []chunk
	cur := chunk{}
	for _, line := range strings.SplitAfter(string(file), "\n") {
		if t := strings.TrimRight(line, "\r\n"); t == "---" || strings.HasPrefix(t, "--- ") {
			chunks = append(chunks, cur)
			cur = chunk{sep: line}
			continue
		}
		cur.body = append(cur.body, line)
	}
	chunks = append(chunks, cur)

	found := false
	for i, c := range chunks {
		rs, _ := resources.ParseFile("document.yaml", []byte(strings.Join(c.body, "")))
		if len(rs) != 1 || rs[0].Kind != kind || !strings.EqualFold(rs[0].Name, name) {
			continue
		}
		var lead []string // comments and blank lines above the document
		for _, line := range c.body {
			if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "#") {
				break
			}
			lead = append(lead, line)
		}
		text := string(doc)
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		chunks[i].body = append(lead, text)
		found = true
		break
	}
	if !found {
		return nil, false
	}
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString(c.sep)
		for _, line := range c.body {
			b.WriteString(line)
		}
	}
	return []byte(b.String()), true
}
