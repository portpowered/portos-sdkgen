package typescript

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

func (g *gen) models() string {
	var b strings.Builder
	b.WriteString(header)
	if len(g.guards) > 0 {
		b.WriteString("import { matchShape, type UnknownVariant } from '../runtime/shape.ts';\n\n")
	} else if g.anyOpenUnion() {
		b.WriteString("import type { UnknownVariant } from '../runtime/shape.ts';\n\n")
	}
	for i := range g.doc.Types {
		t := &g.doc.Types[i]
		switch t.Kind {
		case ir.KindObject:
			g.object(&b, t)
		case ir.KindEnum:
			g.enum(&b, t)
		case ir.KindUnion:
			g.union(&b, t)
		case ir.KindAlias:
			b.WriteString(typeDoc(t, ""))
			target := "unknown"
			if t.Target != nil {
				target = g.ref(*t.Target, "")
			}
			fmt.Fprintf(&b, "export type %s = %s;\n\n", g.tsName[t.Name], target)
		default:
			b.WriteString(typeDoc(t, ""))
			fmt.Fprintf(&b, "export type %s = unknown;\n\n", g.tsName[t.Name])
		}
	}
	for _, name := range g.variantTypes() {
		g.guard(&b, name)
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func (g *gen) anyOpenUnion() bool {
	for _, t := range g.doc.Types {
		if t.Kind == ir.KindUnion && g.unionIsOpenObject(&t) {
			return true
		}
	}
	return false
}

func typeDoc(t *ir.Type, extra string) string {
	lines := paragraphs(t.Description, extra)
	if t.Deprecated {
		lines = append(lines, "@deprecated")
	}
	return docBlock("", lines)
}

func (g *gen) object(b *strings.Builder, t *ir.Type) {
	name := g.tsName[t.Name]
	if len(t.Fields) == 0 && t.AdditionalProperties != nil {
		b.WriteString(typeDoc(t, ""))
		fmt.Fprintf(b, "export type %s = { [key: string]: %s };\n\n", name, g.ref(*t.AdditionalProperties, ""))
		return
	}
	extra := ""
	if t.AdditionalProperties != nil {
		extra = "Additional properties: `" + g.ref(*t.AdditionalProperties, "") + "`."
	}
	b.WriteString(typeDoc(t, extra))
	if len(t.Fields) == 0 && t.AdditionalProperties == nil {
		fmt.Fprintf(b, "export interface %s {}\n\n", name)
		return
	}
	fmt.Fprintf(b, "export interface %s {\n", name)
	for _, f := range t.Fields {
		var lines []string
		lines = paragraphs(f.Description)
		if f.ReadOnly {
			lines = append(lines, "Set by the server; ignored in requests.")
		}
		if f.WriteOnly {
			lines = append(lines, "Sent in requests; never returned.")
		}
		if f.Default != nil {
			lines = append(lines, "@defaultValue "+literal(f.Default))
		}
		if f.Deprecated {
			lines = append(lines, "@deprecated")
		}
		b.WriteString(docBlock("  ", lines))
		typ := g.ref(f.Type, "")
		if f.Nullable && !f.Type.Nullable && typ != "unknown" {
			typ += " | null"
		}
		opt := "?"
		if f.Required {
			opt = ""
		}
		fmt.Fprintf(b, "  %s%s: %s;\n", key(f.Name), opt, typ)
	}
	if t.AdditionalProperties != nil {
		b.WriteString("  [key: string]: unknown;\n")
	}
	b.WriteString("}\n\n")
}

func (g *gen) enum(b *strings.Builder, t *ir.Type) {
	name := g.tsName[t.Name]
	base := "string"
	if t.EnumBase == "integer" {
		base = "number"
	}
	var lits []string
	for _, v := range t.Values {
		lits = append(lits, literal(v.Value))
	}
	lits = append(lits, "("+base+" & {})")
	b.WriteString(typeDoc(t, "Open enum: values the SDK does not know yet are kept as-is."))
	fmt.Fprintf(b, "export type %s = %s;\n", name, strings.Join(lits, " | "))
	fmt.Fprintf(b, "/** Known values of {@link %s}. */\n", name)
	if len(t.Values) == 0 {
		fmt.Fprintf(b, "export const %s = {} as const;\n\n", name)
		return
	}
	fmt.Fprintf(b, "export const %s = {\n", name)
	seen := map[string]bool{}
	for _, v := range t.Values {
		k := fmt.Sprint(v.Value)
		if seen[k] {
			continue
		}
		seen[k] = true
		var lines []string
		lines = paragraphs(v.Description)
		if v.Deprecated {
			lines = append(lines, "@deprecated")
		}
		b.WriteString(docBlock("  ", lines))
		fmt.Fprintf(b, "  %s: %s,\n", key(k), literal(v.Value))
	}
	b.WriteString("} as const;\n\n")
}

// unionIsOpenObject reports whether the union gets the UnknownVariant fallback: it does
// when any variant is an object (or another union of objects) or the union is discriminated.
func (g *gen) unionIsOpenObject(t *ir.Type) bool {
	if t.Discriminator != nil {
		return true
	}
	for _, v := range t.Variants {
		if nt := g.namedType(v); nt != nil && (nt.Kind == ir.KindObject || nt.Kind == ir.KindUnion) {
			return true
		}
		if r := g.resolve(v); r.Kind == ir.RefMap {
			return true
		}
	}
	return false
}

func (g *gen) union(b *strings.Builder, t *ir.Type) {
	name := g.tsName[t.Name]
	var parts []string
	seen := map[string]bool{}
	for _, v := range t.Variants {
		s := g.ref(v, "")
		if strings.ContainsAny(s, " ") && !strings.HasPrefix(s, "Array<") && !strings.HasPrefix(s, "{") {
			s = "(" + s + ")"
		}
		if !seen[s] {
			seen[s] = true
			parts = append(parts, s)
		}
	}
	extra := ""
	if g.unionIsOpenObject(t) {
		parts = append(parts, "UnknownVariant")
		extra = "Open union: a variant the SDK does not know is kept as an UnknownVariant; narrow with the is* guards."
		if t.Discriminator != nil {
			extra += " Discriminated by `" + t.Discriminator.Property + "`."
		}
	}
	if len(parts) == 0 {
		parts = []string{"unknown"}
	}
	b.WriteString(typeDoc(t, extra))
	fmt.Fprintf(b, "export type %s = %s;\n\n", name, strings.Join(parts, " | "))
}

type constraint struct {
	path  []string
	value any
}

// guard writes is<Variant>(v): discriminator checks for discriminated unions, else a structural
// check of required fields and single-valued enum fields (header namespace/name/version etc.).
func (g *gen) guard(b *strings.Builder, irName string) {
	name := g.tsName[irName]
	fn := g.guards[irName]
	// Discriminator tags from every discriminated union listing this variant.
	var tagChecks []string
	var tagDocs []string
	for _, t := range g.doc.Types {
		if t.Kind != ir.KindUnion || t.Discriminator == nil {
			continue
		}
		var tags []string
		for tag, target := range t.Discriminator.Mapping {
			if target == irName {
				tags = append(tags, tag)
			}
		}
		sort.Strings(tags)
		for _, tag := range tags {
			c := fmt.Sprintf("matchShape(v, [], [[[%s], %s]])", quote(t.Discriminator.Property), quote(tag))
			tagChecks = appendUnique(tagChecks, c)
			tagDocs = appendUnique(tagDocs, fmt.Sprintf("`%s: %s`", t.Discriminator.Property, tag))
		}
	}
	if len(tagChecks) > 0 {
		fmt.Fprintf(b, "/** Reports whether v is a {@link %s} (%s). */\n", name, strings.Join(tagDocs, " or "))
		fmt.Fprintf(b, "export function %s(v: unknown): v is %s {\n  return %s;\n}\n\n", fn, name, strings.Join(tagChecks, " || "))
		return
	}
	t := g.types[irName]
	var required []string
	for _, f := range t.Fields {
		if f.Required {
			required = append(required, quote(f.Name))
		}
	}
	var consts []constraint
	g.collectConsts(t, nil, map[string]bool{irName: true}, &consts)
	if len(consts) == 0 {
		consts = g.envelopeConsts(t)
	}
	var cs []string
	for _, c := range consts {
		ps := make([]string, len(c.path))
		for i, p := range c.path {
			ps[i] = quote(p)
		}
		cs = append(cs, fmt.Sprintf("[[%s], %s]", strings.Join(ps, ", "), literal(c.value)))
	}
	fmt.Fprintf(b, "/** Reports whether v has the shape of a {@link %s} (required fields and constant values). */\n", name)
	fmt.Fprintf(b, "export function %s(v: unknown): v is %s {\n", fn, name)
	if len(cs) == 0 {
		fmt.Fprintf(b, "  return matchShape(v, [%s], []);\n}\n\n", strings.Join(required, ", "))
		return
	}
	fmt.Fprintf(b, "  return matchShape(v, [%s], [\n", strings.Join(required, ", "))
	for _, c := range cs {
		fmt.Fprintf(b, "    %s,\n", c)
	}
	b.WriteString("  ]);\n}\n\n")
}

// collectConsts finds required fields whose type is a single-valued enum, descending into
// required named-object fields up to depth 3.
func (g *gen) collectConsts(t *ir.Type, prefix []string, visiting map[string]bool, out *[]constraint) {
	if len(prefix) >= 3 {
		return
	}
	for _, f := range t.Fields {
		if !f.Required {
			continue
		}
		nt := g.namedType(f.Type)
		if nt == nil || f.Type.Nullable || f.Nullable {
			continue
		}
		path := append(append([]string{}, prefix...), f.Name)
		switch {
		case nt.Kind == ir.KindEnum && len(nt.Values) == 1:
			*out = append(*out, constraint{path: path, value: nt.Values[0].Value})
		case nt.Kind == ir.KindObject && !visiting[nt.Name]:
			visiting[nt.Name] = true
			g.collectConsts(nt, path, visiting, out)
			delete(visiting, nt.Name)
		}
	}
}

func appendUnique(xs []string, x string) []string {
	for _, y := range xs {
		if y == x {
			return xs
		}
	}
	return append(xs, x)
}

// envelopeConsts recognizes a capability message envelope (required `header` and `body`, where
// body is the payload of exactly one capability message) and returns the header
// namespace/name/version constants that select it. Discriminator-less unions such as
// CapabilityRequestMessage are told apart by these.
func (g *gen) envelopeConsts(t *ir.Type) []constraint {
	var hasHeader bool
	var body *ir.TypeRef
	for i, f := range t.Fields {
		switch {
		case f.Name == "header" && f.Required:
			hasHeader = true
		case f.Name == "body" && f.Required && f.Type.Kind == ir.RefNamed:
			body = &t.Fields[i].Type
		}
	}
	if !hasHeader || body == nil {
		return nil
	}
	var found []constraint
	matches := 0
	for _, c := range g.doc.Capabilities {
		for _, m := range c.Messages {
			if m.Payload.Kind == ir.RefNamed && m.Payload.Ref == body.Ref {
				matches++
				found = []constraint{
					{path: []string{"header", "namespace"}, value: c.Namespace},
					{path: []string{"header", "name"}, value: m.Name},
					{path: []string{"header", "version"}, value: c.Version},
				}
			}
		}
	}
	if matches != 1 {
		return nil
	}
	return found
}
