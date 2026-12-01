package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
)

// CredentialInput creates a credential.
type CredentialInput struct {
	Name        string
	Type        string
	Description string
	Fields      map[string]string
	Secrets     map[string]string
}

// CredentialUpdate changes a credential. Fields and Secrets are merged into
// the existing values; an empty string removes a key. Secrets are write-only:
// they can be replaced or removed but never read back.
type CredentialUpdate struct {
	Description *string
	Fields      map[string]string
	Secrets     map[string]string
}

// ListCredentials lists a project's credentials (metadata only).
func (s *Service) ListCredentials(ctx context.Context, project string) ([]store.Credential, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	return s.store.ListCredentials(ctx, p.ID)
}

// GetCredential returns a credential's metadata.
func (s *Service) GetCredential(ctx context.Context, project, name string) (store.Credential, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return store.Credential{}, err
	}
	return s.credentialByName(ctx, p.ID, name)
}

func (s *Service) credentialByName(ctx context.Context, projectID, name string) (store.Credential, error) {
	c, err := s.store.GetCredentialByName(ctx, projectID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Credential{}, notFound("credential " + name)
	}
	return c, err
}

// CreateCredential creates a credential (credential:manage).
func (s *Service) CreateCredential(ctx context.Context, project string, in CredentialInput) (store.Credential, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermCredentialManage)
	if err != nil {
		return store.Credential{}, err
	}
	name := strings.TrimSpace(in.Name)
	var v validator
	validResourceName(&v, "name", name, resourceNameRe, resourceNameRule)
	v.check(utf8.RuneCountInString(in.Description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	t, ok := LookupCredentialType(in.Type)
	if !ok {
		names := make([]string, len(credentialTypes))
		for i, ct := range credentialTypes {
			names[i] = ct.Name
		}
		v.add("type", "must be one of %s", strings.Join(names, ", "))
	}
	if err := v.err(); err != nil {
		return store.Credential{}, err
	}
	fields, secretValues := compact(in.Fields), normalizeMultiline(t, compact(in.Secrets))
	if err := validateCredential(t, fields, secretValues); err != nil {
		return store.Credential{}, err
	}

	id := store.NewID()
	sealed, err := s.seal(id, secretValues)
	if err != nil {
		return store.Credential{}, err
	}
	c, err := s.store.CreateCredential(ctx, store.NewCredential{
		ID: id, ProjectID: p.ID, Name: name, Type: t.Name, Description: strings.TrimSpace(in.Description),
		Fields: fields, SecretKeys: sortedKeys(secretValues), SecretData: sealed,
	})
	if errors.Is(err, store.ErrConflict) {
		return store.Credential{}, conflict("credential_exists", "credential "+name+" already exists in project "+project)
	}
	if err == nil {
		s.audit(ctx, "credential.create", "credential", name, &p, map[string]any{"type": t.Name})
	}
	return c, err
}

// normalizeMultiline gives multi-line secrets such as private keys Unix line
// endings and a final newline. Browsers submit textareas with CRLF, and
// OpenSSH rejects keys with either problem ("error in libcrypto").
func normalizeMultiline(t CredentialType, secrets map[string]string) map[string]string {
	for _, f := range t.Fields {
		if v, ok := secrets[f.Name]; ok && f.Multiline {
			secrets[f.Name] = normalizeText(v)
		}
	}
	return secrets
}

// normalizeText converts CRLF and CR line endings to LF, trims surrounding
// blank space and ends the text with one newline.
func normalizeText(v string) string {
	v = strings.ReplaceAll(v, "\r\n", "\n")
	v = strings.ReplaceAll(v, "\r", "\n")
	if v = strings.TrimSpace(v); v == "" {
		return ""
	}
	return v + "\n"
}

// UpdateCredential changes a credential (credential:manage).
func (s *Service) UpdateCredential(ctx context.Context, project, name string, in CredentialUpdate) (store.Credential, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermCredentialManage)
	if err != nil {
		return store.Credential{}, err
	}
	var out store.Credential
	err = s.store.WithTx(ctx, func(q store.Queries) error {
		c, err := q.GetCredentialByName(ctx, p.ID, name)
		if errors.Is(err, store.ErrNotFound) {
			return notFound("credential " + name)
		}
		if err != nil {
			return err
		}
		t, _ := LookupCredentialType(c.Type)
		if in.Description != nil {
			if utf8.RuneCountInString(*in.Description) > maxDescription {
				return invalid("description", "must be at most %d characters", maxDescription)
			}
			c.Description = strings.TrimSpace(*in.Description)
		}
		c.Fields = merge(c.Fields, in.Fields)
		current, err := s.open(c)
		if err != nil {
			return err
		}
		secretValues := normalizeMultiline(t, merge(current, in.Secrets))
		if err := validateCredential(t, c.Fields, secretValues); err != nil {
			return err
		}
		if c.SecretData, err = s.seal(c.ID, secretValues); err != nil {
			return err
		}
		c.SecretKeys = sortedKeys(secretValues)
		out, err = q.UpdateCredential(ctx, c)
		return err
	})
	if err == nil {
		s.audit(ctx, "credential.update", "credential", out.Name, &p, nil)
	}
	return out, err
}

// DeleteCredential deletes a credential that nothing uses (credential:manage).
func (s *Service) DeleteCredential(ctx context.Context, project, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermCredentialManage)
	if err != nil {
		return err
	}
	c, err := s.credentialByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	refs, err := s.store.CountCredentialReferences(ctx, c.ID)
	if err != nil {
		return err
	}
	if refs > 0 {
		return credentialInUse(name, refs)
	}
	err = s.store.DeleteCredential(ctx, c.ID)
	if errors.Is(err, store.ErrConflict) { // referenced concurrently
		return credentialInUse(name, 1)
	}
	if err == nil {
		s.audit(ctx, "credential.delete", "credential", name, &p, nil)
	}
	return err
}

func credentialInUse(name string, refs int64) error {
	noun := "inventories or nodes"
	if refs == 1 {
		noun = "inventory or node"
	}
	return conflict("credential_in_use", fmt.Sprintf("credential %s is used by %d %s; remove those references first", name, refs, noun))
}

func (s *Service) seal(id string, values map[string]string) (string, error) {
	b, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	return s.keyring.Seal(b, secrets.CredentialAAD(id))
}

func (s *Service) open(c store.Credential) (map[string]string, error) {
	pt, err := s.keyring.Open(c.SecretData, secrets.CredentialAAD(c.ID))
	if err != nil {
		return nil, fmt.Errorf("credential %s: %w", c.Name, err)
	}
	var values map[string]string
	if err := json.Unmarshal(pt, &values); err != nil {
		return nil, fmt.Errorf("credential %s: decode secrets: %w", c.Name, err)
	}
	return values, nil
}

// compact drops empty values.
func compact(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		if v != "" {
			out[strings.TrimSpace(k)] = v
		}
	}
	return out
}

// merge applies changes to base; an empty value deletes the key.
func merge(base, changes map[string]string) map[string]string {
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}
	for k, v := range changes {
		if v == "" {
			delete(out, k)
		} else {
			out[strings.TrimSpace(k)] = v
		}
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	return slices.Sorted(maps.Keys(m))
}
