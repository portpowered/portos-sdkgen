package build

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Naming rules (BuildNaming). Every anonymous object, enum, union or alias schema gets a
// PascalCase name derived only from its location, so the same contract always yields the
// same names:
//
//	component schema X                  -> X (first letter upper-cased); a key that is not an
//	                                       identifier or belongs to a bundler collision family
//	                                       ("configuration", "configuration-2", ...) is named by
//	                                       componentCandidates: Pascal(x-name) + "Configuration"
//	                                       for capability configurations, else its title, else Pascal(X)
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
//	capability configuration            -> the OpenAPI component that carries the same
//	                                       x-namespace/x-version (x-type configuration), else
//	                                       Pascal(interface) + "Configuration"
//
// A component is reused for a payload or configuration only when its structure matches the
// capabilities.json schema (caps.go structureOf); otherwise the build warns and builds the
// type from capabilities.json.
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

// identRE is the shape of every IR type name.
var identRE = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// bundlerSuffixRE matches the "-<n>" suffix a spec bundler adds when two files define a
// schema with the same name ("configuration", "configuration-2", ...).
var bundlerSuffixRE = regexp.MustCompile(`^(.+)-[0-9]+$`)

// componentCandidates returns nil when component key k keeps its own name (upperFirst(k)
// is an identifier and k is not part of a bundler collision family). Otherwise it returns
// the names to try, most meaningful first:
//
//  1. a capability configuration (x-type "configuration" with x-name) -> Pascal(x-name) + "Configuration"
//  2. the schema's title, when it is an identifier
//  3. Pascal(k) ("configuration-2" -> "Configuration2"), the last resort
func componentCandidates(k string, s obj, all obj) []string {
	family := false
	if m := bundlerSuffixRE.FindStringSubmatch(k); m != nil {
		_, family = all[m[1]]
	} else {
		_, family = all[k+"-2"]
	}
	if !family && identRE.MatchString(upperFirst(k)) {
		return nil
	}
	var cands []string
	if str(s, "x-type") == "configuration" && str(s, "x-name") != "" {
		cands = append(cands, pascal(str(s, "x-name"))+"Configuration")
	}
	if t := str(s, "title"); identRE.MatchString(t) {
		cands = append(cands, t)
	}
	return append(cands, pascal(k))
}

// names hands out unique type names.
type names struct {
	owner map[string]string // name -> source that owns it
}

func newNames() *names { return &names{owner: map[string]string{}} }

// claimFirst claims the first free candidate, else the first with a numeric suffix.
func (n *names) claimFirst(cands []string, source string) string {
	for _, c := range cands {
		if o, ok := n.owner[c]; !ok || o == source {
			n.owner[c] = source
			return c
		}
	}
	return n.claim(cands[0], source)
}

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
