package kotlin

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

type capGroup struct {
	name     string
	alias    string           // object name of the highest version when there are several
	versions []*ir.Capability // ascending
	objNames []string         // per version
}

// buildCaps groups capability versions by name and names their objects: a single version is
// <Pascal>; several versions are <Pascal>V<major>_<minor> each, plus <Pascal> for the highest.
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
	u := newUniquer("Capabilities", "CAPABILITIES")
	for n := range reservedTypeNames {
		u.used[n] = true
	}
	for _, n := range names {
		cg := byName[n]
		sort.SliceStable(cg.versions, func(i, j int) bool {
			return compareVersions(cg.versions[i].Version, cg.versions[j].Version) < 0
		})
		g.caps = append(g.caps, cg)
	}
	for _, cg := range g.caps {
		base := pascal(cg.name)
		if len(cg.versions) == 1 {
			cg.objNames = []string{u.name(base)}
			continue
		}
		for _, c := range cg.versions {
			cg.objNames = append(cg.objNames, u.name(base+versionSuffix(c.Version)))
		}
	}
	for _, cg := range g.caps {
		if len(cg.versions) > 1 {
			cg.alias = u.name(pascal(cg.name))
		}
	}
}

// payloadDefault returns the default argument for a message payload ("" when it is required).
func (g *gen) payloadDefault(r ir.TypeRef) string {
	t := g.namedType(r)
	if t == nil || t.Kind != ir.KindObject {
		return ""
	}
	for _, f := range t.Fields {
		if f.Required && g.constDefault(f) == "" {
			return ""
		}
	}
	return g.ktName[t.Name] + "()"
}

func (g *gen) capabilities() map[string]string {
	out := map[string]string{}
	var reg strings.Builder
	reg.WriteString("/** Every capability interface version, keyed by `<name>@<version>`. */\n")
	reg.WriteString("public val CAPABILITIES: Map<String, CapabilityInterface> = linkedMapOf(\n")
	for _, cg := range g.caps {
		var b strings.Builder
		for i, c := range cg.versions {
			g.capability(&b, c, cg.objNames[i], "")
			fmt.Fprintf(&reg, "    %s to %s,\n", str(c.Name+"@"+c.Version), cg.objNames[i])
		}
		file := cg.objNames[0]
		if cg.alias != "" {
			latest := cg.versions[len(cg.versions)-1]
			g.capability(&b, latest, cg.alias, fmt.Sprintf("The highest version of `%s`, the same as [%s].", cg.name, cg.objNames[len(cg.objNames)-1]))
			file = cg.alias
		}
		body := strings.TrimRight(b.String(), "\n") + "\n"
		imports := importsFor(body,
			"kotlinx.serialization.serializer",
			g.pkg+".CapabilityAttribute",
			g.pkg+".CapabilityInterface",
			g.pkg+".CapabilityMessage",
			g.pkg+".CapabilityMessageInfo",
		)
		for _, t := range g.doc.Types {
			if containsWord(body, g.ktName[t.Name]) {
				imports = append(imports, g.qualified(t.Name))
			}
		}
		out[file+".kt"] = fileHeader(g.pkg+".capabilities", imports) + body
	}
	reg.WriteString(")\n")
	out["Capabilities.kt"] = fileHeader(g.pkg+".capabilities", []string{g.pkg + ".CapabilityInterface"}) + reg.String()
	return out
}

func (g *gen) capability(b *strings.Builder, c *ir.Capability, obj, note string) {
	lines := paragraphs(c.Description, note, fmt.Sprintf("Capability interface `%s@%s`, namespace `%s`.", c.Name, c.Version, c.Namespace))
	if c.Configuration != nil {
		lines = append(lines, "", fmt.Sprintf("Configuration type: [%s].", strings.TrimSuffix(g.kt(*c.Configuration, false), "?")))
	}
	b.WriteString(docBlock("", lines))
	fmt.Fprintf(b, "public object %s : CapabilityInterface(\n", obj)
	fmt.Fprintf(b, "    name = %s,\n    version = %s,\n    namespace = %s,\n", str(c.Name), str(c.Version), str(c.Namespace))
	b.WriteString("    messages = listOf(\n")
	for _, m := range c.Messages {
		fmt.Fprintf(b, "        CapabilityMessageInfo(%s, %s),\n", str(m.Name), str(m.Direction))
	}
	b.WriteString("    ),\n) {\n")
	fmt.Fprintf(b, "    public const val NAME: String = %s\n", str(c.Name))
	fmt.Fprintf(b, "    public const val VERSION: String = %s\n", str(c.Version))
	fmt.Fprintf(b, "    public const val NAMESPACE: String = %s\n", str(c.Namespace))
	used := newUniquer("name", "version", "namespace", "messages", "toString", "equals", "hashCode", "attributes")
	for _, m := range c.Messages {
		if m.Direction != "in" && m.Direction != "both" {
			continue
		}
		method := used.name(camel(m.Name))
		pt := g.kt(m.Payload, false)
		b.WriteString("\n")
		b.WriteString(docBlock("    ", paragraphs(m.Description, fmt.Sprintf("Builds the `%s` message (direction: %s).", m.Name, m.Direction))))
		arg := "body: " + pt
		if d := g.payloadDefault(m.Payload); d != "" {
			arg += " = " + d
		}
		fmt.Fprintf(b, "    public fun %s(%s): CapabilityMessage<%s> =\n", ident(method), arg, pt)
		fmt.Fprintf(b, "        CapabilityMessage(NAMESPACE, %s, VERSION, body, serializer<%s>())\n", str(m.Name), pt)
	}
	b.WriteString("\n    /** The interface's attributes, typed. */\n")
	if len(c.Attributes) == 0 {
		b.WriteString("    public object Attributes\n")
	} else {
		b.WriteString("    public object Attributes {\n")
		ua := newUniquer()
		for i, a := range c.Attributes {
			if i > 0 {
				b.WriteString("\n")
			}
			k := ua.name(camel(a.Name))
			at := g.kt(a.Type, false)
			b.WriteString(docBlock("        ", paragraphs(a.Description, fmt.Sprintf("Attribute `%s`.", a.Name))))
			fmt.Fprintf(b, "        public val %s: CapabilityAttribute<%s> =\n", ident(k), at)
			fmt.Fprintf(b, "            CapabilityAttribute(NAMESPACE, %s, VERSION, serializer<%s>())\n", str(a.Name), at)
		}
		b.WriteString("    }\n")
	}
	b.WriteString("}\n\n")
}
