// Package resources parses YAML resource files (Job, Inventory, Schedule,
// Webhook, ChainRule) in the D-045
// envelope, as found in a repository's resource directory (GIT-4).
package resources

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/triggers"
)

// Kinds of resources.
const (
	KindJob       = jobs.KindJob
	KindInventory = "Inventory"
	KindSchedule  = triggers.KindSchedule
	KindWebhook   = triggers.KindWebhook
	KindChainRule = triggers.KindChainRule
)

// Resource is one parsed document.
type Resource struct {
	Kind        string
	Name        string
	Project     string
	Description string
	// File and Line locate the document.
	File string
	Line int

	Job       *jobs.Spec
	Inventory *InventorySpec
	Schedule  *triggers.ScheduleSpec
	Webhook   *triggers.WebhookSpec
	ChainRule *triggers.ChainRuleSpec
}

// Key identifies a resource within a project, such as "Job/deploy".
func (r Resource) Key() string { return r.Kind + "/" + r.Name }

// InventorySpec is an Inventory resource's spec.
type InventorySpec struct {
	// Kind is static (default), ansible-file or ansible-plugin.
	Kind              string `json:"kind,omitempty" yaml:"kind,omitempty"`
	HostKeyPolicy     string `json:"host_key_policy,omitempty" yaml:"host_key_policy,omitempty"`
	DefaultUsername   string `json:"default_username,omitempty" yaml:"default_username,omitempty"`
	DefaultPort       int    `json:"default_port,omitempty" yaml:"default_port,omitempty"`
	DefaultCredential string `json:"default_credential,omitempty" yaml:"default_credential,omitempty"`
	// Nodes are a static inventory's nodes.
	Nodes            []Node `json:"nodes,omitempty" yaml:"nodes,omitempty"`
	inventory.Source `yaml:",inline"`
}

// Node is a static inventory's node.
type Node struct {
	Name       string            `json:"name" yaml:"name"`
	Hostname   string            `json:"hostname" yaml:"hostname"`
	Port       int               `json:"port,omitempty" yaml:"port,omitempty"`
	Username   string            `json:"username,omitempty" yaml:"username,omitempty"`
	Tags       []string          `json:"tags,omitempty" yaml:"tags,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty" yaml:"attributes,omitempty"`
	Credential string            `json:"credential,omitempty" yaml:"credential,omitempty"`
	HostKey    string            `json:"host_key,omitempty" yaml:"host_key,omitempty"`
}

// Problem is a parse or validation problem in a file.
type Problem struct {
	File    string
	Line    int
	Message string
}

func (p Problem) Error() string {
	if p.Line > 0 {
		return fmt.Sprintf("%s:%d: %s", p.File, p.Line, p.Message)
	}
	return fmt.Sprintf("%s: %s", p.File, p.Message)
}

type envelope struct {
	APIVersion string        `yaml:"apiVersion"`
	Kind       string        `yaml:"kind"`
	Metadata   jobs.Metadata `yaml:"metadata"`
}

type document[T any] struct {
	APIVersion string        `yaml:"apiVersion"`
	Kind       string        `yaml:"kind"`
	Metadata   jobs.Metadata `yaml:"metadata"`
	Spec       T             `yaml:"spec,omitempty"`
}

