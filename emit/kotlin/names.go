package kotlin

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func isIdent(s string) bool { return identRe.MatchString(s) }

// hardKeywords cannot be used as Kotlin identifiers without backticks.
var hardKeywords = setOf(
	"as", "break", "class", "continue", "do", "else", "false", "for", "fun", "if", "in", "interface", "is",
	"null", "object", "package", "return", "super", "this", "throw", "true", "try", "typealias", "typeof",
	"val", "var", "when", "while",
)

// reservedTypeNames are Kotlin default imports, names the generated files import explicitly and
// runtime names. A model with one of these names gets the suffix "Model" (Error -> ErrorModel), so
// it never shadows a type the generated code or SDK users rely on.
var reservedTypeNames = setOf(
	// kotlin.* / kotlin.collections.* / java.lang.* names generated code and users rely on.
	"Any", "Annotation", "Array", "Boolean", "Byte", "Char", "CharSequence", "Collection", "Comparable",
	"Deprecated", "Double", "Enum", "Error", "Exception", "Float", "Function", "Int", "Iterable", "Iterator",
	"Lazy", "List", "Long", "Map", "MutableList", "MutableMap", "MutableSet", "Nothing", "Number", "Object",
	"OptIn", "Pair", "Result", "Sequence", "Set", "Short", "String", "Suppress", "Throwable", "Triple", "Unit",
	"Override", "Class", "System", "Thread", "Runtime", "Process", "Math", "Character", "Integer", "Void",
	"JvmInline", "JvmName", "JvmStatic", "Duration",
	// kotlinx imports in generated files.
	"Serializable", "SerialName", "KSerializer", "Json", "JsonElement", "JsonObject", "JsonArray",
	"JsonPrimitive", "JsonNull", "Flow", "Transient",
	// runtime names in the root package that generated files import.
	"ApiException", "CapabilityAttribute", "CapabilityInterface", "CapabilityMessage", "CapabilityMessageInfo",
	"HttpResult", "OpenUnionSerializer", "PortOS", "PortosJson", "QueryParam", "RequestExecutor",
	"RequestOptions", "RequestSpec", "BodyType", "ResponseKind", "ContractServer", "UnionSupport",
	"EncodeDefault", "ExperimentalSerializationApi",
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

// pascal turns "endpoint-groups" or "endpointGroups" into "EndpointGroups".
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

// camel turns "turn-off" into "turnOff", "device_type" into "deviceType" and "Idempotency-Key" into
// "idempotencyKey". An all-caps first word is lower-cased whole ("ETag" stays "eTag", "ID" -> "id").
func camel(s string) string {
	ws := words(s)
	var b strings.Builder
	for i, w := range ws {
		if i == 0 {
			if strings.ToUpper(w) == w {
				b.WriteString(strings.ToLower(w))
			} else {
				b.WriteString(lowerFirst(w))
			}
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

// screaming turns an enum value into an UPPER_SNAKE constant name: "turn-on" -> TURN_ON,
// "rate.limited" -> RATE_LIMITED, "camelCase" -> CAMEL_CASE, "ON" -> ON.
func screaming(s string) string {
	var parts []string
	for _, w := range words(s) {
		rs := []rune(w)
		start := 0
		for i := 1; i < len(rs); i++ {
			prev, cur := rs[i-1], rs[i]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if (unicode.IsLower(prev) || unicode.IsDigit(prev)) && unicode.IsUpper(cur) ||
				unicode.IsUpper(prev) && unicode.IsUpper(cur) && nextLower {
				parts = append(parts, string(rs[start:i]))
				start = i
			}
		}
		parts = append(parts, string(rs[start:]))
	}
	out := strings.ToUpper(strings.Join(parts, "_"))
	if out == "" {
		return "EMPTY"
	}
	if unicode.IsDigit([]rune(out)[0]) {
		out = "V_" + out
	}
	return out
}

// ident escapes a hard keyword with backticks.
func ident(s string) string {
	if hardKeywords[s] {
		return "`" + s + "`"
	}
	return s
}

// uniquer hands out names, suffixing 2, 3, ... on collisions.
type uniquer struct{ used map[string]bool }

func newUniquer(reserved ...string) *uniquer {
	u := &uniquer{used: map[string]bool{}}
	for _, r := range reserved {
		u.used[r] = true
	}
	return u
}

func (u *uniquer) name(base string) string {
	n := base
	for i := 2; u.used[n]; i++ {
		n = fmt.Sprintf("%s%d", base, i)
	}
	u.used[n] = true
	return n
}

// str returns s as a Kotlin string literal.
func str(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '$':
			b.WriteString(`\$`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x2028 || r == 0x2029 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// jsonText renders a JSON-compatible value deterministically (for docs).
func jsonText(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		b, _ := json.Marshal(x)
		return string(b)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case map[string]any:
		ks := make([]string, 0, len(x))
		for k := range x {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		parts := make([]string, len(ks))
		for i, k := range ks {
			parts[i] = jsonText(k) + ":" + jsonText(x[k])
		}
		return "{" + strings.Join(parts, ",") + "}"
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = jsonText(e)
		}
		return "[" + strings.Join(parts, ",") + "]"
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// docBlock renders a KDoc block at the given indent; blank lines at the ends are dropped.
func docBlock(indent string, lines []string) string {
	var all []string
	for _, l := range lines {
		for _, s := range strings.Split(strings.TrimRight(l, "\n"), "\n") {
			s = strings.ReplaceAll(s, "*/", `*&#47;`)
			s = strings.ReplaceAll(s, "/*", `/&#42;`)
			all = append(all, strings.TrimRight(s, " \t"))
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

// compareVersions orders dotted numeric versions ("1.10" > "1.9").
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

// versionSuffix turns "1.0" into "V1_0".
func versionSuffix(v string) string {
	return "V" + strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return '_'
	}, v)
}
