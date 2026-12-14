package kotlin

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/portpowered/portos-sdkgen/ir"
)

// maxTriedVariants is the most variants a discriminator-less union tries one by one when
// decoding. Larger ones (the capability envelope unions) keep raw JSON with typed helpers.
const maxTriedVariants = 8

// models returns the model files by name, split by the first letter of the Kotlin type name.
func (g *gen) models() map[string]string {
	bodies := map[string]*strings.Builder{}
	var order []string
	for i := range g.doc.Types {
		t := &g.doc.Types[i]
		key := modelFile(g.ktName[t.Name])
		b, ok := bodies[key]
		if !ok {
			b = &strings.Builder{}
			bodies[key] = b
			order = append(order, key)
		}
		switch t.Kind {
		case ir.KindObject:
			g.object(b, t)
		case ir.KindEnum:
			g.enum(b, t)
		case ir.KindUnion:
			if g.raw[t.Name] {
				g.rawUnion(b, t)
			} else {
				g.union(b, t)
			}
		case ir.KindAlias:
			b.WriteString(typeDoc(t, ""))
			target := "JsonElement"
			if t.Target != nil {
				target = g.kt(*t.Target, false)
			}
			fmt.Fprintf(b, "public typealias %s = %s\n\n", g.ktName[t.Name], target)
		default:
			b.WriteString(typeDoc(t, ""))
			fmt.Fprintf(b, "public typealias %s = JsonElement\n\n", g.ktName[t.Name])
		}
	}
	out := map[string]string{}
	for _, key := range order {
		body := strings.TrimRight(bodies[key].String(), "\n") + "\n"
		imports := importsFor(body,
			"kotlin.jvm.JvmInline",
			"kotlinx.serialization.EncodeDefault",
			"kotlinx.serialization.ExperimentalSerializationApi",
			"kotlinx.serialization.SerialName",
			"kotlinx.serialization.Serializable",
			"kotlinx.serialization.json.JsonArray",
			"kotlinx.serialization.json.JsonElement",
			"kotlinx.serialization.json.JsonNull",
			"kotlinx.serialization.json.JsonObject",
			"kotlinx.serialization.serializer",
			g.pkg+".OpenUnionSerializer",
			g.pkg+".PortosJson",
			g.pkg+".UnionSupport",
		)
		out[key] = fileHeader(g.pkg+".models", imports) + body
	}
	return out
}

func modelFile(name string) string {
	r := []rune(name)
	if len(r) == 0 || !unicode.IsLetter(r[0]) {
		return "ModelsOther.kt"
	}
	return "Models" + string(unicode.ToUpper(r[0])) + ".kt"
}

func typeDoc(t *ir.Type, extra string) string {
	return docBlock("", paragraphs(t.Description, extra))
}

func deprecation(indent string, deprecated bool) string {
	if !deprecated {
		return ""
	}
	return indent + "@Deprecated(\"Deprecated in the Port OS contract.\")\n"
}

// constDefault returns the constant a required field always holds (its type is a single-valued
// string enum, e.g. a discriminator tag), or "".
func (g *gen) constDefault(f ir.Field) string {
	if !f.Required || f.Nullable || f.Type.Nullable {
		return ""
	}
	nt := g.namedType(f.Type)
	if nt == nil || nt.Kind != ir.KindEnum || len(nt.Values) != 1 || nt.EnumBase == "integer" {
		return ""
	}
	return g.ktName[nt.Name] + "." + g.consts[nt.Name][fmt.Sprint(nt.Values[0].Value)]
}