// ParseFile parses every document in a file.
func ParseFile(file string, data []byte) ([]Resource, []Problem) {
	var out []Resource
	var probs []Problem
	for _, doc := range splitDocuments(data) {
		if strings.TrimSpace(stripComments(doc.text)) == "" {
			continue
		}
		fail := func(line int, format string, args ...any) {
			probs = append(probs, Problem{File: file, Line: line, Message: fmt.Sprintf(format, args...)})
		}
		var env envelope
		if err := yaml.Unmarshal([]byte(doc.text), &env); err != nil {
			line, msg := lineOf(err, doc.line)
			fail(line, "%s", msg)
			continue
		}
		switch {
		case env.APIVersion != jobs.APIVersion:
			fail(doc.line, "apiVersion must be %s", jobs.APIVersion)
			continue
		case !slices.Contains([]string{KindJob, KindInventory, KindSchedule, KindWebhook, KindChainRule}, env.Kind):
			fail(doc.line, "kind must be Job, Inventory, Schedule, Webhook or ChainRule, not %q", env.Kind)
			continue
		}
		r := Resource{Kind: env.Kind, Name: env.Metadata.Name, Project: env.Metadata.Project, Description: env.Metadata.Description, File: file, Line: doc.contentLine()}
		var err error
		switch env.Kind {
		case KindJob:
			var d document[jobs.Spec]
			if err = strictDecode(doc.text, &d); err == nil {
				d.Spec.Normalize()
				r.Job = &d.Spec
			}
		case KindSchedule:
			var d document[triggers.ScheduleSpec]
			if err = strictDecode(doc.text, &d); err == nil {
				d.Spec.Normalize()
				r.Schedule = &d.Spec
			}
		case KindWebhook:
			var d document[triggers.WebhookSpec]
			if err = strictDecode(doc.text, &d); err == nil {
				d.Spec.Normalize()
				r.Webhook = &d.Spec
			}
		case KindChainRule:
			var d document[triggers.ChainRuleSpec]
			if err = strictDecode(doc.text, &d); err == nil {
				d.Spec.Normalize()
				r.ChainRule = &d.Spec
			}
		default:
			var d document[InventorySpec]
			if err = strictDecode(doc.text, &d); err == nil {
				if d.Spec.Kind == "" {
					d.Spec.Kind = "static"
				}
				if d.Spec.Kind != "static" {
					d.Spec.Source.Normalize(d.Spec.Kind)
				}
				r.Inventory = &d.Spec
			}
		}
		if err != nil {
			line, msg := lineOf(err, doc.line)
			fail(line, "%s", msg)
			continue
		}
		out = append(out, r)
	}
	return out, probs
}

func strictDecode(text string, v any) error {
	dec := yaml.NewDecoder(strings.NewReader(text))
	dec.KnownFields(true)
	err := dec.Decode(v)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

type docText struct {
	text string
	line int // line of the document's first line in the file
}

// contentLine is the line of the document's first line that isn't blank or
// a comment.
func (d docText) contentLine() int {
	for i, l := range strings.Split(d.text, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
			return d.line + i
		}
	}
	return d.line
}

// splitDocuments splits a multi-document YAML file at "---" lines, keeping
// each document's starting line so problems point into the file.
func splitDocuments(data []byte) []docText {
	var out []docText
	var cur bytes.Buffer
	start := 1
	for i, line := range strings.SplitAfter(string(data), "\n") {
		if isDocMarker(line, "---") || isDocMarker(line, "...") {
			out = append(out, docText{text: cur.String(), line: start})
			cur.Reset()
			start = i + 2
			continue
		}
		cur.WriteString(line)
	}
	return append(out, docText{text: cur.String(), line: start})
}

func isDocMarker(line, marker string) bool {
	rest, ok := strings.CutPrefix(line, marker)
	if !ok {
		return false
	}
	rest = strings.TrimRight(rest, "\r\n \t")
	if rest == "" {
		return true
	}
	return marker == "---" && (rest[0] == ' ' || rest[0] == '\t')
}

func stripComments(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

var yamlLineRe = regexp.MustCompile(`line (\d+)`)

// lineOf moves the line numbers in a YAML error to file lines; the first
// one becomes the problem's line.
func lineOf(err error, offset int) (int, string) {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	var te *yaml.TypeError
	if errors.As(err, &te) {
		msg = strings.Join(te.Errors, "; ")
	}
	first := 0
	msg = yamlLineRe.ReplaceAllStringFunc(msg, func(m string) string {
		n, _ := strconv.Atoi(strings.TrimPrefix(m, "line "))
		n += offset - 1
		if first == 0 {
			first = n
		}
		return "line " + strconv.Itoa(n)
	})
	if first == 0 {
		first = offset
	}
	// The line is reported separately.
	msg = regexp.MustCompile(`^line \d+: `).ReplaceAllString(msg, "")
	return first, msg
}

// Marshal renders a resource document as YAML, the way apply and the job
// editor show it.
func Marshal(kind string, meta jobs.Metadata, spec any) ([]byte, error) {
	doc := document[any]{APIVersion: jobs.APIVersion, Kind: kind, Metadata: meta, Spec: spec}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}
