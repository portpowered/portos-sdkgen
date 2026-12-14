package swift

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

const conformances = "Codable, Hashable, Sendable"

// models renders the model declarations, one file per first letter of the Swift type name.
func (g *gen) models() map[string]string {
	bodies := map[string]*strings.Builder{}
	var keys []string
	for i := range g.doc.Types {
		t := &g.doc.Types[i]
		k := fileKey(g.swiftName[t.Name])
		b, ok := bodies[k]
		if !ok {
			b = &strings.Builder{}
			bodies[k] = b
			keys = append(keys, k)
		} else {
			b.WriteString("\n")
		}
		switch t.Kind {
		case ir.KindObject:
			g.object(b, t)
		case ir.KindEnum:
			g.enum(b, t)
		case ir.KindUnion:
			g.union(b, t)
		case ir.KindAlias:
			b.WriteString(typeDoc(t, ""))
			target := "JSONValue"
			if t.Target != nil {
				target = g.ref(*t.Target)
				if t.Target.Nullable && target != "JSONValue" {
					target += "?"
				}
			}
			fmt.Fprintf(b, "public typealias %s = %s\n", g.swiftName[t.Name], target)
		default:
			b.WriteString(typeDoc(t, ""))
			fmt.Fprintf(b, "public typealias %s = JSONValue\n", g.swiftName[t.Name])
		}
	}
	sort.Strings(keys)
	out := map[string]string{}
	for _, k := range keys {
		out["Models+"+k+".swift"] = header + "import Foundation\n\n" + bodies[k].String()
	}
	return out
}

func typeDoc(t *ir.Type, extra string) string {
	lines := paragraphs(t.Description, extra)
	if t.Deprecated {
		lines = append(lines, "", "- Note: Deprecated.")
	}
	return docBlock("", lines)
}

// fieldInfo is one stored property of a generated struct.
type fieldInfo struct {
	f        ir.Field
	name     string // declared name, possibly in backticks
	typ      string // Swift type without Optional
	optional bool
	boxed    bool
}

func (g *gen) fields(t *ir.Type) []fieldInfo {
	used := map[string]bool{}
	var out []fieldInfo
	for _, f := range t.Fields {
		base := camel(f.Name)
		name := base
		for i := 2; used[bare(member(name))]; i++ {
			name = fmt.Sprintf("%s%d", base, i)
		}
		name = member(name)
		used[bare(name)] = true
		typ := g.ref(f.Type)
		optional := !f.Required || f.Nullable || f.Type.Nullable
		if typ == "JSONValue" {
			// JSONValue has its own null case; keep it Optional only when the key may be absent.
			optional = !f.Required
		}
		out = append(out, fieldInfo{f: f, name: name, typ: typ, optional: optional, boxed: g.boxed[t.Name][f.Name]})
	}
	return out
}

func (fi fieldInfo) decl() string {
	if fi.optional {
		return fi.typ + "?"
	}
	return fi.typ
}

