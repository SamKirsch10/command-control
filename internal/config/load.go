package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"
)

const (
	// EnvPrefix prefixes every configuration environment variable.
	EnvPrefix = "COMMAND_CONTROL"
	// EnvConfigPath points at the config file when --config is not given.
	EnvConfigPath = EnvPrefix + "_CONFIG"

	redacted = "<redacted>"
)

// DefaultSearchPaths are tried in order when neither --config nor
// COMMAND_CONTROL_CONFIG is set. A missing file is not an error.
var DefaultSearchPaths = []string{"./command-control.yaml", "/etc/command-control/config.yaml"}

// Options controls where Load reads configuration from.
type Options struct {
	// ConfigPath is an explicit config file (from --config). It must exist.
	ConfigPath string
	// Flags holds flags registered with BindFlags. Only flags the user set apply.
	Flags *pflag.FlagSet
	// SearchPaths overrides DefaultSearchPaths.
	SearchPaths []string
	// LookupEnv overrides os.LookupEnv (for tests).
	LookupEnv func(string) (string, bool)
	// ReadFile overrides os.ReadFile (for tests).
	ReadFile func(string) ([]byte, error)
}

// Result is a loaded configuration plus where each value came from.
type Result[T any] struct {
	Config T
	// File is the config file that was read, or "" if none.
	File string
	// Sources maps each field path to "default", "file", "env:<NAME>" or "flag:--<name>".
	Sources map[string]string
}

// Entry is one effective setting, for display (`command-control config show`).
type Entry struct {
	Path   string
	Value  string
	Source string
}

type field struct {
	path   string
	index  []int
	secret bool
	help   string
	typ    reflect.Type
}

func (f field) envName() string {
	return EnvPrefix + "_" + strings.ToUpper(strings.ReplaceAll(f.path, ".", "_"))
}

func (f field) flagName() string {
	return strings.NewReplacer(".", "-", "_", "-").Replace(f.path)
}

var durationType = reflect.TypeOf(time.Duration(0))

// fieldsOf lists the leaf fields of a config struct, depth first, in declaration order.
func fieldsOf(t reflect.Type) []field {
	var out []field
	var walk func(t reflect.Type, prefix string, index []int)
	walk = func(t reflect.Type, prefix string, index []int) {
		for i := 0; i < t.NumField(); i++ {
			sf := t.Field(i)
			name, _, _ := strings.Cut(sf.Tag.Get("yaml"), ",")
			if name == "" || name == "-" {
				continue
			}
			path := name
			if prefix != "" {
				path = prefix + "." + name
			}
			idx := append(append([]int{}, index...), i)
			if sf.Type.Kind() == reflect.Struct && sf.Type != durationType {
				walk(sf.Type, path, idx)
				continue
			}
			out = append(out, field{
				path:   path,
				index:  idx,
				secret: sf.Tag.Get("secret") == "true",
				help:   sf.Tag.Get("help"),
				typ:    sf.Type,
			})
		}
	}
	walk(t, "", nil)
	return out
}

// BindFlags registers one flag per config field of T on fs, named after the
// field path (http.listen -> --http-listen). defaults only feeds the help text:
// Load applies a flag only when the user set it.
func BindFlags[T any](fs *pflag.FlagSet, defaults T) {
	dv := reflect.ValueOf(defaults)
	for _, f := range fieldsOf(dv.Type()) {
		help := f.help
		if help == "" {
			help = f.path
		}
		help += " (env " + f.envName() + ")"
		def := formatValue(dv.FieldByIndex(f.index))
		if f.secret && def != "" {
			def = redacted
		}
		if f.typ.Kind() == reflect.Bool && def == "false" {
			def = ""
		}
		fs.String(f.flagName(), def, help)
		if f.typ.Kind() == reflect.Bool {
			fs.Lookup(f.flagName()).NoOptDefVal = "true"
		}
	}
}

