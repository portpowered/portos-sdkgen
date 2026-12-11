package golang

import (
	"fmt"
	"go/token"
	"sort"
	"strings"
	"unicode"
)

// Naming rules (stable; changing them is a breaking change for SDK users):
//
//   - Wire names (JSON properties, parameters, enum values) become Go identifiers by splitting on
//     non-alphanumerics and on case changes, title-casing each word and spelling the common
//     initialisms in upper case (ID, URL, HTTP, OAuth, ...): "ownerId" -> OwnerID,
//     "auth-token" -> AuthToken, "created_at" -> CreatedAt.
//   - IR type names are already unique PascalCase names and are kept as they are.
//   - Each Operation.Group becomes one service, client.<Group> (Pascal of the group slug), of type
//     <Group>Service.
//   - Method name within its group: the operationId in PascalCase with the group's noun removed. The
//     noun candidates are every trailing word run of the group name, plural and singular, longest
//     first ("endpointSimulators" tries EndpointSimulators, EndpointSimulator, Simulators,
//     Simulator). The first candidate found at a word boundary of the operationId is cut once:
//     enumerateEndpoints -> Enumerate, endpointQuery -> Query, addEndpointGroupMembers -> AddMembers,
//     upsertSimulator -> Upsert. If the cut leaves nothing, or two operations of a group would get the
//     same name, those operations keep their full PascalCase operationId.
//   - Parameters struct: <OperationID Pascal>Params. Paginated operations also get <Method>All, an
//     iter.Seq2 over the items of every page.
//   - Capability interface packages: the interface name lower-cased without separators
//     ("air-quality-sensor" -> airqualitysensor); a message builder is the message name in Pascal
//     (TurnOff), an attribute decoder Decode<Attribute>.

var initialisms = map[string]string{
	"api": "API", "id": "ID", "ids": "IDs", "url": "URL", "uri": "URI", "uuid": "UUID",
	"http": "HTTP", "https": "HTTPS", "json": "JSON", "jwt": "JWT", "jwks": "JWKS",
	"oauth": "OAuth", "ip": "IP", "tcp": "TCP", "udp": "UDP", "html": "HTML", "xml": "XML",
	"sql": "SQL", "ttl": "TTL", "tls": "TLS", "ssh": "SSH", "mcp": "MCP", "dcr": "DCR",
	"dpop": "DPoP", "rtsp": "RTSP", "tv": "TV", "acl": "ACL", "sdk": "SDK", "cpu": "CPU",
	"ui": "UI", "db": "DB", "ssid": "SSID", "qr": "QR", "pkce": "PKCE", "jwk": "JWK",
}

// splitWords splits a wire name into words on non-alphanumerics and case changes.
func splitWords(s string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, string(cur))
			cur = cur[:0]
		}
	}
	rs := []rune(s)
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(cur) > 0 && unicode.IsUpper(r) {
			prev := cur[len(cur)-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	// "MCPOAuth" splits as MCPO + Auth; give the O back to OAuth.
	for i := 0; i+1 < len(words); i++ {
		w := words[i]
		if len(w) > 1 && strings.HasSuffix(w, "O") && strings.ToUpper(w) == w && strings.HasPrefix(words[i+1], "Auth") {
			words[i], words[i+1] = w[:len(w)-1], "O"+words[i+1]
		}
	}
	return words
}

func titleWord(w string) string {
	if v, ok := initialisms[strings.ToLower(w)]; ok {
		return v
	}
	rs := []rune(w)
	allUpper := true
	for _, r := range rs {
		if unicode.IsLower(r) {
			allUpper = false
			break
		}
	}
	if allUpper {
		rs = []rune(strings.ToLower(w))
	}
	rs[0] = unicode.ToUpper(rs[0])
	return string(rs)
}

// pascal converts a wire name to an exported Go identifier. It returns "" for names without
// letters or digits.
func pascal(s string) string {
	out := pascalWords(s)
	if out != "" && unicode.IsDigit([]rune(out)[0]) {
		out = "X" + out
	}
	return out
}

// pascalWords title-cases and joins the words of s, without making it a valid identifier.
func pascalWords(s string) string {
	var b strings.Builder
	for _, w := range splitWords(s) {
		b.WriteString(titleWord(w))
	}
	return b.String()
}

// lowerIdent converts a name to an unexported Go identifier (used for locals).
func lowerIdent(s string) string {
	p := pascal(s)
	if p == "" {
		return "v"
	}
	words := splitWords(p)
	first := strings.ToLower(words[0])
	out := first + strings.TrimPrefix(p, words[0])
	if token.IsKeyword(out) {
		out += "_"
	}
	return out
}

// typeName returns the Go name of an IR type name.
func typeName(name string) string {
	n := name
	if !token.IsIdentifier(n) || !token.IsExported(n) {
		n = pascal(n)
	}
	if reservedModelNames[n] {
		n += "Model"
	}
	return n
}

// reservedModelNames are identifiers the models package defines itself.
var reservedModelNames = map[string]bool{"Opt": true, "Some": true, "Null": true}

// packageName converts a capability interface name to a Go package name.
func packageName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" || unicode.IsDigit([]rune(out)[0]) {
		out = "cap" + out
	}
	if token.IsKeyword(out) || out == "capabilities" || out == "models" {
		out += "cap"
	}
	return out
}

