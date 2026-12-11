package rust

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

const derives = "#[derive(Clone, Debug, Default, PartialEq, serde::Serialize, serde::Deserialize)]"

// modelsFile renders models.rs and envelopes.rs (the types only raw unions reach, plus
// those unions' variant impls), so the envelopes can sit behind a feature.
func (g *gen) modelsFile() (models, envelopes string) {
	var w, e writer
	w.raw(header)
	w.line(0, "//! Models for every type in the Port OS contract.")
	w.line(0, "//!")
	w.line(0, "//! Objects decode leniently: a missing field takes its default and unknown fields are ignored.")
	w.line(0, "//! Enums and unions are open: an unknown value or variant is kept (`Unknown`) and written back unchanged.")
	w.line(0, "//! Per-message capability envelopes are in `envelopes` (feature `envelopes`), re-exported here.")
	w.line(0, "")
	w.line(0, "#[cfg(feature = \"envelopes\")]")
	w.line(0, "mod envelopes;")
	w.line(0, "#[cfg(feature = \"envelopes\")]")
	w.line(0, "pub use envelopes::*;")
	e.raw(header)
	e.line(0, "//! The per-message capability envelopes: typed variants of the raw capability message unions.")
	e.line(0, "")
	e.line(0, "#[allow(unused_imports)]")
	e.line(0, "use super::*;")
	for i := range g.doc.Types {
		t := &g.doc.Types[i]
		out := &w
		if g.envelope[t.Name] {
			out = &e
		}
		out.line(0, "")
		switch t.Kind {
		case ir.KindObject:
			g.object(out, t)
		case ir.KindEnum:
			g.enum(out, t)
		case ir.KindUnion:
			g.union(out, &e, t)
		case ir.KindAlias:
			g.alias(out, t)
		default:
			out.line(0, "// %s: unsupported kind %q", t.Name, t.Kind)
		}
	}
	return w.String(), e.String()
}

func typeDocs(w *writer, indent int, t *ir.Type) {
	w.docs(indent, "///", t.Description)
	if t.Description != "" {
		w.line(indent, "///")
	}
	w.line(indent, "/// Source: `%s`.", strings.ReplaceAll(t.Source, "`", "'"))
	if t.Deprecated {
		w.line(indent, "#[deprecated]")
	}
}

// fieldInfo is one object field as Rust sees it.
type fieldInfo struct {
	f     ir.Field
	ident string
	ty    string // full Rust type, Option wrapping included
	depth int    // Option layers around the value: 0, 1, or 2 (optional and nullable)
	boxed bool
}

func (g *gen) fields(t *ir.Type, prefix string) []fieldInfo {
	u := newUniquer("_")
	var out []fieldInfo
	for _, f := range t.Fields {
		fi := fieldInfo{f: f, ident: ident(u.name(snake(f.Name)))}
		inner := f.Type
		nullable := f.Nullable || inner.Nullable
		inner.Nullable = false
		fi.ty = g.rtype(inner, prefix)
		if g.boxed[t.Name+"\x00"+f.Name] {
			fi.ty = "Box<" + fi.ty + ">"
			fi.boxed = true
		}
		switch {
		case f.Required && !nullable:
		case f.Required || !nullable:
			fi.ty, fi.depth = "Option<"+fi.ty+">", 1
		default:
			fi.ty, fi.depth = "Option<Option<"+fi.ty+">>", 2
		}
		out = append(out, fi)
	}
	return out
}

func (g *gen) object(w *writer, t *ir.Type) {
	name := g.names[t.Name]
	typeDocs(w, 0, t)
	w.line(0, derives)
	w.line(0, "#[serde(default)]")
	fields := g.fields(t, "")
	if len(fields) == 0 && t.AdditionalProperties == nil {
		w.line(0, "pub struct %s {}", name)
		return
	}
	w.line(0, "pub struct %s {", name)
	taken := map[string]bool{}
	for _, fi := range fields {
		taken[fi.ident] = true
		g.field(w, fi)
	}
	if t.AdditionalProperties != nil {
		extra := "extra"
		for i := 2; taken[extra]; i++ {
			extra = fmt.Sprintf("extra_%d", i)
		}
		w.line(1, "/// Additional properties beyond the named fields.")
		w.line(1, "#[serde(flatten)]")
		w.line(1, "pub %s: std::collections::BTreeMap<String, %s>,", extra, g.rtype(*t.AdditionalProperties, ""))
	}
	w.line(0, "}")
}