func (g *gen) object(b *strings.Builder, t *ir.Type) {
	name := g.swiftName[t.Name]
	if len(t.Fields) == 0 && t.AdditionalProperties != nil {
		b.WriteString(typeDoc(t, ""))
		fmt.Fprintf(b, "public typealias %s = [String: %s]\n", name, g.inner(*t.AdditionalProperties))
		return
	}
	extra := ""
	if t.AdditionalProperties != nil {
		extra = "The contract also allows extra keys (`" + g.inner(*t.AdditionalProperties) + "`); this type keeps only the named fields."
	}
	b.WriteString(typeDoc(t, extra))
	fields := g.fields(t)
	if len(fields) == 0 {
		fmt.Fprintf(b, "public struct %s: %s {\n    public init() {}\n}\n", name, conformances)
		return
	}
	fmt.Fprintf(b, "public struct %s: %s {\n", name, conformances)
	for _, fi := range fields {
		f := fi.f
		lines := paragraphs(f.Description)
		if f.ReadOnly {
			lines = append(lines, "", "Set by the server; ignored in requests.")
		}
		if f.WriteOnly {
			lines = append(lines, "", "Sent in requests; never returned.")
		}
		if f.Default != nil {
			lines = append(lines, "", "Default: `"+literal(f.Default)+"`.")
		}
		if f.Deprecated {
			lines = append(lines, "", "- Note: Deprecated.")
		}
		b.WriteString(docBlock("    ", lines))
		if fi.boxed {
			storage := "_" + bare(fi.name)
			if fi.optional {
				fmt.Fprintf(b, "    public var %s: %s? {\n        get { %s?.wrapped }\n        set { %s = newValue.map(Indirect.init) }\n    }\n", fi.name, fi.typ, storage, storage)
			} else {
				fmt.Fprintf(b, "    public var %s: %s {\n        get { %s.wrapped }\n        set { %s = Indirect(newValue) }\n    }\n", fi.name, fi.typ, storage, storage)
			}
			continue
		}
		fmt.Fprintf(b, "    public var %s: %s\n", fi.name, fi.decl())
	}
	for _, fi := range fields {
		if fi.boxed {
			opt := ""
			if fi.optional {
				opt = "?"
			}
			fmt.Fprintf(b, "    private var _%s: Indirect<%s>%s\n", bare(fi.name), fi.typ, opt)
		}
	}
	// Memberwise initializer: required fields first in IR order are not reordered; optional ones default to nil.
	b.WriteString("\n")
	var params []string
	for _, fi := range fields {
		p := bare(fi.name) + ": " + fi.decl()
		if fi.optional {
			p += " = nil"
		}
		params = append(params, p)
	}
	if len(params) <= 2 {
		fmt.Fprintf(b, "    public init(%s) {\n", strings.Join(params, ", "))
	} else {
		fmt.Fprintf(b, "    public init(\n        %s\n    ) {\n", strings.Join(params, ",\n        "))
	}
	for _, fi := range fields {
		arg := fi.name
		if fi.boxed {
			if fi.optional {
				fmt.Fprintf(b, "        self._%s = %s.map(Indirect.init)\n", bare(fi.name), arg)
			} else {
				fmt.Fprintf(b, "        self._%s = Indirect(%s)\n", bare(fi.name), arg)
			}
			continue
		}
		fmt.Fprintf(b, "        self.%s = %s\n", bare(fi.name), arg)
	}
	b.WriteString("    }\n\n")
	b.WriteString("    enum CodingKeys: String, CodingKey {\n")
	for _, fi := range fields {
		key := fi.name
		if fi.boxed {
			key = "_" + bare(fi.name)
		}
		if bare(key) == fi.f.Name {
			fmt.Fprintf(b, "        case %s\n", key)
		} else {
			fmt.Fprintf(b, "        case %s = %s\n", key, quote(fi.f.Name))
		}
	}
	b.WriteString("    }\n}\n")
}

// enumCases allocates the static member names of an open enum's known values.
func enumCases(t *ir.Type) (names []string, values []ir.EnumValue) {
	used := map[string]bool{}
	seen := map[string]bool{}
	for _, v := range t.Values {
		k := fmt.Sprint(v.Value)
		if seen[k] {
			continue
		}
		seen[k] = true
		base := camel(k)
		name := base
		for i := 2; used[bare(enumMember(name))]; i++ {
			name = fmt.Sprintf("%s%d", base, i)
		}
		name = enumMember(name)
		used[bare(name)] = true
		names = append(names, name)
		values = append(values, v)
	}
	return names, values
}

func (g *gen) enum(b *strings.Builder, t *ir.Type) {
	name := g.swiftName[t.Name]
	proto, raw := "OpenStringEnum", "String"
	if t.EnumBase == "integer" {
		proto, raw = "OpenIntEnum", "Int"
	}
	b.WriteString(typeDoc(t, "Open enum: values the SDK does not know yet are kept as-is (compare with the static members, or read `rawValue`)."))
	fmt.Fprintf(b, "public struct %s: %s {\n", name, proto)
	fmt.Fprintf(b, "    public let rawValue: %s\n", raw)
	fmt.Fprintf(b, "    public init(rawValue: %s) { self.rawValue = rawValue }\n", raw)
	names, values := enumCases(t)
	if len(names) > 0 {
		b.WriteString("\n")
	}
	for i, v := range values {
		lines := paragraphs(v.Description)
		if v.Deprecated {
			lines = append(lines, "", "- Note: Deprecated.")
		}
		b.WriteString(docBlock("    ", lines))
		lit := quote(fmt.Sprint(v.Value))
		if raw == "Int" {
			lit = fmt.Sprint(v.Value)
		}
		fmt.Fprintf(b, "    public static let %s = %s(rawValue: %s)\n", names[i], name, lit)
	}
	b.WriteString("\n    /// Every value the contract lists, in contract order.\n")
	if len(names) == 0 {
		fmt.Fprintf(b, "    public static let knownValues: [%s] = []\n}\n", name)
		return
	}
	refs := make([]string, len(names))
	for i, n := range names {
		refs[i] = "." + bare(n)
		if keywords[bare(n)] {
			refs[i] = "." + n
		}
	}
	fmt.Fprintf(b, "    public static let knownValues: [%s] = [%s]\n}\n", name, strings.Join(refs, ", "))
}