func (g *gen) object(b *strings.Builder, t *ir.Type) {
	name := g.ktName[t.Name]
	extra := ""
	if t.AdditionalProperties != nil {
		extra = "Additional properties (`" + g.kt(*t.AdditionalProperties, false) + "`) are not kept by this SDK."
	}
	b.WriteString(typeDoc(t, extra))
	b.WriteString(deprecation("", t.Deprecated))
	b.WriteString("@Serializable\n")
	if len(t.Fields) == 0 {
		fmt.Fprintf(b, "public class %s {\n", name)
		fmt.Fprintf(b, "    override fun equals(other: Any?): Boolean = other is %s\n\n", name)
		fmt.Fprintf(b, "    override fun hashCode(): Int = %d\n\n", len(name))
		fmt.Fprintf(b, "    override fun toString(): String = %s\n}\n\n", str(name+"()"))
		return
	}
	needsOptIn := false
	var fields strings.Builder
	u := newUniquer()
	for _, f := range t.Fields {
		prop := u.name(camel(f.Name))
		var notes []string
		if f.ReadOnly {
			notes = append(notes, "Set by the server; ignored in requests.")
		}
		if f.WriteOnly {
			notes = append(notes, "Sent in requests; never returned.")
		}
		if f.Default != nil {
			notes = append(notes, "Server default: `"+strings.ReplaceAll(jsonText(f.Default), "`", "'")+"`.")
		}
		fields.WriteString(docBlock("    ", paragraphs(f.Description, strings.Join(notes, " "))))
		fields.WriteString(deprecation("    ", f.Deprecated))
		if prop != f.Name {
			fmt.Fprintf(&fields, "    @SerialName(%s)\n", str(f.Name))
		}
		r := f.Type
		r.Nullable = false
		typ := g.kt(r, false)
		def := ""
		switch c := g.constDefault(f); {
		case c != "":
			def = " = " + c
			fields.WriteString("    @EncodeDefault\n")
			needsOptIn = true
		case !f.Required:
			typ += "?"
			def = " = null"
		case f.Nullable || f.Type.Nullable:
			typ += "?"
		}
		fmt.Fprintf(&fields, "    public val %s: %s%s,\n", ident(prop), typ, def)
	}
	if needsOptIn {
		b.WriteString("@OptIn(ExperimentalSerializationApi::class)\n")
	}
	fmt.Fprintf(b, "public data class %s(\n%s)\n\n", name, fields.String())
}

func (g *gen) enum(b *strings.Builder, t *ir.Type) {
	name := g.ktName[t.Name]
	base, lit := "String", func(v any) string { return str(fmt.Sprint(v)) }
	if t.EnumBase == "integer" {
		base, lit = "Long", func(v any) string { return jsonText(v) + "L" }
	}
	b.WriteString(typeDoc(t, fmt.Sprintf("Open enum: a value this SDK does not know is kept as-is (`%s(\"...\")`); known values are companion constants.", name)))
	b.WriteString(deprecation("", t.Deprecated))
	b.WriteString("@Serializable\n@JvmInline\n")
	fmt.Fprintf(b, "public value class %s(public val value: %s) {\n", name, base)
	if base == "String" {
		b.WriteString("    override fun toString(): String = value\n\n")
	} else {
		b.WriteString("    override fun toString(): String = value.toString()\n\n")
	}
	b.WriteString("    /** Whether this SDK version knows this value. */\n")
	b.WriteString("    public val isKnown: Boolean get() = this in knownValues\n\n")
	b.WriteString("    public companion object {\n")
	seen := map[string]bool{}
	var names []string
	for _, v := range t.Values {
		key := fmt.Sprint(v.Value)
		if seen[key] {
			continue
		}
		seen[key] = true
		c := g.consts[t.Name][key]
		names = append(names, c)
		b.WriteString(docBlock("        ", paragraphs(v.Description)))
		b.WriteString(deprecation("        ", v.Deprecated))
		fmt.Fprintf(b, "        public val %s: %s = %s(%s)\n\n", c, name, name, lit(v.Value))
	}
	b.WriteString("        /** Every value this SDK version knows. */\n")
	fmt.Fprintf(b, "        public val knownValues: List<%s> = listOf(%s)\n", name, strings.Join(names, ", "))
	b.WriteString("    }\n}\n\n")
}

// variant is one union member.
type variant struct {
	name string
	ref  ir.TypeRef
	tags []string
}

func (g *gen) variants(t *ir.Type) []variant {
	u := newUniquer("Unknown", "Serializer", "Companion", g.ktName[t.Name])
	tags := map[string][]string{}
	if t.Discriminator != nil {
		for tag, target := range t.Discriminator.Mapping {
			tags[target] = append(tags[target], tag)
		}
	}
	var out []variant
	for _, r := range t.Variants {
		v := variant{ref: r, name: u.name(g.variantName(r))}
		if r.Kind == ir.RefNamed {
			v.tags = tags[r.Ref]
			sort.Strings(v.tags)
		}
		out = append(out, v)
	}
	return out
}

func (g *gen) variantName(r ir.TypeRef) string {
	var base string
	switch r.Kind {
	case ir.RefNamed:
		base = g.ktName[r.Ref]
	case ir.RefArray:
		base = "List"
		if r.Items != nil {
			base = g.variantName(*r.Items) + "List"
		}
	case ir.RefMap:
		base = "Map"
		if r.Values != nil {
			base = g.variantName(*r.Values) + "Map"
		}
	default:
		base = pascal(primitive(r))
	}
	if r.Nullable {
		base = "Optional" + base
	}
	return base
}