func (g *gen) field(w *writer, fi fieldInfo) {
	f := fi.f
	w.docs(1, "///", f.Description)
	var notes []string
	if f.Default != nil {
		notes = append(notes, fmt.Sprintf("Default: `%s`.", strings.ReplaceAll(jsonText(f.Default), "`", "'")))
	}
	if f.ReadOnly {
		notes = append(notes, "Read-only: set by the server.")
	}
	if f.WriteOnly {
		notes = append(notes, "Write-only: never returned by the server.")
	}
	if len(notes) > 0 {
		if f.Description != "" {
			w.line(1, "///")
		}
		w.line(1, "/// %s", strings.Join(notes, " "))
	}
	if f.Deprecated {
		w.line(1, "#[deprecated]")
	}
	var attrs []string
	if strings.TrimPrefix(fi.ident, "r#") != f.Name {
		attrs = append(attrs, "rename = "+rustString(f.Name))
	}
	if fi.depth > 0 && !f.Required {
		attrs = append(attrs, `skip_serializing_if = "Option::is_none"`)
	}
	if fi.depth == 2 {
		attrs = append(attrs, `with = "crate::runtime::nullable"`)
	}
	if len(attrs) > 0 {
		w.line(1, "#[serde(%s)]", strings.Join(attrs, ", "))
	}
	w.line(1, "pub %s: %s,", fi.ident, fi.ty)
}

func (g *gen) enum(w *writer, t *ir.Type) {
	macro := "open_enum"
	if t.EnumBase == "integer" {
		macro = "open_int_enum"
	}
	w.line(0, "crate::runtime::%s! {", macro)
	typeDocs(w, 1, t)
	w.line(1, "pub enum %s {", g.names[t.Name])
	u := newUniquer("", "Unknown")
	for _, v := range t.Values {
		w.docs(2, "///", v.Description)
		if v.Deprecated {
			w.line(2, "#[deprecated]")
		}
		if t.EnumBase == "integer" {
			n := jsonText(v.Value)
			w.line(2, "%s = %s,", u.name(intVariant(n)), n)
		} else {
			s := fmt.Sprint(v.Value)
			w.line(2, "%s = %s,", u.name(variantIdent(s)), rustString(s))
		}
	}
	w.line(1, "}")
	w.line(0, "}")
}

// variantIdent is the PascalCase variant for a string value; "Self" is a keyword.
func variantIdent(value string) string {
	n := pascal(value)
	if n == "Self" {
		return "SelfValue"
	}
	return n
}

func intVariant(n string) string {
	if strings.HasPrefix(n, "-") {
		return "Neg" + n[1:]
	}
	return "V" + n
}

func (g *gen) alias(w *writer, t *ir.Type) {
	target := ir.TypeRef{Kind: ir.RefPrimitive, Primitive: "any"}
	if t.Target != nil {
		target = *t.Target
	}
	if g.newtype[t.Name] {
		typeDocs(w, 0, t)
		w.line(0, derives)
		w.line(0, "#[serde(transparent)]")
		w.line(0, "pub struct %s(pub %s);", g.names[t.Name], g.rtype(target, ""))
		return
	}
	typeDocs(w, 0, t)
	w.line(0, "pub type %s = %s;", g.names[t.Name], g.rtype(target, ""))
}

// variant is one union member as Rust sees it.
type variant struct {
	name  string
	ty    string // payload type (boxed if needed)
	boxed bool
	ref   ir.TypeRef
	tags  []string
}

func (g *gen) variants(t *ir.Type) []variant {
	u := newUniquer("", "Unknown")
	tags := map[string][]string{}
	if t.Discriminator != nil {
		for tag, target := range t.Discriminator.Mapping {
			tags[target] = append(tags[target], tag)
		}
	}
	var out []variant
	for i, r := range t.Variants {
		v := variant{ref: r, ty: g.rtype(r, "")}
		v.name = u.name(variantName(g, r))
		if g.boxed[fmt.Sprintf("%s\x00%d", t.Name, i)] {
			v.ty, v.boxed = "Box<"+v.ty+">", true
		}
		if r.Kind == ir.RefNamed {
			v.tags = tags[r.Ref]
			sort.Strings(v.tags)
		}
		out = append(out, v)
	}
	return out
}

func variantName(g *gen, r ir.TypeRef) string {
	base := ""
	switch r.Kind {
	case ir.RefNamed:
		base = g.names[r.Ref]
	case ir.RefArray:
		base = "List"
		if r.Items != nil {
			base = variantName(g, *r.Items) + "List"
		}
	case ir.RefMap:
		base = "Map"
		if r.Values != nil {
			base = variantName(g, *r.Values) + "Map"
		}
	default:
		base = pascal(r.Primitive)
	}
	if r.Nullable {
		base = "Optional" + base
	}
	return base
}

