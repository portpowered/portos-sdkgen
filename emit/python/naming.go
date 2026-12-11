package python

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

// pyKeywords are Python 3.10+ hard keywords plus soft keywords and names that would
// break generated code if used as identifiers.
var pyKeywords = map[string]bool{
	"False": true, "None": true, "True": true, "and": true, "as": true, "assert": true,
	"async": true, "await": true, "break": true, "class": true, "continue": true, "def": true,
	"del": true, "elif": true, "else": true, "except": true, "finally": true, "for": true,
	"from": true, "global": true, "if": true, "import": true, "in": true, "is": true,
	"lambda": true, "nonlocal": true, "not": true, "or": true, "pass": true, "raise": true,
	"return": true, "try": true, "while": true, "with": true, "yield": true,
}

// fieldReserved are attribute names a pydantic model field must not take: BaseModel
// members (shadowing warns or breaks) and the builtin type names the generated
// annotations use (a field named "str" would shadow str while pydantic evaluates
// the class's annotations).
var fieldReserved = map[string]bool{
	"str": true, "int": true, "float": true, "bool": true, "bytes": true, "list": true, "dict": true,
	"copy": true, "json": true, "schema": true, "schema_json": true, "construct": true,
	"validate": true, "parse_obj": true, "parse_raw": true, "parse_file": true, "from_orm": true,
	"update_forward_refs": true, "fields": true, "model_config": true, "model_fields": true,
	"model_computed_fields": true, "model_extra": true, "model_fields_set": true,
	"model_construct": true, "model_copy": true, "model_dump": true, "model_dump_json": true,
	"model_json_schema": true, "model_parametrized_name": true, "model_post_init": true,
	"model_rebuild": true, "model_validate": true, "model_validate_json": true,
	"model_validate_strings": true, "self": true,
}

// acronymFixes keep well-known mixed-case words together before splitting camelCase.
var acronymFixes = []struct{ from, to string }{
	{"OAuth", "Oauth"},
	{"ETag", "Etag"},
}

// words splits an identifier or wire name into lower-case words:
// "enumerateEndpoints" -> [enumerate endpoints], "auth-token" -> [auth token],
// "getOAuthClient" -> [get oauth client], "HTTPServer" -> [http server], "pm2_5" -> [pm2 5].
func words(s string) []string {
	if strings.HasPrefix(s, "oAuth") {
		s = "oauth" + s[len("oAuth"):]
	}
	for _, f := range acronymFixes {
		s = strings.ReplaceAll(s, f.from, f.to)
	}
	rs := []rune(s)
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if unicode.IsUpper(r) && len(cur) > 0 {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return out
}

// snake converts a wire name or operationId to a snake_case Python identifier
// (not yet checked against keywords).
func snake(s string) string {
	w := words(s)
	if len(w) == 0 {
		return "value"
	}
	id := strings.Join(w, "_")
	if unicode.IsDigit(rune(id[0])) {
		id = "n" + id
	}
	return id
}

// upperSnake converts an enum value or operationId to an UPPER_SNAKE constant name.
func upperSnake(s string) string {
	if strings.ToUpper(s) == s {
		// Already upper case ("PARTS_PER_MILLION_2_5", "2X"): keep the words as written.
		s = strings.ToLower(s)
	}
	w := words(s)
	if len(w) == 0 {
		return "EMPTY"
	}
	id := strings.ToUpper(strings.Join(w, "_"))
	if unicode.IsDigit(rune(id[0])) {
		id = "V_" + id
	}
	return id
}

// pascal converts a slug to PascalCase: "endpointGroups" -> "EndpointGroups".
func pascal(s string) string {
	var b strings.Builder
	for _, w := range words(s) {
		b.WriteString(strings.ToUpper(w[:1]) + w[1:])
	}
	if b.Len() == 0 {
		return "X"
	}
	return b.String()
}

// safeIdent appends "_" to identifiers that are Python keywords or otherwise reserved.
// typeIdent maps an IR type name to a Python class name: characters outside [A-Za-z0-9_]
// become "_" (e.g. "Configuration-2" -> "Configuration_2"), and a leading digit gets "_".
func typeIdent(name string) string {
	var b strings.Builder
	for i, r := range name {
		switch {
		case r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			if i == 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func safeIdent(id string, reserved map[string]bool) string {
	for pyKeywords[id] || reserved[id] {
		id += "_"
	}
	return id
}

// uniquer hands out identifiers that do not collide with each other.
type uniquer map[string]bool

func (u uniquer) take(id string) string {
	base := id
	for n := 2; u[id]; n++ {
		id = fmt.Sprintf("%s_%d", base, n)
	}
	u[id] = true
	return id
}

// pyStr renders s as a Python string literal (JSON string syntax is valid Python).
func pyStr(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimRight(buf.String(), "\n")
}

// pyLiteral renders a JSON scalar (enum value or default) as a Python literal.
func pyLiteral(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case string:
		return pyStr(x)
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x))
		}
		return fmt.Sprintf("%v", x)
	case json.Number:
		return x.String()
	case int:
		return fmt.Sprintf("%d", x)
	case int64:
		return fmt.Sprintf("%d", x)
	default:
		b, _ := json.Marshal(x)
		return pyStr(string(b))
	}
}

// docstring renders text as an indented Python docstring, or "" when text is empty.
func docstring(indent, text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return ""
	}
	text = strings.ReplaceAll(text, `\`, `\\`)
	text = strings.ReplaceAll(text, `"""`, `\"\"\"`)
	if strings.HasSuffix(text, `"`) {
		text += " "
	}
	lines := strings.Split(text, "\n")
	var b strings.Builder
	b.WriteString(indent + `"""`)
	for i, l := range lines {
		if i > 0 {
			b.WriteString("\n")
			if strings.TrimSpace(l) != "" {
				b.WriteString(indent)
			}
		}
		b.WriteString(strings.TrimRight(l, " \t"))
	}
	if len(lines) > 1 {
		b.WriteString("\n" + indent)
	}
	b.WriteString(`"""` + "\n")
	return b.String()
}