func (g *gen) union(b *strings.Builder, t *ir.Type) {
	name := g.ktName[t.Name]
	vs := g.variants(t)
	extra := "Open union: a variant this SDK does not know is kept as `Unknown` and written back unchanged."
	if t.Discriminator != nil {
		extra += " Discriminated by `" + t.Discriminator.Property + "`."
	}
	b.WriteString(typeDoc(t, extra))
	b.WriteString(deprecation("", t.Deprecated))
	fmt.Fprintf(b, "@Serializable(with = %s.Serializer::class)\n", name)
	fmt.Fprintf(b, "public sealed interface %s {\n", name)
	for _, v := range vs {
		fmt.Fprintf(b, "    /** The `%s` variant. */\n", strings.TrimSuffix(g.kt(v.ref, false), "?"))
		fmt.Fprintf(b, "    public data class %s(public val value: %s) : %s\n\n", v.name, g.kt(v.ref, true), name)
	}
	b.WriteString("    /** A variant this SDK version does not know, kept as raw JSON. */\n")
	fmt.Fprintf(b, "    public data class Unknown(public val json: JsonElement) : %s\n\n", name)
	fmt.Fprintf(b, "    /** Decodes by %s; anything that fits no variant is kept as [Unknown]. */\n", map[bool]string{true: "the discriminator, then by shape", false: "shape"}[t.Discriminator != nil])
	fmt.Fprintf(b, "    public object Serializer : OpenUnionSerializer<%s>() {\n", name)
	fmt.Fprintf(b, "        override fun fromJson(json: JsonElement): %s {\n", name)
	if t.Discriminator != nil {
		fmt.Fprintf(b, "            when (UnionSupport.tag(json, %s)) {\n", str(t.Discriminator.Property))
		for _, v := range vs {
			if len(v.tags) == 0 {
				continue
			}
			quoted := make([]string, len(v.tags))
			for i, tag := range v.tags {
				quoted[i] = str(tag)
			}
			fmt.Fprintf(b, "                %s -> return UnionSupport.decode(json, serializer<%s>())?.let { %s(it) } ?: Unknown(json)\n",
				strings.Join(quoted, ", "), g.kt(v.ref, true), v.name)
		}
		b.WriteString("                null -> {}\n")
		b.WriteString("                else -> return Unknown(json)\n")
		b.WriteString("            }\n")
	}
	for _, v := range vs {
		fmt.Fprintf(b, "            if (%s) {\n", g.check(v.ref, 0))
		fmt.Fprintf(b, "                UnionSupport.decode(json, serializer<%s>())?.let { return %s(it) }\n", g.kt(v.ref, true), v.name)
		b.WriteString("            }\n")
	}
	b.WriteString("            return Unknown(json)\n")
	b.WriteString("        }\n\n")
	fmt.Fprintf(b, "        override fun toJson(value: %s): JsonElement = when (value) {\n", name)
	for _, v := range vs {
		fmt.Fprintf(b, "            is %s -> PortosJson.encodeToJsonElement(serializer<%s>(), value.value)\n", v.name, g.kt(v.ref, true))
	}
	b.WriteString("            is Unknown -> value.json\n")
	b.WriteString("        }\n")
	b.WriteString("    }\n}\n\n")
}

// rawUnion keeps a discriminator-less union whose variants cannot be told apart (or that has
// many variants) as raw JSON: build it with of(variant) and read it with decode<Variant>().
func (g *gen) rawUnion(b *strings.Builder, t *ir.Type) {
	name := g.ktName[t.Name]
	extra := fmt.Sprintf("No discriminator names the variant, so the value is kept as raw JSON: build it with `%s.of(variant)` "+
		"and read it with `decode<Variant>()`.", name)
	b.WriteString(typeDoc(t, extra))
	b.WriteString(deprecation("", t.Deprecated))
	fmt.Fprintf(b, "@Serializable(with = %s.Serializer::class)\n", name)
	fmt.Fprintf(b, "public class %s(public val json: JsonElement) {\n", name)
	b.WriteString("    /** Decodes the value as [T] (one of the variants); null when it does not decode. */\n")
	b.WriteString("    public inline fun <reified T> decode(): T? = UnionSupport.decode(json, serializer<T>())\n\n")
	fmt.Fprintf(b, "    override fun equals(other: Any?): Boolean = other is %s && other.json == json\n\n", name)
	b.WriteString("    override fun hashCode(): Int = json.hashCode()\n\n")
	b.WriteString("    override fun toString(): String = json.toString()\n\n")
	b.WriteString("    public companion object {\n")
	b.WriteString("        /** Wraps a variant value. */\n")
	fmt.Fprintf(b, "        public inline fun <reified T> of(value: T): %s = %s(PortosJson.encodeToJsonElement(serializer<T>(), value))\n", name, name)
	b.WriteString("    }\n\n")
	fmt.Fprintf(b, "    public object Serializer : OpenUnionSerializer<%s>() {\n", name)
	fmt.Fprintf(b, "        override fun fromJson(json: JsonElement): %s = %s(json)\n\n", name, name)
	fmt.Fprintf(b, "        override fun toJson(value: %s): JsonElement = value.json\n", name)
	b.WriteString("    }\n}\n\n")
}

