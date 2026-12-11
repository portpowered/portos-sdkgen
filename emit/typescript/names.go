package typescript

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

var identRe = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// isIdent reports whether s can be used as a bare property key or member name.
func isIdent(s string) bool { return identRe.MatchString(s) }

// reservedWords cannot be used as binding names (const, function, class names).
var reservedWords = setOf(
	"await", "break", "case", "catch", "class", "const", "continue", "debugger", "default", "delete", "do",
	"else", "enum", "export", "extends", "false", "finally", "for", "function", "if", "implements", "import",
	"in", "instanceof", "interface", "let", "new", "null", "package", "private", "protected", "public",
	"return", "static", "super", "switch", "this", "throw", "true", "try", "typeof", "var", "void", "while",
	"with", "yield", "arguments", "eval", "undefined", "NaN", "Infinity",
)

// globalTypeNames are ECMAScript, TypeScript and fetch globals that an exported model
// must not shadow. A model with one of these names gets the suffix "Model" (Error -> ErrorModel).
var globalTypeNames = setOf(
	"AbortController", "AbortSignal", "Array", "ArrayBuffer", "AsyncIterable", "AsyncIterableIterator",
	"AsyncIterator", "Awaited", "BigInt", "Blob", "Boolean", "Capitalize", "DataView", "Date", "Error",
	"EvalError", "Exclude", "Extract", "File", "FormData", "Function", "Headers", "InstanceType", "Intl",
	"Iterable", "IterableIterator", "Iterator", "JSON", "Lowercase", "Map", "Math", "NonNullable", "Number",
	"Object", "Omit", "Parameters", "Partial", "Pick", "Promise", "PromiseLike", "PropertyKey", "Proxy",
	"RangeError", "Readonly", "ReadonlyArray", "ReadableStream", "Record", "ReferenceError", "Reflect",
	"RegExp", "Request", "Required", "Response", "ReturnType", "Set", "String", "Symbol", "SyntaxError",
	"ThisType", "TypeError", "URIError", "URL", "URLSearchParams", "Uncapitalize", "Uppercase", "WeakMap",
	"WeakRef", "WeakSet",
)

// runtimeNames are exported by the hand-written runtime from the package root; generated
// exports must not collide with them.
var runtimeNames = setOf(
	"ApiError", "AttributeLike", "AttributeSource", "EndpointFilter", "OAuthTokens", "QueryOptions", "ResourceIdParts",
	"endpointQuery", "getPath", "parseResourceId", "parseRetryAfter", "toAuthProvider", "AuthProvider", "CapabilityAttribute", "CapabilityMessage", "Clock",
	"ControlOptions", "ControlTarget", "FetchLike", "PortOS", "PortOSOptions", "PortosTimeoutError",
	"RefreshTokenAuth", "RefreshTokenAuthOptions", "RequestExecutor", "RequestOptions", "RequestSpec",
	"RetryOptions", "SDK_VERSION", "TokenProvider", "Transport", "TransportOptions", "UnknownVariant",
	"USER_AGENT", "attribute", "createTransport", "matchShape", "message", "paginate", "refreshTokenAuth",
	"staticToken", "systemClock", "withPath", "WaitOptions", "isFinalStatus",
)

func setOf(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// words splits s on every non-alphanumeric rune.
func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToLower(r[0])
	return string(r)
}

// pascal turns "endpoint-groups", "endpointGroups" or "Idempotency-Key" into "EndpointGroups"/"IdempotencyKey".
func pascal(s string) string {
	var b strings.Builder
	for _, w := range words(s) {
		b.WriteString(upperFirst(w))
	}
	out := b.String()
	if out == "" || unicode.IsDigit([]rune(out)[0]) {
		out = "X" + out
	}
	return out
}

// camel turns "turn-off" into "turnOff" and "Idempotency-Key" into "idempotencyKey".
func camel(s string) string {
	ws := words(s)
	var b strings.Builder
	for i, w := range ws {
		if i == 0 {
			b.WriteString(lowerFirst(w))
		} else {
			b.WriteString(upperFirst(w))
		}
	}
	out := b.String()
	if out == "" || unicode.IsDigit([]rune(out)[0]) {
		out = "_" + out
	}
	return out
}

// bindingName makes s safe as a const/function binding.
func bindingName(s string) string {
	if reservedWords[s] {
		return s + "_"
	}
	return s
}

// quote returns s as a single-quoted TypeScript string literal.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case ' ':
			b.WriteString(` `)
		case ' ':
			b.WriteString(` `)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// key renders a property key: bare when it is an identifier, quoted otherwise.
func key(s string) string {
	if isIdent(s) {
		return s
	}
	return quote(s)
}

// access renders a member access on obj.
func access(obj, prop string) string {
	if isIdent(prop) {
		return obj + "." + prop
	}
	return obj + "[" + quote(prop) + "]"
}

// literal renders a JSON-compatible Go value as a TypeScript literal with deterministic key order.
func literal(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return quote(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case json.Number:
		return x.String()
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = literal(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		ks := make([]string, 0, len(x))
		for k := range x {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		parts := make([]string, len(ks))
		for i, k := range ks {
			parts[i] = key(k) + ": " + literal(x[k])
		}
		if len(parts) == 0 {
			return "{}"
		}
		return "{ " + strings.Join(parts, ", ") + " }"
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// docLines renders a JSDoc block at the given indent; empty lines are dropped at the ends.
func docBlock(indent string, lines []string) string {
	var all []string
	for _, l := range lines {
		for _, s := range strings.Split(strings.TrimRight(l, "\n"), "\n") {
			all = append(all, strings.TrimRight(strings.ReplaceAll(s, "*/", `*\/`), " \t"))
		}
	}
	for len(all) > 0 && all[0] == "" {
		all = all[1:]
	}
	for len(all) > 0 && all[len(all)-1] == "" {
		all = all[:len(all)-1]
	}
	if len(all) == 0 {
		return ""
	}
	if len(all) == 1 {
		return indent + "/** " + all[0] + " */\n"
	}
	var b strings.Builder
	b.WriteString(indent + "/**\n")
	for _, l := range all {
		if l == "" {
			b.WriteString(indent + " *\n")
		} else {
			b.WriteString(indent + " * " + l + "\n")
		}
	}
	b.WriteString(indent + " */\n")
	return b.String()
}

// paragraphs joins non-empty blocks with a blank line between them.
func paragraphs(blocks ...string) []string {
	var out []string
	for _, b := range blocks {
		if strings.TrimSpace(b) == "" {
			continue
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, strings.TrimSpace(b))
	}
	return out
}

// compareVersions orders dotted numeric versions ("1.10" > "1.9"); non-numeric parts compare as strings.
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y string
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		xi, errX := strconv.Atoi(x)
		yi, errY := strconv.Atoi(y)
		if errX == nil && errY == nil {
			if xi != yi {
				if xi < yi {
					return -1
				}
				return 1
			}
			continue
		}
		if c := strings.Compare(x, y); c != 0 {
			return c
		}
	}
	return 0
}