func (g *gen) union(w, envelopes *writer, t *ir.Type) {
	name := g.names[t.Name]
	vs := g.variants(t)
	if g.raw[t.Name] {
		g.rawUnion(w, envelopes, t, vs)
		return
	}
	typeDocs(w, 0, t)
	w.line(0, "#[derive(Clone, Debug, PartialEq)]")
	w.line(0, "#[non_exhaustive]")
	w.line(0, "pub enum %s {", name)
	for _, v := range vs {
		w.line(1, "%s(%s),", v.name, v.ty)
	}
	w.line(1, "/// A variant this SDK version does not know, kept as raw JSON and written back unchanged.")
	w.line(1, "Unknown(serde_json::Value),")
	w.line(0, "}")
	w.line(0, "")
	w.line(0, "impl Default for %s {", name)
	w.line(1, "fn default() -> Self {")
	w.line(2, "Self::Unknown(serde_json::Value::Null)")
	w.line(1, "}")
	w.line(0, "}")
	w.line(0, "")
	w.line(0, "impl serde::Serialize for %s {", name)
	w.line(1, "fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {")
	w.line(2, "match self {")
	for _, v := range vs {
		w.line(3, "Self::%s(v) => serde::Serialize::serialize(v, serializer),", v.name)
	}
	w.line(3, "Self::Unknown(v) => serde::Serialize::serialize(v, serializer),")
	w.line(2, "}")
	w.line(1, "}")
	w.line(0, "}")
	w.line(0, "")
	w.line(0, "impl<'de> serde::Deserialize<'de> for %s {", name)
	w.line(1, "fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {")
	w.line(2, "let value = <serde_json::Value as serde::Deserialize>::deserialize(deserializer)?;")
	w.line(2, "Ok(Self::from_value(value))")
	w.line(1, "}")
	w.line(0, "}")
	w.line(0, "")
	g.unionFromValue(w, t, vs)
}

func (g *gen) unionFromValue(w *writer, t *ir.Type, vs []variant) {
	w.line(0, "impl %s {", g.names[t.Name])
	w.line(1, "/// Picks the variant for a JSON value; anything that fits none is kept as [`Self::Unknown`].")
	w.line(1, "#[must_use]")
	w.line(1, "pub fn from_value(value: serde_json::Value) -> Self {")
	if t.Discriminator != nil {
		w.line(2, "let tag = crate::runtime::union::tag(&value, %s);", rustString(t.Discriminator.Property))
		w.line(2, "match tag.as_deref() {")
		for _, v := range vs {
			if len(v.tags) == 0 {
				continue
			}
			quoted := make([]string, len(v.tags))
			for i, tag := range v.tags {
				quoted[i] = rustString(tag)
			}
			w.line(3, "Some(%s) => {", strings.Join(quoted, " | "))
			w.line(4, "return crate::runtime::union::decode(&value).map_or(Self::Unknown(value), %s);", wrapCtor(v))
			w.line(3, "}")
		}
		w.line(3, "Some(_) => return Self::Unknown(value),")
		w.line(3, "None => {}")
		w.line(2, "}")
	}
	for _, v := range vs {
		w.line(2, "if %s", g.check(v.ref, 0))
		w.line(3, "&& let Some(v) = crate::runtime::union::decode(&value)")
		w.line(2, "{")
		if v.boxed {
			w.line(3, "return Self::%s(Box::new(v));", v.name)
		} else {
			w.line(3, "return Self::%s(v);", v.name)
		}
		w.line(2, "}")
	}
	w.line(2, "Self::Unknown(value)")
	w.line(1, "}")
	w.line(0, "}")
}

func wrapCtor(v variant) string {
	if v.boxed {
		return fmt.Sprintf("|v| Self::%s(Box::new(v))", v.name)
	}
	return "Self::" + v.name
}

// check renders a cheap structural test that `value` (a &serde_json::Value or
// serde_json::Value in scope) could be the referenced type, used to pick untagged
// union variants before decoding.
func (g *gen) check(r ir.TypeRef, depth int) string {
	c := g.checkNonNull(r, depth)
	if r.Nullable {
		return "(value.is_null() || " + c + ")"
	}
	return c
}

func (g *gen) checkNonNull(r ir.TypeRef, depth int) string {
	switch r.Kind {
	case ir.RefArray:
		return "value.is_array()"
	case ir.RefMap:
		return "value.is_object()"
	case ir.RefPrimitive:
		switch r.Primitive {
		case "string", "binary":
			return "value.is_string()"
		case "integer":
			return "(value.is_i64() || value.is_u64())"
		case "number":
			return "value.is_number()"
		case "boolean":
			return "value.is_boolean()"
		}
		return "true"
	}
	t := g.types[r.Ref]
	switch t.Kind {
	case ir.KindAlias:
		if g.newtype[t.Name] || t.Target == nil || depth > 8 {
			return "true"
		}
		return g.check(*t.Target, depth+1)
	case ir.KindEnum:
		return g.enumCheck(t)
	case ir.KindObject:
		return g.objectCheck(t)
	}
	return "true"
}

