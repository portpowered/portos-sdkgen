package rust

import (
	"fmt"
	"strings"
	"unicode"
)

// Naming rules (stable; the crate README documents them):
//   - Types keep the IR's PascalCase name. A name that would shadow a Rust prelude or
//     serde item gets the suffix "Model" (String -> StringModel).
//   - Fields, parameters, operation methods and capability builders are snake_case of
//     the wire name ("nextToken" -> next_token, "turn-off" -> turn_off,
//     "enumerateEndpoints" -> enumerate_endpoints). Rust keywords use raw identifiers
//     (r#type); self, Self, super and crate get a trailing underscore.
//   - Enum variants are PascalCase of the wire value ("FIRE_FORGET" -> FireForget).
//   - Collisions after conversion get a numeric suffix in IR order (_2, _3, ...).

// atomicWords are mixed-case words kept whole when splitting identifiers.
var atomicWords = []string{"OAuth", "oAuth", "DPoP", "iOS"}

// words splits an identifier into lower-case words on separators, case changes and
// letter/digit boundaries that follow an upper-case run.
func words(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		if w := atomicAt(rs, i); w != "" {
			flush()
			out = append(out, strings.ToLower(w))
			i += len([]rune(w)) - 1
			continue
		}
		r := rs[i]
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
	return out
}

func atomicAt(rs []rune, i int) string {
	for _, w := range atomicWords {
		wr := []rune(w)
		if i+len(wr) > len(rs) || string(rs[i:i+len(wr)]) != w {
			continue
		}
		// Only at a word start, and not followed by a lower-case letter (OAuthx).
		if i+len(wr) < len(rs) && unicode.IsLower(rs[i+len(wr)]) {
			continue
		}
		return w
	}
	return ""
}

func snake(s string) string {
	w := words(s)
	if len(w) == 0 {
		return "value"
	}
	out := strings.Join(w, "_")
	if unicode.IsDigit([]rune(out)[0]) {
		out = "n" + out
	}
	return out
}

func pascal(s string) string {
	var b strings.Builder
	for _, w := range words(s) {
		rs := []rune(w)
		b.WriteRune(unicode.ToUpper(rs[0]))
		b.WriteString(string(rs[1:]))
	}
	out := b.String()
	if out == "" {
		return "Empty"
	}
	if unicode.IsDigit([]rune(out)[0]) {
		out = "V" + out
	}
	return out
}

func screaming(s string) string {
	return strings.ToUpper(snake(s))
}

var rustKeywords = map[string]bool{
	"as": true, "async": true, "await": true, "break": true, "const": true, "continue": true, "dyn": true,
	"else": true, "enum": true, "extern": true, "false": true, "fn": true, "for": true, "gen": true, "if": true,
	"impl": true, "in": true, "let": true, "loop": true, "match": true, "mod": true, "move": true, "mut": true,
	"pub": true, "ref": true, "return": true, "static": true, "struct": true, "trait": true, "true": true,
	"type": true, "unsafe": true, "use": true, "where": true, "while": true, "abstract": true, "become": true,
	"box": true, "do": true, "final": true, "macro": true, "override": true, "priv": true, "typeof": true,
	"unsized": true, "virtual": true, "yield": true, "try": true,
}

// ident makes a snake_case value identifier safe.
func ident(s string) string {
	switch s {
	case "self", "super", "crate", "_":
		return s + "_"
	}
	if rustKeywords[s] {
		return "r#" + s
	}
	return s
}

// reservedTypeNames shadow prelude, std or serde items the generated code uses unqualified.
var reservedTypeNames = map[string]bool{
	"Option": true, "Result": true, "String": true, "Vec": true, "Box": true, "Some": true, "None": true,
	"Ok": true, "Err": true, "Self": true, "Default": true, "Clone": true, "Copy": true, "Debug": true,
	"PartialEq": true, "Eq": true, "Send": true, "Sync": true, "Sized": true, "Drop": true, "Fn": true,
	"FnMut": true, "FnOnce": true, "Iterator": true, "Into": true, "From": true, "ToString": true,
	"ToOwned": true, "AsRef": true, "AsMut": true, "Serialize": true, "Deserialize": true,
}

func typeName(irName string) string {
	n := irName
	if !isPascalIdent(n) {
		n = pascal(n)
	}
	if reservedTypeNames[n] {
		n += "Model"
	}
	return n
}

func isPascalIdent(s string) bool {
	if s == "" || !unicode.IsUpper([]rune(s)[0]) {
		return false
	}
	for _, r := range s {
		if !(r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))) {
			return false
		}
	}
	return true
}

// uniquer hands out names, suffixing repeats with _2, _3, ... (or 2, 3 for PascalCase).
type uniquer struct {
	seen map[string]bool
	sep  string
}

func newUniquer(sep string, reserved ...string) *uniquer {
	u := &uniquer{seen: map[string]bool{}, sep: sep}
	for _, r := range reserved {
		u.seen[r] = true
	}
	return u
}

func (u *uniquer) name(base string) string {
	n := base
	for i := 2; u.seen[n]; i++ {
		n = fmt.Sprintf("%s%s%d", base, u.sep, i)
	}
	u.seen[n] = true
	return n
}