// idents hands out unique identifiers within one scope.
type idents map[string]bool

func (s idents) unique(name string) string {
	if !s[name] {
		s[name] = true
		return name
	}
	for i := 2; ; i++ {
		n := fmt.Sprintf("%s%d", name, i)
		if !s[n] {
			s[n] = true
			return n
		}
	}
}

func singular(w string) string {
	switch {
	case strings.HasSuffix(w, "ies") && len(w) > 3:
		return w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "sses"), strings.HasSuffix(w, "xes"):
		return w[:len(w)-2]
	case strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && len(w) > 1:
		return w[:len(w)-1]
	}
	return w
}

// groupNouns lists the noun candidates of a group, longest first.
func groupNouns(group string) [][]string {
	words := splitWords(group)
	var out [][]string
	for i := range words {
		tail := append([]string(nil), words[i:]...)
		out = append(out, tail)
		last := tail[len(tail)-1]
		if s := singular(last); s != last {
			sing := append(append([]string(nil), tail[:len(tail)-1]...), s)
			out = append(out, sing)
		}
	}
	return out
}

// shortMethodName applies the noun-cutting rule to one operationId.
func shortMethodName(group, operationID string) string {
	opWords := splitWords(operationID)
	lower := make([]string, len(opWords))
	for i, w := range opWords {
		lower[i] = strings.ToLower(w)
	}
	for _, noun := range groupNouns(group) {
		n := len(noun)
		for i := 0; i+n <= len(opWords); i++ {
			match := true
			for j := 0; j < n; j++ {
				if lower[i+j] != strings.ToLower(noun[j]) {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			rest := append(append([]string(nil), opWords[:i]...), opWords[i+n:]...)
			if len(rest) == 0 {
				return pascal(operationID)
			}
			var b strings.Builder
			for _, w := range rest {
				b.WriteString(titleWord(w))
			}
			return b.String()
		}
	}
	return pascal(operationID)
}

// methodNames returns the method name of every operationId of one group.
func methodNames(group string, operationIDs []string) map[string]string {
	short := map[string]string{}
	count := map[string]int{}
	for _, id := range operationIDs {
		s := shortMethodName(group, id)
		short[id] = s
		count[s]++
	}
	out := map[string]string{}
	used := idents{}
	ids := append([]string(nil), operationIDs...)
	sort.Strings(ids)
	for _, id := range ids {
		name := short[id]
		if count[name] > 1 {
			name = pascal(id)
		}
		out[id] = used.unique(name)
	}
	return out
}

// comment renders text as // comment lines with the given indent.
func comment(text, indent string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	var b strings.Builder
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line == "" {
			b.WriteString(indent + "//\n")
			continue
		}
		b.WriteString(indent + "// " + line + "\n")
	}
	return b.String()
}

// docComment renders a Go doc comment that starts with the identifier.
func docComment(ident, text, indent string, deprecated bool) string {
	text = strings.TrimSpace(text)
	var out string
	if text == "" {
		out = comment(ident+" is generated from the Port OS contract.", indent)
	} else {
		out = comment(ident+": "+text, indent)
	}
	if deprecated {
		out += indent + "//\n" + indent + "// Deprecated: the Port OS contract marks this as deprecated.\n"
	}
	return out
}