// Load builds a T from defaults, then the config file, then environment
// variables, then flags, and validates the result if T has a Validate method.
func Load[T any](defaults T, opts Options) (*Result[T], error) {
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	readFile := opts.ReadFile
	if readFile == nil {
		readFile = os.ReadFile
	}

	res := &Result[T]{Config: defaults, Sources: map[string]string{}}
	cfg := reflect.ValueOf(&res.Config).Elem()
	fields := fieldsOf(cfg.Type())
	for _, f := range fields {
		res.Sources[f.path] = "default"
	}

	// 1. Config file.
	path, required := opts.ConfigPath, opts.ConfigPath != ""
	if !required {
		if p, ok := lookupEnv(EnvConfigPath); ok && p != "" {
			path, required = p, true
		}
	}
	candidates := []string{path}
	if !required {
		candidates = opts.SearchPaths
		if candidates == nil {
			candidates = DefaultSearchPaths
		}
	}
	for _, p := range candidates {
		data, err := readFile(p)
		if errors.Is(err, fs.ErrNotExist) && !required {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading config file: %w", err)
		}
		present, err := decodeFile(data, &res.Config)
		if err != nil {
			return nil, fmt.Errorf("config file %s: %w", p, err)
		}
		for _, f := range fields {
			if present[f.path] {
				res.Sources[f.path] = "file"
			}
		}
		res.File = p
		break
	}

	// 2. Environment variables, including <NAME>_FILE for secrets, unless
	// another setting has that name (join_token_file for join_token).
	envNames := map[string]bool{}
	for _, f := range fields {
		envNames[f.envName()] = true
	}
	for _, f := range fields {
		name := f.envName()
		val, ok := lookupEnv(name)
		if f.secret && !envNames[name+"_FILE"] {
			fileVal, fileOK := lookupEnv(name + "_FILE")
			if ok && fileOK {
				return nil, fmt.Errorf("set only one of %s and %s_FILE", name, name)
			}
			if fileOK {
				data, err := readFile(fileVal)
				if err != nil {
					return nil, fmt.Errorf("%s_FILE: %w", name, err)
				}
				val, ok, name = strings.TrimRight(string(data), "\r\n"), true, name+"_FILE"
			}
		}
		if !ok {
			continue
		}
		if err := setValue(cfg.FieldByIndex(f.index), val); err != nil {
			return nil, fmt.Errorf("env %s: %w", name, err)
		}
		res.Sources[f.path] = "env:" + name
	}

	// 3. Flags explicitly set on the command line.
	if opts.Flags != nil {
		for _, f := range fields {
			fl := opts.Flags.Lookup(f.flagName())
			if fl == nil || !fl.Changed {
				continue
			}
			if err := setValue(cfg.FieldByIndex(f.index), fl.Value.String()); err != nil {
				return nil, fmt.Errorf("flag --%s: %w", f.flagName(), err)
			}
			res.Sources[f.path] = "flag:--" + f.flagName()
		}
	}

	if v, ok := any(res.Config).(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			return nil, fmt.Errorf("invalid configuration: %w", err)
		}
	}
	return res, nil
}

// Entries lists every setting with secrets redacted, in field order.
func (r *Result[T]) Entries() []Entry {
	cfg := reflect.ValueOf(r.Config)
	var out []Entry
	for _, f := range fieldsOf(cfg.Type()) {
		v := cfg.FieldByIndex(f.index)
		s := formatValue(v)
		if f.secret && s != "" {
			s = redacted
		}
		out = append(out, Entry{Path: f.path, Value: s, Source: r.Sources[f.path]})
	}
	return out
}

// decodeFile strictly decodes YAML onto dst (unknown keys are an error, CFG-4)
// and reports which dotted paths the file set.
func decodeFile(data []byte, dst any) (map[string]bool, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return map[string]bool{}, nil
		}
		return nil, err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	present := map[string]bool{}
	var walk func(n *yaml.Node, prefix string)
	walk = func(n *yaml.Node, prefix string) {
		if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
			walk(n.Content[0], prefix)
			return
		}
		if n.Kind != yaml.MappingNode {
			return
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			p := n.Content[i].Value
			if prefix != "" {
				p = prefix + "." + p
			}
			present[p] = true
			walk(n.Content[i+1], p)
		}
	}
	walk(&root, "")
	return present, nil
}

// setValue parses s into v according to v's type.
func setValue(v reflect.Value, s string) error {
	if v.Type() == durationType {
		d, err := time.ParseDuration(s)
		if err != nil {
			return err
		}
		v.SetInt(int64(d))
		return nil
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Bool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return fmt.Errorf("invalid boolean %q", s)
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(s, 10, v.Type().Bits())
		if err != nil {
			return fmt.Errorf("invalid integer %q", s)
		}
		v.SetInt(n)
	case reflect.Slice:
		if v.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("unsupported slice type %s", v.Type())
		}
		var items []string
		for _, item := range strings.Split(s, ",") {
			if item = strings.TrimSpace(item); item != "" {
				items = append(items, item)
			}
		}
		v.Set(reflect.ValueOf(items))
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String || v.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("unsupported map type %s", v.Type())
		}
		m := map[string]string{}
		for _, pair := range strings.Split(s, ",") {
			if pair = strings.TrimSpace(pair); pair == "" {
				continue
			}
			k, val, ok := strings.Cut(pair, "=")
			if !ok || strings.TrimSpace(k) == "" {
				return fmt.Errorf("invalid key=value pair %q", pair)
			}
			m[strings.TrimSpace(k)] = strings.TrimSpace(val)
		}
		v.Set(reflect.ValueOf(m))
	default:
		return fmt.Errorf("unsupported config type %s", v.Type())
	}
	return nil
}

func formatValue(v reflect.Value) string {
	switch v.Kind() {
	case reflect.Map:
		keys := make([]string, 0, v.Len())
		for _, k := range v.MapKeys() {
			keys = append(keys, k.String())
		}
		sort.Strings(keys)
		pairs := make([]string, len(keys))
		for i, k := range keys {
			pairs[i] = k + "=" + v.MapIndex(reflect.ValueOf(k)).String()
		}
		return strings.Join(pairs, ",")
	case reflect.Slice:
		items := make([]string, v.Len())
		for i := range items {
			items[i] = v.Index(i).String()
		}
		return strings.Join(items, ",")
	default:
		return fmt.Sprint(v.Interface())
	}
}