func (g *gen) enumCheck(t *ir.Type) string {
	vals := make([]string, len(t.Values))
	for i, v := range t.Values {
		if t.EnumBase == "integer" {
			vals[i] = jsonText(v.Value)
		} else {
			vals[i] = rustString(fmt.Sprint(v.Value))
		}
	}
	if t.EnumBase == "integer" {
		return fmt.Sprintf("value.as_i64().is_some_and(|v| [%s].contains(&v))", strings.Join(vals, ", "))
	}
	return fmt.Sprintf("value.as_str().is_some_and(|v| [%s].contains(&v))", strings.Join(vals, ", "))
}

// objectCheck requires the object's required keys and the values of its single-value
// enum fields (constants), looking one level into required object fields.
func (g *gen) objectCheck(t *ir.Type) string {
	var required []string
	var consts []string
	g.constraints(t, nil, 0, &required, &consts)
	return fmt.Sprintf("crate::runtime::union::fits(&value, &[%s], &[%s])",
		strings.Join(required, ", "), strings.Join(consts, ", "))
}

func (g *gen) constraints(t *ir.Type, path []string, depth int, required, consts *[]string) {
	for _, f := range t.Fields {
		if !f.Required {
			continue
		}
		p := append(append([]string{}, path...), f.Name)
		if len(path) == 0 {
			*required = append(*required, rustString(f.Name))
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
				quoted[i] = rustString(s)
			}
			*consts = append(*consts, fmt.Sprintf("(&[%s], %s)", strings.Join(quoted, ", "),
				rustString(fmt.Sprint(ft.Values[0].Value))))
		case ft.Kind == ir.KindObject && depth < 1:
			g.constraints(ft, p, depth+1, required, consts)
		}
	}
}

// maxTriedVariants is the most variants a discriminator-less union tries one by one when
// decoding. Larger ones (the capability message unions) stay raw JSON with typed accessors.
const maxTriedVariants = 8

// ambiguous reports whether the structural checks cannot tell some variants apart
// (for example capability envelopes that all require header and body).
func (g *gen) ambiguous(vs []variant) bool {
	seen := map[string]bool{}
	for i, v := range vs {
		c := g.check(v.ref, 0)
		if seen[c] || (c == "true" && i < len(vs)-1) {
			return true
		}
		seen[c] = true
	}
	return false
}

// rawUnion keeps a discriminator-less union that is large or structurally ambiguous as raw
// JSON with typed construction (From<Variant>) and typed reads (decode::<Variant>(), which
// first runs that variant's structural check).
func (g *gen) rawUnion(w, envelopes *writer, t *ir.Type, vs []variant) {
	name := g.names[t.Name]
	typeDocs(w, 0, t)
	w.line(0, "///")
	w.line(0, "/// No discriminator names the variant, so the value is kept as raw JSON: build it")
	w.line(0, "/// with `From<variant>` and read it with [`%s::decode`].", name)
	w.line(0, derives)
	w.line(0, "#[serde(transparent)]")
	w.line(0, "pub struct %s(pub serde_json::Value);", name)
	w.line(0, "")
	w.line(0, "impl %s {", name)
	w.line(1, "/// Decodes the value as one of the variants; `None` when it does not fit that variant.")
	w.line(1, "#[must_use]")
	w.line(1, "pub fn decode<T: crate::UnionVariant<Self>>(&self) -> Option<T> {")
	w.line(2, "if T::fits(&self.0) { crate::runtime::union::decode(&self.0) } else { None }")
	w.line(1, "}")
	w.line(0, "}")
	done := map[string]bool{}
	for _, v := range vs {
		ty := g.rtype(v.ref, "")
		if done[ty] {
			continue
		}
		done[ty] = true
		w := w
		if v.ref.Kind == ir.RefNamed && g.envelope[v.ref.Ref] {
			w = envelopes
		}
		w.line(0, "")
		w.line(0, "impl crate::UnionVariant<%s> for %s {", name, ty)
		w.line(1, "fn fits(value: &serde_json::Value) -> bool {")
		w.line(2, "%s", g.check(v.ref, 0))
		w.line(1, "}")
		w.line(0, "}")
		w.line(0, "")
		w.line(0, "impl From<%s> for %s {", ty, name)
		w.line(1, "fn from(value: %s) -> Self {", ty)
		w.line(2, "Self(crate::runtime::union::encode(&value))")
		w.line(1, "}")
		w.line(0, "}")
	}
}
