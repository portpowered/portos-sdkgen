package typescript

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

// buildCaps groups capability versions by name and allocates their exported names:
// a single version is exported as <camelName>; several versions are exported as
// <camelName>V<major>_<minor> each, plus <camelName> for the highest version.
func (g *gen) buildCaps() {
	byName := map[string]*capGroup{}
	var names []string
	for i := range g.doc.Capabilities {
		c := &g.doc.Capabilities[i]
		cg, ok := byName[c.Name]
		if !ok {
			cg = &capGroup{name: c.Name}
			byName[c.Name] = cg
			names = append(names, c.Name)
		}
		cg.versions = append(cg.versions, c)
	}
	sort.Strings(names)
	for _, n := range names {
		cg := byName[n]
		sort.SliceStable(cg.versions, func(i, j int) bool {
			return compareVersions(cg.versions[i].Version, cg.versions[j].Version) < 0
		})
		g.caps = append(g.caps, *cg)
	}
	for _, cg := range g.caps {
		base := bindingName(camel(cg.name))
		if len(cg.versions) == 1 {
			g.capVarName[cg.versions[0]] = g.alloc(base)
			continue
		}
		for _, c := range cg.versions {
			g.capVarName[c] = g.alloc(strings.TrimSuffix(base, "_") + "V" + strings.ReplaceAll(pascalVersion(c.Version), ".", "_"))
		}
	}
	// Unversioned aliases last so a versioned name never loses to an alias.
	for i := range g.caps {
		cg := &g.caps[i]
		if len(cg.versions) > 1 {
			cg.alias = g.alloc(bindingName(camel(cg.name)))
		}
	}
}

func pascalVersion(v string) string {
	return strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || r == '.' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return '_'
	}, v)
}

// payloadRequired reports whether a message payload needs an argument (an object with a
// required field, or anything that is not an object).
func (g *gen) payloadRequired(r ir.TypeRef) bool {
	t := g.namedType(r)
	if t == nil || t.Kind != ir.KindObject {
		return true
	}
	if len(t.Fields) == 0 && t.AdditionalProperties != nil {
		return false
	}
	for _, f := range t.Fields {
		if f.Required {
			return true
		}
	}
	return false
}

func (g *gen) capabilities() string {
	var b strings.Builder
	b.WriteString(header)
	var body strings.Builder
	for _, cg := range g.caps {
		for _, c := range cg.versions {
			g.capability(&body, c)
		}
		if cg.alias != "" {
			latest := cg.versions[len(cg.versions)-1]
			fmt.Fprintf(&body, "/** The `%s` capability interface at its highest version (%s). */\n", cg.name, latest.Version)
			fmt.Fprintf(&body, "export const %s = %s;\n\n", cg.alias, g.capVarName[latest])
		}
	}
	body.WriteString("/** Every capability interface version, keyed by `<name>@<version>`. */\n")
	body.WriteString("export const CAPABILITIES = {\n")
	for _, cg := range g.caps {
		for _, c := range cg.versions {
			fmt.Fprintf(&body, "  %s: %s,\n", quote(c.Name+"@"+c.Version), g.capVarName[c])
		}
	}
	body.WriteString("} as const;\n")

	s := body.String()
	var imports []string
	if strings.Contains(s, "M.") {
		b.WriteString("import type * as M from './models.ts';\n")
	}
	if strings.Contains(s, "attribute<") {
		imports = append(imports, "attribute")
	}
	if strings.Contains(s, "message(") {
		imports = append(imports, "message", "type CapabilityMessage")
	}
	if len(imports) > 0 {
		fmt.Fprintf(&b, "import { %s } from '../runtime/capability.ts';\n", strings.Join(imports, ", "))
	}
	b.WriteString("\n")
	b.WriteString(s)
	return b.String()
}

func (g *gen) capability(b *strings.Builder, c *ir.Capability) {
	name := g.capVarName[c]
	lines := paragraphs(c.Description, fmt.Sprintf("Capability interface `%s@%s`, namespace `%s`.", c.Name, c.Version, c.Namespace))
	if c.Configuration != nil {
		lines = append(lines, "", fmt.Sprintf("Configuration type: {@link %s}.", g.ref(*c.Configuration, "M.")))
	}
	b.WriteString(docBlock("", lines))
	fmt.Fprintf(b, "export const %s = {\n", name)
	fmt.Fprintf(b, "  NAME: %s,\n", quote(c.Name))
	fmt.Fprintf(b, "  VERSION: %s,\n", quote(c.Version))
	fmt.Fprintf(b, "  NAMESPACE: %s,\n", quote(c.Namespace))
	used := map[string]bool{}
	for _, m := range c.Messages {
		if m.Direction != "in" && m.Direction != "both" {
			continue
		}
		method := camel(m.Name)
		if strings.ToUpper(method) == method { // never shadow NAME/VERSION/...
			method = "_" + method
		}
		for i := 2; used[method]; i++ {
			method = fmt.Sprintf("%s%d", camel(m.Name), i)
		}
		used[method] = true
		pt := g.ref(m.Payload, "M.")
		ml := paragraphs(m.Description, fmt.Sprintf("Builds the `%s` message (direction: %s).", m.Name, m.Direction))
		b.WriteString(docBlock("  ", ml))
		arg := "body: " + pt
		if !g.payloadRequired(m.Payload) {
			arg += " = {}"
		}
		fmt.Fprintf(b, "  %s(%s): CapabilityMessage<%s, %s> {\n", method, arg, quote(m.Name), pt)
		fmt.Fprintf(b, "    return message(%s, %s, %s, body);\n  },\n", quote(c.Namespace), quote(m.Name), quote(c.Version))
	}
	if len(c.Attributes) == 0 {
		b.WriteString("  ATTRIBUTES: {},\n")
	} else {
		b.WriteString("  ATTRIBUTES: {\n")
	}
	usedAttr := map[string]bool{}
	for _, a := range c.Attributes {
		k := camel(a.Name)
		for i := 2; usedAttr[k]; i++ {
			k = fmt.Sprintf("%s%d", camel(a.Name), i)
		}
		usedAttr[k] = true
		b.WriteString(docBlock("    ", paragraphs(a.Description, fmt.Sprintf("Attribute `%s`.", a.Name))))
		fmt.Fprintf(b, "    %s: attribute<%s>(%s, %s, %s),\n", k, g.ref(a.Type, "M."), quote(c.Namespace), quote(a.Name), quote(c.Version))
	}
	if len(c.Attributes) > 0 {
		b.WriteString("  },\n")
	}
	b.WriteString("  /** Every message of the interface with its direction. */\n")
	b.WriteString("  MESSAGES: [\n")
	for _, m := range c.Messages {
		fmt.Fprintf(b, "    { name: %s, direction: %s },\n", quote(m.Name), quote(m.Direction))
	}
	b.WriteString("  ],\n")
	b.WriteString("} as const;\n\n")
}
