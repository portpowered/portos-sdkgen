package swift

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

// capReserved are the members every capability struct declares; message builders never shadow them.
var capReserved = setOf("name", "version", "namespace", "attributes", "messages", "Attributes")

// buildCaps groups capability versions by name and allocates their names: a single version is
// <camelName> of type <Pascal>Capability; several versions are <camelName>V<major>_<minor> of
// type <Pascal>CapabilityV<major>_<minor> each, plus <camelName> for the highest version.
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
		value := camel(cg.name)
		typ := pascal(cg.name) + "Capability"
		if len(cg.versions) == 1 {
			g.capType[cg.versions[0]] = g.alloc(typ)
			g.capVarName[cg.versions[0]] = g.allocValue(globalName(value))
			continue
		}
		for _, c := range cg.versions {
			g.capType[c] = g.alloc(typ + versionSuffix(c.Version))
			g.capVarName[c] = g.allocValue(value + versionSuffix(c.Version))
		}
	}
	// Unversioned aliases last so a versioned name never loses to an alias.
	for i := range g.caps {
		cg := &g.caps[i]
		if len(cg.versions) > 1 {
			cg.alias = g.allocValue(globalName(camel(cg.name)))
		}
	}
}

// globalName makes a lowerCamel name safe as a global constant.
func globalName(s string) string {
	if keywords[s] || memberReserved[s] || globalReserved[s] {
		return s + "_"
	}
	return s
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
		if f.Required && !f.Nullable && !f.Type.Nullable {
			return true
		}
	}
	return false
}

func (g *gen) capabilityFiles() map[string]string {
	bodies := map[string]*strings.Builder{}
	var keys []string
	for _, cg := range g.caps {
		k := fileKey(pascal(cg.name))
		b, ok := bodies[k]
		if !ok {
			b = &strings.Builder{}
			bodies[k] = b
			keys = append(keys, k)
		} else {
			b.WriteString("\n")
		}
		for i, c := range cg.versions {
			if i > 0 {
				b.WriteString("\n")
			}
			g.capability(b, c)
		}
		if cg.alias != "" {
			latest := cg.versions[len(cg.versions)-1]
			fmt.Fprintf(b, "\n/// The `%s` capability interface at its highest version (%s).\n", cg.name, latest.Version)
			fmt.Fprintf(b, "public let %s = %s\n", cg.alias, g.capVarName[latest])
		}
	}
	sort.Strings(keys)
	out := map[string]string{}
	for _, k := range keys {
		out["Capabilities+"+k+".swift"] = header + bodies[k].String()
	}
	return out
}

func (g *gen) capabilityIndex() string {
	var b strings.Builder
	b.WriteString(header)
	b.WriteString("/// Every capability interface version the contract defines.\n")
	fmt.Fprintf(&b, "public enum %s {\n", g.capIndexName)
	b.WriteString("    /// Every capability interface version, keyed by `<name>@<version>`.\n")
	var entries []string
	for _, cg := range g.caps {
		for _, c := range cg.versions {
			entries = append(entries, fmt.Sprintf("%s: %s", quote(c.Name+"@"+c.Version), g.capVarName[c]))
		}
	}
	if len(entries) == 0 {
		b.WriteString("    public static let all: [String: any CapabilityInterface] = [:]\n}\n")
		return b.String()
	}
	b.WriteString("    public static let all: [String: any CapabilityInterface] = [\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "        %s,\n", e)
	}
	b.WriteString("    ]\n}\n")
	return b.String()
}

func (g *gen) capability(b *strings.Builder, c *ir.Capability) {
	typ := g.capType[c]
	lines := paragraphs(c.Description, fmt.Sprintf("Capability interface `%s@%s`, namespace `%s`.", c.Name, c.Version, c.Namespace))
	if c.Configuration != nil {
		lines = append(lines, "", fmt.Sprintf("Configuration type: `%s`.", g.ref(*c.Configuration)))
	}
	b.WriteString(docBlock("", lines))
	fmt.Fprintf(b, "public struct %s: CapabilityInterface {\n", typ)
	fmt.Fprintf(b, "    public let name = %s\n", quote(c.Name))
	fmt.Fprintf(b, "    public let version = %s\n", quote(c.Version))
	fmt.Fprintf(b, "    public let namespace = %s\n", quote(c.Namespace))
	b.WriteString("    /// Typed descriptors of the interface's attributes.\n")
	b.WriteString("    public let attributes = Attributes()\n")
	b.WriteString("    /// Every message of the interface with its direction.\n")
	if len(c.Messages) == 0 {
		b.WriteString("    public let messages: [CapabilityMessageInfo] = []\n")
	} else {
		b.WriteString("    public let messages: [CapabilityMessageInfo] = [\n")
		for _, m := range c.Messages {
			fmt.Fprintf(b, "        CapabilityMessageInfo(name: %s, direction: %s),\n", quote(m.Name), quote(m.Direction))
		}
		b.WriteString("    ]\n")
	}
	b.WriteString("\n    public init() {}\n")
	used := map[string]bool{}
	for _, m := range c.Messages {
		if m.Direction != "in" && m.Direction != "both" {
			continue
		}
		base := camel(m.Name)
		if capReserved[base] {
			base += "Message"
		}
		method := base
		for i := 2; used[method]; i++ {
			method = fmt.Sprintf("%s%d", base, i)
		}
		used[method] = true
		pt := g.ref(m.Payload)
		b.WriteString("\n")
		b.WriteString(docBlock("    ", paragraphs(m.Description, fmt.Sprintf("Builds the `%s` message (direction: %s).", m.Name, m.Direction))))
		arg := "_ body: " + pt
		if !g.payloadRequired(m.Payload) {
			arg += " = .init()"
		}
		fmt.Fprintf(b, "    public func %s(%s) -> CapabilityMessage<%s> {\n", member(method), arg, pt)
		fmt.Fprintf(b, "        CapabilityMessage(namespace: namespace, name: %s, version: version, body: body)\n    }\n", quote(m.Name))
	}
	b.WriteString("\n    /// The attributes of `" + c.Name + "@" + c.Version + "`.\n")
	b.WriteString("    public struct Attributes: Sendable {\n")
	usedAttr := map[string]bool{}
	for _, a := range c.Attributes {
		base := camel(a.Name)
		k := base
		for i := 2; usedAttr[k]; i++ {
			k = fmt.Sprintf("%s%d", base, i)
		}
		usedAttr[k] = true
		b.WriteString(docBlock("        ", paragraphs(a.Description, fmt.Sprintf("Attribute `%s`.", a.Name))))
		at := g.ref(a.Type)
		fmt.Fprintf(b, "        public let %s = CapabilityAttribute<%s>(namespace: %s, name: %s, version: %s)\n",
			member(k), at, quote(c.Namespace), quote(a.Name), quote(c.Version))
	}
	if len(c.Attributes) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("        public init() {}\n    }\n}\n\n")
	b.WriteString(docBlock("", []string{fmt.Sprintf("The `%s@%s` capability interface (message builders and `.attributes`).", c.Name, c.Version)}))
	fmt.Fprintf(b, "public let %s = %s()\n", g.capVarName[c], typ)
}
