package spec

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// LoadOptions control loading and validation.
type LoadOptions struct {
	// CheckEnv requires every ${VAR} reference to be set in the environment (and validates the resolved target).
	CheckEnv bool
	// LookupEnv defaults to os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

type groupFile struct {
	Groups map[string]*Group `yaml:"groups"`
}

// Load reads a scenario file and its step-group includes, then validates everything.
// The returned scenario is nil only when the file could not be decoded at all.
func Load(file string, opts LoadOptions) (*Scenario, Issues) {
	if opts.LookupEnv == nil {
		opts.LookupEnv = os.LookupEnv
	}
	var issues Issues
	roots := map[string]*yaml.Node{}

	var sc Scenario
	root, is := decodeStrict(file, &sc)
	issues = append(issues, is...)
	if root == nil {
		return nil, issues
	}
	roots[file] = root
	sc.Path = file
	sc.Groups = map[string]*Group{}

	for i, inc := range sc.Include {
		gpath := inc
		if !filepath.IsAbs(gpath) {
			gpath = filepath.Join(filepath.Dir(file), inc)
		}
		var gf groupFile
		groot, gis := decodeStrict(gpath, &gf)
		if groot == nil && len(gis) == 1 && strings.Contains(gis[0].Msg, "cannot read") {
			line, col := locate(root, path{"include", i})
			issues = append(issues, Issue{File: file, Line: line, Col: col, Severity: Error, Path: path{"include", i}.String(),
				Msg: fmt.Sprintf("include %q: file not found", inc)})
			continue
		}
		issues = append(issues, gis...)
		if groot == nil {
			continue
		}
		roots[gpath] = groot
		if len(gf.Groups) == 0 {
			issues = append(issues, Issue{File: gpath, Line: 1, Col: 1, Severity: Error, Msg: "step-group file has no `groups:`"})
		}
		for name, g := range gf.Groups {
			if g == nil {
				g = &Group{}
			}
			if prev, dup := sc.Groups[name]; dup {
				line, col := locate(groot, path{"groups", name})
				issues = append(issues, Issue{File: gpath, Line: line, Col: col, Severity: Error,
					Msg: fmt.Sprintf("group %q is already defined in %s", name, prev.File)})
				continue
			}
			g.Name, g.File = name, gpath
			sc.Groups[name] = g
		}
	}

	if !issues.HasErrors() {
		issues = append(issues, validate(&sc, roots, opts)...)
	}
	issues.Sort()
	return &sc, issues
}

// IsGroupFile reports whether a YAML file is a step-group file (top-level `groups:` key) rather than a scenario.
func IsGroupFile(file string) bool {
	data, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	var root yaml.Node
	if yaml.Unmarshal(data, &root) != nil || len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return false
	}
	m := root.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "groups" {
			return true
		}
	}
	return false
}

var lineRe = regexp.MustCompile(`line (\d+): `)
var unknownFieldRe = regexp.MustCompile(`^line (\d+): field (\S+) not found in type spec\.(\w+)$`)

// decodeStrict decodes one YAML document into out, rejecting unknown fields. It returns the document node
// (nil if the file can't be read or parsed) and any issues.
func decodeStrict(file string, out any) (*yaml.Node, Issues) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, Issues{{File: file, Severity: Error, Msg: "cannot read file: " + err.Error()}}
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, Issues{syntaxIssue(file, err)}
	}
	if root.Kind == 0 || len(root.Content) == 0 {
		return nil, Issues{{File: file, Line: 1, Col: 1, Severity: Error, Msg: "file is empty"}}
	}
	if root.Content[0].Kind != yaml.MappingNode {
		return nil, Issues{{File: file, Line: root.Content[0].Line, Col: root.Content[0].Column, Severity: Error,
			Msg: "top level must be a mapping (key: value)"}}
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var issues Issues
	if err := dec.Decode(out); err != nil {
		var te *yaml.TypeError
		if errors.As(err, &te) {
			for _, msg := range te.Errors {
				issues = append(issues, typeIssue(file, data, msg))
			}
		} else {
			issues = append(issues, syntaxIssue(file, err))
		}
	}
	var extra yaml.Node
	if dec.Decode(&extra) == nil {
		issues = append(issues, Issue{File: file, Line: extra.Line, Col: 1, Severity: Error,
			Msg: "multiple YAML documents in one file; put one scenario per file"})
	}
	return &root, issues
}

