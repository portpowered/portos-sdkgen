package swift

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

// isIdent reports whether s is a plain Swift identifier (ASCII).
func isIdent(s string) bool { return identRe.MatchString(s) }

// keywords must be escaped with backticks when declared as members (`default`, `protocol`).
var keywords = setOf(
	"associatedtype", "class", "deinit", "enum", "extension", "fileprivate", "func", "import", "init", "inout",
	"internal", "let", "open", "operator", "private", "precedencegroup", "protocol", "public", "rethrows",
	"static", "struct", "subscript", "typealias", "var", "break", "case", "catch", "continue", "default",
	"defer", "do", "else", "fallthrough", "for", "guard", "if", "in", "repeat", "return", "throw", "switch",
	"where", "while", "as", "false", "is", "nil", "super", "throws", "true", "try", "await", "async",
	"some", "any", "Any", "consume", "borrowing", "consuming", "copy", "discard", "each", "macro", "package",
)

// memberReserved cannot be used as member names even with backticks, or would clash with
// protocol requirements of the generated types; they get a trailing underscore.
var memberReserved = setOf("self", "Self", "Type", "Protocol", "init", "deinit", "subscript", "hashValue", "_")

// enumReserved are the members of the open-enum protocols a known value must not shadow.
var enumReserved = setOf("rawValue", "description", "knownValues", "debugDescription")

// globalReserved are global names a generated capability constant must not take (Swift keywords
// and standard-library free functions it would shadow); they get a trailing underscore.
var globalReserved = setOf("print", "min", "max", "abs", "zip", "stride", "sequence", "swap", "assert",
	"precondition", "fatalError", "debugPrint", "dump", "type", "readLine", "repeatElement", "numericCast",
	// free functions of the hand-written runtime
	"entityTag", "header", "isFinalStatus", "parseRetryAfter", "secureRandomBytes", "setHeader", "withETag")

// systemTypeNames are Swift standard-library and Foundation types a generated model must not
// shadow inside the PortOS module. A model with one of these names gets the suffix "Model"
// (Error -> ErrorModel).
var systemTypeNames = setOf(
	"Any", "AnyObject", "Array", "AsyncSequence", "AsyncStream", "AsyncThrowingStream", "Bool", "Bundle",
	"Calendar", "Character", "Codable", "CodingKey", "CodingKeys", "Collection", "Comparable", "Data", "Date",
	"Decimal", "Decodable", "Decoder", "Dictionary", "Double", "Duration", "Encodable", "Encoder", "Equatable",
	"Error", "Float", "Hashable", "Hasher", "Host", "Identifiable", "Int", "Int32", "Int64", "JSONDecoder",
	"JSONEncoder", "Locale", "Measurement", "Mirror", "Never", "Notification", "NSObject", "Operation",
	"Optional", "Port", "Process", "Protocol", "Range", "Result", "Selector", "Self", "Sendable", "Sequence",
	"Set", "Stream", "String", "Substring", "Task", "Thread", "TimeInterval", "TimeZone", "Timer", "Type",
	"UInt", "URL", "URLComponents", "URLError", "URLQueryItem", "URLRequest", "URLResponse", "URLSession",
	"UUID", "Unit", "Void", "XCTest", "FoundationNetworking", "Foundation", "PortOS",
)

