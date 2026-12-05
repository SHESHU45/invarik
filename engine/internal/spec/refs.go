package spec

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"text/template"
	"text/template/parse"
)

// TemplateFuncs are the functions available in {{ }} templates. Real implementations are bound by the runner;
// these stubs exist so templates parse identically at validation time.
var TemplateFuncs = template.FuncMap{
	"uniq": func() string { return "" }, // unique string per call (run id + trial + actor + counter)
}

// templateRefs returns the top-level variable names referenced by a template ({{ .order_id }} -> order_id).
func templateRefs(s string) ([]string, error) {
	if !strings.Contains(s, "{{") {
		return nil, nil
	}
	t, err := template.New("").Funcs(TemplateFuncs).Option("missingkey=error").Parse(s)
	if err != nil {
		msg := err.Error()
		if i := strings.Index(msg, ": "); i >= 0 && strings.HasPrefix(msg, "template:") {
			msg = msg[i+2:]
		}
		return nil, fmt.Errorf("invalid template: %s", msg)
	}
	var refs []string
	var walk func(parse.Node)
	walk = func(n parse.Node) {
		switch x := n.(type) {
		case *parse.ListNode:
			if x == nil {
				return
			}
			for _, c := range x.Nodes {
				walk(c)
			}
		case *parse.ActionNode:
			walk(x.Pipe)
		case *parse.PipeNode:
			if x == nil {
				return
			}
			for _, c := range x.Cmds {
				walk(c)
			}
		case *parse.CommandNode:
			for _, a := range x.Args {
				walk(a)
			}
		case *parse.FieldNode:
			refs = append(refs, x.Ident[0])
		case *parse.ChainNode:
			walk(x.Node)
		case *parse.IfNode:
			walk(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		case *parse.RangeNode:
			walk(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		case *parse.WithNode:
			walk(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		}
	}
	walk(t.Tree.Root)
	return refs, nil
}

var (
	sqlStringRe  = regexp.MustCompile(`'(?:[^']|'')*'`)
	sqlLineCmtRe = regexp.MustCompile(`--[^\n]*`)
	sqlBlockCmt  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	sqlParamRe   = regexp.MustCompile(`(^|[^:\w]):([A-Za-z_]\w*(?:\.[A-Za-z_]\w*)?)`)
	sqlWriteRe   = regexp.MustCompile(`(?i)\b(insert|update|delete|merge|truncate|drop|alter|create|grant|revoke|copy)\b`)
)

// stripSQL removes string literals and comments so keyword/parameter scans don't see their contents.
func stripSQL(q string) string {
	q = sqlBlockCmt.ReplaceAllString(q, " ")
	q = sqlLineCmtRe.ReplaceAllString(q, " ")
	return sqlStringRe.ReplaceAllString(q, "''")
}

// SQLParams returns the named parameters (:name or :before.name) used in a query, in order of appearance.
func SQLParams(q string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range sqlParamRe.FindAllStringSubmatch(stripSQL(q), -1) {
		if !seen[m[2]] {
			seen[m[2]] = true
			out = append(out, m[2])
		}
	}
	return out
}

// checkReadOnlySQL rejects anything that is not a single read-only query.
func checkReadOnlySQL(q string) error {
	s := strings.TrimSpace(stripSQL(q))
	if s == "" {
		return fmt.Errorf("query is empty")
	}
	s = strings.TrimSuffix(s, ";")
	if strings.Contains(s, ";") {
		return fmt.Errorf("must be a single statement")
	}
	first := strings.ToLower(strings.Fields(s)[0])
	if first != "select" && first != "with" && first != "values" && first != "table" {
		return fmt.Errorf("must be a read-only query starting with SELECT or WITH (found %q)", first)
	}
	if m := sqlWriteRe.FindString(s); m != "" {
		return fmt.Errorf("must be read-only (found %s)", strings.ToUpper(m))
	}
	return nil
}

var (
	envRefRe  = regexp.MustCompile(`\$\{([^}]*)\}`)
	envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// EnvRefs returns the ${NAME} references in s, and an error for malformed ones.
func EnvRefs(s string) ([]string, error) {
	var out []string
	for _, m := range envRefRe.FindAllStringSubmatch(s, -1) {
		if !envNameRe.MatchString(m[1]) {
			return nil, fmt.Errorf("invalid environment reference ${%s}", m[1])
		}
		out = append(out, m[1])
	}
	return out, nil
}

// ExpandEnv replaces ${NAME} references using lookup; missing variables are reported.
func ExpandEnv(s string, lookup func(string) (string, bool)) (string, []string) {
	var missing []string
	out := envRefRe.ReplaceAllStringFunc(s, func(m string) string {
		name := m[2 : len(m)-1]
		v, ok := lookup(name)
		if !ok {
			missing = append(missing, name)
		}
		return v
	})
	return out, missing
}

// IsLocalHost reports whether host is a loopback/private/test address the engine may attack without opt-in.
func IsLocalHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".test") ||
		h == "host.docker.internal" {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// CheckTargetURL validates a resolved base URL against the safety rail.
func CheckTargetURL(raw string, allowed []string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("base_url must be an http(s) URL with a host, got %q", raw)
	}
	host := u.Hostname()
	if IsLocalHost(host) {
		return nil
	}
	for _, a := range allowed {
		if strings.EqualFold(a, host) {
			return nil
		}
	}
	return fmt.Errorf("target host %q is not local or private; Invarik sends bursts of requests by design, so list it "+
		"in target.allowed_hosts to confirm it is a test environment you control", host)
}

var jsonPathRe = regexp.MustCompile(`^\$(\.[A-Za-z_][\w-]*|\[\d+\]|\[\*\])*$`)

// checkJSONPath accepts the supported JSONPath subset: $, .field, [n], [*].
func checkJSONPath(p string) error {
	if !jsonPathRe.MatchString(p) {
		return fmt.Errorf("unsupported JSONPath %q (supported: $.a.b, $.items[0].id, $.items[*].id)", p)
	}
	return nil
}