// variantInfo is one case of a generated union enum.
type variantInfo struct {
	ref  ir.TypeRef
	cas  string   // case name
	typ  string   // payload type
	tags []string // discriminator values selecting it
}

func (g *gen) variants(t *ir.Type) []variantInfo {
	used := map[string]bool{"unknown": true}
	var out []variantInfo
	seen := map[string]bool{}
	union := g.swiftName[t.Name]
	for _, v := range t.Variants {
		typ := g.ref(v)
		if v.Nullable && typ != "JSONValue" {
			typ += "?"
		}
		if seen[typ] {
			continue
		}
		seen[typ] = true
		var base string
		switch {
		case v.Kind == ir.RefNamed:
			n := g.swiftName[v.Ref]
			trimmed := n
			if strings.HasPrefix(n, union) && len(n) > len(union) {
				trimmed = n[len(union):]
			} else if strings.HasSuffix(n, union) && len(n) > len(union) {
				trimmed = n[:len(n)-len(union)]
			}
			base = camel(trimmed)
		case v.Kind == ir.RefArray:
			base = "array"
		case v.Kind == ir.RefMap:
			base = "object"
		default:
			switch v.Primitive {
			case "boolean":
				base = "bool"
			case "any":
				base = "value"
			default:
				base = v.Primitive
			}
		}
		name := base
		for i := 2; used[bare(member(name))]; i++ {
			name = fmt.Sprintf("%s%d", base, i)
		}
		name = member(name)
		used[bare(name)] = true
		vi := variantInfo{ref: v, cas: name, typ: typ}
		if t.Discriminator != nil && v.Kind == ir.RefNamed {
			for tag, target := range t.Discriminator.Mapping {
				if target == v.Ref {
					vi.tags = append(vi.tags, tag)
				}
			}
			sort.Strings(vi.tags)
		}
		out = append(out, vi)
	}
	return out
}

func (g *gen) union(b *strings.Builder, t *ir.Type) {
	name := g.swiftName[t.Name]
	vs := g.variants(t)
	extra := "Open union: a variant the SDK does not know is kept as `.unknown(JSONValue)`."
	if t.Discriminator != nil {
		extra += " Discriminated by `" + t.Discriminator.Property + "`."
	}
	b.WriteString(typeDoc(t, extra))
	fmt.Fprintf(b, "public indirect enum %s: %s {\n", name, conformances)
	for _, v := range vs {
		if len(v.tags) > 0 {
			fmt.Fprintf(b, "    /// `%s`: %s\n", t.Discriminator.Property, strings.Join(v.tags, ", "))
		}
		fmt.Fprintf(b, "    case %s(%s)\n", v.cas, v.typ)
	}
	b.WriteString("    /// A variant this SDK does not know, kept as raw JSON.\n")
	b.WriteString("    case unknown(JSONValue)\n\n")

	b.WriteString("    public init(from decoder: Decoder) throws {\n")
	b.WriteString("        let raw = try JSONValue(from: decoder)\n")
	if t.Discriminator != nil {
		fmt.Fprintf(b, "        switch raw[%s]?.stringValue {\n", quote(t.Discriminator.Property))
		var rest []variantInfo
		for _, v := range vs {
			if len(v.tags) == 0 {
				rest = append(rest, v)
				continue
			}
			qs := make([]string, len(v.tags))
			for i, tag := range v.tags {
				qs[i] = quote(tag)
			}
			fmt.Fprintf(b, "        case %s:\n", strings.Join(qs, ", "))
			fmt.Fprintf(b, "            if let v = try? %s(from: decoder) { self = .%s(v); return }\n", v.typ, bare(v.cas))
		}
		b.WriteString("        default:\n            break\n        }\n")
		for _, v := range rest {
			g.structuralCase(b, v)
		}
	} else {
		for _, v := range vs {
			g.structuralCase(b, v)
		}
	}
	b.WriteString("        self = .unknown(raw)\n    }\n\n")

	b.WriteString("    public func encode(to encoder: Encoder) throws {\n        switch self {\n")
	for _, v := range vs {
		fmt.Fprintf(b, "        case .%s(let v): try v.encode(to: encoder)\n", bare(v.cas))
	}
	b.WriteString("        case .unknown(let v): try v.encode(to: encoder)\n        }\n    }\n}\n")
}

