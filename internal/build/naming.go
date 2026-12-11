package build

import (
	"strconv"
	"strings"
	"unicode"
)

// Naming rules (BuildNaming). Every anonymous object, enum, union or alias schema gets a
// PascalCase name derived only from its location, so the same contract always yields the
// same names:
//
//	component schema X                  -> X (first letter upper-cased)
//	property f of a type named P        -> P + Pascal(f)
//	array items of a schema named H     -> H + "Item"
//	map values of a schema named H      -> H + "Value"
//	allOf member of a schema named H    -> H (members are flattened into H)
//	oneOf/anyOf variant i of union U    -> U + Pascal(tag) when the variant has a single-valued
//	                                       tag property (the discriminator, else a property every
//	                                       object variant has), else U + Pascal(title), else U + "Option<i+1>"
//	operation request body              -> Pascal(operationId) + "Request"
//	operation first 2xx response        -> Pascal(operationId) + "Response"
//	operation other response            -> Pascal(operationId) + Pascal(status) + "Response"
//	operation parameter p               -> Pascal(operationId) + Pascal(p)
//	component parameter X               -> Pascal(X)
//	capability message payload          -> the OpenAPI component that carries the same
//	                                       x-namespace/x-name/x-version (x-type message), else
//	                                       Pascal(interface) + Pascal(message) + "Message"
//	capability attribute                -> Pascal(interface) + Pascal(attribute) + "Attribute"
//	capability configuration            -> Pascal(interface) + "Configuration"
//
// Component names are reserved first. When a derived name is already taken by another
// location, the builder appends the smallest integer suffix (2, 3, ...) that makes it unique;
// locations are visited in a fixed order, so suffixes are deterministic.

// pascal turns a wire name into PascalCase: "air-quality-sensor" -> "AirQualitySensor",
// "client_id" -> "ClientId", "ROBOROCK_PIN" -> "RoborockPin", "nextToken" -> "NextToken".
func pascal(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	var b strings.Builder
	for _, p := range parts {
		if isAllUpper(p) && len(p) > 1 {
			p = strings.ToLower(p)
		}
		rs := []rune(p)
		rs[0] = unicode.ToUpper(rs[0])
		b.WriteString(string(rs))
	}
	out := b.String()
	if out == "" {
		return "X"
	}
	if unicode.IsDigit([]rune(out)[0]) {
		out = "V" + out
	}
	return out
}

func isAllUpper(s string) bool {
	hasLetter := false
	for _, r := range s {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsLetter(r) {
			hasLetter = true
		}
	}
	return hasLetter
}

// upperFirst upper-cases only the first letter (component names keep their spelling).
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	rs := []rune(s)
	rs[0] = unicode.ToUpper(rs[0])
	return string(rs)
}

// lowerCamel turns a tag into a group slug: "Endpoint Groups" -> "endpointGroups",
// "OAuth flows" -> "oauthFlows".
func lowerCamel(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	var b strings.Builder
	for i, p := range parts {
		if i == 0 {
			b.WriteString(strings.ToLower(p))
			continue
		}
		b.WriteString(pascal(p))
	}
	return b.String()
}

// names hands out unique type names.
type names struct {
	owner map[string]string // name -> source that owns it
}

func newNames() *names { return &names{owner: map[string]string{}} }

// claim returns a unique name for source, starting from hint.
func (n *names) claim(hint, source string) string {
	if o, ok := n.owner[hint]; !ok || o == source {
		n.owner[hint] = source
		return hint
	}
	for i := 2; ; i++ {
		c := hint + strconv.Itoa(i)
		if o, ok := n.owner[c]; !ok || o == source {
			n.owner[c] = source
			return c
		}
	}
}