// ambiguous reports whether the structural checks cannot tell some variants apart.
func (g *gen) ambiguous(t *ir.Type) bool {
	seen := map[string]bool{}
	for i, v := range t.Variants {
		c := g.check(v, 0)
		if seen[c] || (c == "true" && i < len(t.Variants)-1) {
			return true
		}
		seen[c] = true
	}
	return false
}

// check renders a cheap structural test that `json` (a JsonElement in scope) could be the
// referenced type, used to pick union variants before decoding.
func (g *gen) check(r ir.TypeRef, depth int) string {
	c := g.checkNonNull(r, depth)
	if r.Nullable {
		return "(json is JsonNull || " + c + ")"
	}
	return c
}

func (g *gen) checkNonNull(r ir.TypeRef, depth int) string {
	switch r.Kind {
	case ir.RefArray:
		return "json is JsonArray"
	case ir.RefMap:
		return "json is JsonObject"
	case ir.RefPrimitive:
		switch r.Primitive {
		case "string", "binary":
			return "UnionSupport.isString(json)"
		case "integer":
			return "UnionSupport.isInteger(json)"
		case "number":
			return "UnionSupport.isNumber(json)"
		case "boolean":
			return "UnionSupport.isBoolean(json)"
		}
		return "true"
	}
	t, ok := g.types[r.Ref]
	if !ok {
		return "true"
	}
	switch t.Kind {
	case ir.KindAlias:
		if t.Target == nil || depth > 8 {
			return "true"
		}
		return g.check(*t.Target, depth+1)
	case ir.KindEnum:
		vals := make([]string, len(t.Values))
		for i, v := range t.Values {
			if t.EnumBase == "integer" {
				vals[i] = jsonText(v.Value) + "L"
			} else {
				vals[i] = str(fmt.Sprint(v.Value))
			}
		}
		if t.EnumBase == "integer" {
			return fmt.Sprintf("UnionSupport.isLongIn(json, %s)", strings.Join(vals, ", "))
		}
		return fmt.Sprintf("UnionSupport.isStringIn(json, %s)", strings.Join(vals, ", "))
	case ir.KindObject:
		var required, consts []string
		g.constraints(t, nil, 0, &required, &consts)
		return fmt.Sprintf("UnionSupport.fits(json, listOf(%s), listOf(%s))", strings.Join(required, ", "), strings.Join(consts, ", "))
	case ir.KindUnion:
		return "json is JsonObject"
	}
	return "true"
}

// constraints collects an object's required keys and the values of its single-valued string
// enum fields (constants), looking one level into required object fields.
func (g *gen) constraints(t *ir.Type, path []string, depth int, required, consts *[]string) {
	for _, f := range t.Fields {
		if !f.Required {
			continue
		}
		p := append(append([]string{}, path...), f.Name)
		if len(path) == 0 {
			*required = append(*required, str(f.Name))
		}
		r := g.resolve(f.Type)
		if r.Kind != ir.RefNamed {
			continue
		}
		ft := g.types[r.Ref]
		switch {
		case ft.Kind == ir.KindEnum && len(ft.Values) == 1 && ft.EnumBase != "integer":
			quoted := make([]string, len(p))
			for i, s := range p {
				quoted[i] = str(s)
			}
			*consts = append(*consts, fmt.Sprintf("listOf(%s) to %s", strings.Join(quoted, ", "), str(fmt.Sprint(ft.Values[0].Value))))
		case ft.Kind == ir.KindObject && depth < 1:
			g.constraints(ft, p, depth+1, required, consts)
		}
	}
}