func syntaxIssue(file string, err error) Issue {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	line := 0
	if m := lineRe.FindStringSubmatch(msg + " "); m != nil {
		line, _ = strconv.Atoi(m[1])
		msg = lineRe.ReplaceAllString(msg, "")
	}
	return Issue{File: file, Line: line, Col: 1, Severity: Error, Msg: "invalid YAML: " + msg}
}

func typeIssue(file string, data []byte, msg string) Issue {
	if m := unknownFieldRe.FindStringSubmatch(msg); m != nil {
		line, _ := strconv.Atoi(m[1])
		field, typ := m[2], m[3]
		text := fmt.Sprintf("unknown field %q in %s", field, friendlyType(typ))
		if s := suggest(field, knownFields(typ)); s != "" {
			text += fmt.Sprintf(" (did you mean %q?)", s)
		}
		return Issue{File: file, Line: line, Col: columnOf(data, line, field), Severity: Error, Msg: text}
	}
	line := 0
	if m := lineRe.FindStringSubmatch(msg); m != nil {
		line, _ = strconv.Atoi(m[1])
		msg = lineRe.ReplaceAllString(msg, "")
	}
	msg = strings.ReplaceAll(msg, "!!str", "string")
	msg = strings.ReplaceAll(msg, "!!int", "integer")
	msg = strings.ReplaceAll(msg, "!!map", "mapping")
	msg = strings.ReplaceAll(msg, "!!seq", "list")
	return Issue{File: file, Line: line, Col: 1, Severity: Error, Msg: msg}
}

func columnOf(data []byte, line int, word string) int {
	lines := bytes.Split(data, []byte("\n"))
	if line < 1 || line > len(lines) {
		return 1
	}
	if i := bytes.Index(lines[line-1], []byte(word)); i >= 0 {
		return i + 1
	}
	return 1
}

var typeRegistry = map[string]reflect.Type{
	"Scenario": reflect.TypeOf(Scenario{}), "Target": reflect.TypeOf(Target{}), "AuthHeader": reflect.TypeOf(AuthHeader{}),
	"Step": reflect.TypeOf(Step{}), "Request": reflect.TypeOf(Request{}), "GraphQL": reflect.TypeOf(GraphQL{}),
	"Exec": reflect.TypeOf(Exec{}), "Success": reflect.TypeOf(Success{}), "Burst": reflect.TypeOf(Burst{}),
	"BurstStep": reflect.TypeOf(BurstStep{}), "Role": reflect.TypeOf(Role{}), "Settle": reflect.TypeOf(Settle{}),
	"Invariant": reflect.TypeOf(Invariant{}), "Group": reflect.TypeOf(Group{}), "groupFile": reflect.TypeOf(groupFile{}),
}

var friendlyNames = map[string]string{
	"Scenario": "scenario", "Target": "target", "AuthHeader": "auth entry", "Step": "step", "Request": "request",
	"GraphQL": "graphql", "Exec": "exec", "Success": "success", "Burst": "burst", "BurstStep": "burst.step",
	"Role": "role", "Settle": "settle", "Invariant": "invariant", "Group": "group", "groupFile": "step-group file",
}

func friendlyType(t string) string {
	if f, ok := friendlyNames[t]; ok {
		return f
	}
	return t
}

func knownFields(typ string) []string {
	t, ok := typeRegistry[typ]
	if !ok {
		return nil
	}
	var out []string
	for i := 0; i < t.NumField(); i++ {
		tag := strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0]
		if tag != "" && tag != "-" {
			out = append(out, tag)
		}
	}
	return out
}

// suggest returns the closest candidate within edit distance 2 (or 3 for long words).
func suggest(word string, candidates []string) string {
	best, bestD := "", 1<<30
	for _, c := range candidates {
		if d := levenshtein(word, c); d < bestD {
			best, bestD = c, d
		}
	}
	limit := 2
	if len(word) > 8 {
		limit = 3
	}
	if bestD <= limit {
		return best
	}
	return ""
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