// structuralCase writes the shape check and decode attempt of a variant without a discriminator tag.
func (g *gen) structuralCase(b *strings.Builder, v variantInfo) {
	cond := g.shapeCondition(v.ref)
	if cond == "" {
		fmt.Fprintf(b, "        if let v = try? %s(from: decoder) { self = .%s(v); return }\n", v.typ, bare(v.cas))
		return
	}
	fmt.Fprintf(b, "        if %s, let v = try? %s(from: decoder) { self = .%s(v); return }\n", cond, v.typ, bare(v.cas))
}

// shapeCondition is the Swift condition on `raw` that selects a variant: the JSON kind for
// primitives and collections; required fields and single-valued enum fields for objects.
func (g *gen) shapeCondition(r ir.TypeRef) string {
	res := g.resolve(r)
	switch res.Kind {
	case ir.RefPrimitive:
		switch res.Primitive {
		case "string", "binary":
			return "raw.isString"
		case "integer", "number":
			return "raw.isNumber"
		case "boolean":
			return "raw.isBool"
		default:
			return ""
		}
	case ir.RefArray:
		return "raw.isArray"
	case ir.RefMap:
		return "raw.isObject"
	}
	t := g.types[res.Ref]
	if t == nil {
		return ""
	}
	switch t.Kind {
	case ir.KindEnum:
		if t.EnumBase == "integer" {
			return "raw.isNumber"
		}
		return "raw.isString"
	case ir.KindUnion:
		return ""
	case ir.KindObject:
		if len(t.Fields) == 0 && t.AdditionalProperties != nil {
			return "raw.isObject"
		}
	default:
		return ""
	}
	var required []string
	for _, f := range t.Fields {
		if f.Required {
			required = append(required, quote(f.Name))
		}
	}
	var consts []constraint
	g.collectConsts(t, nil, map[string]bool{t.Name: true}, &consts)
	if len(consts) == 0 {
		consts = g.envelopeConsts(t)
	}
	var cs []string
	for _, c := range consts {
		ps := make([]string, len(c.path))
		for i, p := range c.path {
			ps[i] = quote(p)
		}
		cs = append(cs, fmt.Sprintf("([%s], %s)", strings.Join(ps, ", "), jsonLiteral(c.value)))
	}
	switch {
	case len(cs) == 0 && len(required) == 0:
		return "raw.isObject"
	case len(cs) == 0:
		return fmt.Sprintf("raw.hasShape(required: [%s])", strings.Join(required, ", "))
	default:
		return fmt.Sprintf("raw.hasShape(required: [%s], constants: [%s])", strings.Join(required, ", "), strings.Join(cs, ", "))
	}
}

// jsonLiteral renders a constant as a JSONValue literal.
func jsonLiteral(v any) string {
	switch x := v.(type) {
	case string:
		return ".string(" + quote(x) + ")"
	case bool:
		return fmt.Sprintf(".bool(%t)", x)
	case nil:
		return ".null"
	default:
		return ".number(" + literal(x) + ")"
	}
}

type constraint struct {
	path  []string
	value any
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

// envelopeConsts recognizes a capability message envelope (required `header` and `body`, where
// body is the payload of exactly one capability message) and returns the header
// namespace/name/version constants that select it.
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