// runtimeNames are declared by the hand-written runtime in the PortOS module; generated
// declarations must not collide with them. Keep in sync with portos-swift/Sources/PortOS.
var runtimeNames = setOf(
	"APIError", "AccessToken", "AnyEncodable", "AuthMode", "AuthorizationRequest", "Base64URL",
	"CapabilityAttribute", "CapabilityInterface", "CapabilityMessage", "CapabilityMessageHeader",
	"CapabilityMessageInfo", "ControlTarget", "CredentialProvider", "DPoP", "DPoPKey", "DPoPNonceStore",
	"DeviceAuthorization", "EndpointFilter", "FormEncoding", "HTTPRequest", "HTTPResponse", "HTTPTransport",
	"Indirect", "JSONCoding", "JSONValue", "OpenIntEnum", "OpenStringEnum", "P256DPoPKey", "PageSequence",
	"PortOSAuth", "PortOSClient", "PortOSClock", "PortOSConfiguration", "PortOSError", "PortOSHooks",
	"PortOSVersion", "QueryParam", "RefreshingCredential", "RequestBody", "RequestExecutor", "RequestInfo",
	"RequestOptions", "RequestSpec", "ResourceIDParts", "ResponseInfo", "RetryPolicy", "SHA256Digest",
	"StaticTokenCredential", "SystemClock", "Throttle", "ThrottlePolicy", "TokenProviderCredential", "TokenSet",
	"TokenType", "Transport", "URLSessionTransport",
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

// allUpper reports whether every letter of w is upper case (digits allowed).
func allUpper(w string) bool {
	hasLetter := false
	for _, r := range w {
		if unicode.IsLetter(r) {
			hasLetter = true
			if !unicode.IsUpper(r) {
				return false
			}
		}
	}
	return hasLetter
}

// lowerLeading lower-cases the leading upper-case run of w, keeping the last capital of an
// acronym that starts the next word: "URLPath" -> "urlPath", "ID" -> "id", "ownerId" -> "ownerId".
func lowerLeading(w string) string {
	r := []rune(w)
	n := 0
	for n < len(r) && unicode.IsUpper(r[n]) {
		n++
	}
	if n == 0 {
		return w
	}
	if n > 1 && n < len(r) && unicode.IsLower(r[n]) {
		n--
	}
	for i := 0; i < n; i++ {
		r[i] = unicode.ToLower(r[i])
	}
	return string(r)
}

// pascal turns "endpoint-groups", "endpointGroups" or "LIGHT_BULB" into "EndpointGroups"/"LightBulb".
func pascal(s string) string {
	var b strings.Builder
	for _, w := range words(s) {
		if allUpper(w) && len(w) > 1 {
			w = strings.ToLower(w)
		}
		b.WriteString(upperFirst(w))
	}
	out := b.String()
	if out == "" || unicode.IsDigit([]rune(out)[0]) {
		out = "X" + out
	}
	return out
}

// camel turns "turn-off" into "turnOff", "LIGHT_BULB" into "lightBulb", "device_type" into
// "deviceType" and "Idempotency-Key" into "idempotencyKey". A leading digit gets "_".
func camel(s string) string {
	ws := words(s)
	var b strings.Builder
	for i, w := range ws {
		if allUpper(w) {
			w = strings.ToLower(w)
		}
		if i == 0 {
			b.WriteString(lowerLeading(w))
		} else {
			b.WriteString(upperFirst(w))
		}
	}
	out := b.String()
	if out == "" {
		return "empty"
	}
	if unicode.IsDigit([]rune(out)[0]) {
		out = "_" + out
	}
	return out
}

// member renders a declared member name: keywords in backticks, reserved names with "_".
func member(s string) string {
	if memberReserved[s] {
		return s + "_"
	}
	if keywords[s] {
		return "`" + s + "`"
	}
	return s
}

// enumMember renders a declared static member name of an open enum.
func enumMember(s string) string {
	if enumReserved[s] {
		return s + "_"
	}
	return member(s)
}

// bare strips backticks from a declared member name (for use after a dot or in labels).
func bare(s string) string { return strings.Trim(s, "`") }

// quote returns s as a Swift string literal.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x2028 || r == 0x2029 {
				fmt.Fprintf(&b, `\u{%x}`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// literal renders a JSON-compatible Go value for documentation, with deterministic key order.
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
	case map[string]any:
		ks := make([]string, 0, len(x))
		for k := range x {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		parts := make([]string, len(ks))
		for i, k := range ks {
			parts[i] = quote(k) + ": " + literal(x[k])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = literal(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// docBlock renders /// documentation lines at the given indent; blank lines at the ends are dropped.
func docBlock(indent string, lines []string) string {
	var all []string
	for _, l := range lines {
		for _, s := range strings.Split(strings.TrimRight(l, "\n"), "\n") {
			all = append(all, strings.TrimRight(s, " \t\r"))
		}
	}
	for len(all) > 0 && all[0] == "" {
		all = all[1:]
	}
	for len(all) > 0 && all[len(all)-1] == "" {
		all = all[:len(all)-1]
	}
	var b strings.Builder
	for _, l := range all {
		if l == "" {
			b.WriteString(indent + "///\n")
		} else {
			b.WriteString(indent + "/// " + l + "\n")
		}
	}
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

// versionSuffix turns "1.0" into "V1_0".
func versionSuffix(v string) string {
	return "V" + strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return '_'
	}, v)
}
