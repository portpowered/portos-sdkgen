package golang

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

// gen holds the indexed IR shared by every file the emitter writes.
type gen struct {
	doc        *ir.Document
	importBase string
	types      map[string]*ir.Type
	// ptrEdges marks required object fields that must be pointers to break a value cycle,
	// keyed by "<type>.<field wire name>".
	ptrEdges map[string]bool
	// fieldNames maps "<type>.<field wire name>" to the Go field name.
	fieldNames map[string]string
}

func newGen(doc *ir.Document, importBase string) *gen {
	g := &gen{doc: doc, importBase: importBase, types: map[string]*ir.Type{}, ptrEdges: map[string]bool{}, fieldNames: map[string]string{}}
	for i := range doc.Types {
		g.types[doc.Types[i].Name] = &doc.Types[i]
	}
	g.findCycles()
	for i := range doc.Types {
		t := &doc.Types[i]
		if t.Kind != ir.KindObject {
			continue
		}
		used := idents{"AdditionalProperties": t.AdditionalProperties != nil}
		for _, f := range t.Fields {
			n := pascal(f.Name)
			if n == "" {
				n = "Field"
			}
			g.fieldNames[t.Name+"."+f.Name] = used.unique(n)
		}
	}
	return g
}

// resolve follows aliases to the final non-alias reference.
func (g *gen) resolve(r ir.TypeRef) ir.TypeRef {
	for i := 0; i < 64 && r.Kind == ir.RefNamed; i++ {
		t := g.types[r.Ref]
		if t == nil || t.Kind != ir.KindAlias || t.Target == nil {
			return r
		}
		r = *t.Target
	}
	return r
}

// valueObject returns the object type a reference embeds by value, if any.
func (g *gen) valueObject(r ir.TypeRef) string {
	r = g.resolve(r)
	if r.Kind == ir.RefNamed {
		if t := g.types[r.Ref]; t != nil && t.Kind == ir.KindObject {
			return t.Name
		}
	}
	return ""
}

// findCycles marks required by-value object fields that close a cycle.
func (g *gen) findCycles() {
	edges := map[string][]string{}
	for _, t := range g.doc.Types {
		if t.Kind != ir.KindObject {
			continue
		}
		for _, f := range t.Fields {
			if !f.Required || f.Nullable || f.Type.Nullable {
				continue
			}
			if u := g.valueObject(f.Type); u != "" {
				edges[t.Name] = append(edges[t.Name], u)
			}
		}
	}
	reaches := func(from, to string) bool {
		seen := map[string]bool{}
		stack := []string{from}
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if n == to {
				return true
			}
			if seen[n] {
				continue
			}
			seen[n] = true
			stack = append(stack, edges[n]...)
		}
		return false
	}
	for _, t := range g.doc.Types {
		if t.Kind != ir.KindObject {
			continue
		}
		for _, f := range t.Fields {
			if !f.Required || f.Nullable || f.Type.Nullable {
				continue
			}
			if u := g.valueObject(f.Type); u != "" && reaches(u, t.Name) {
				g.ptrEdges[t.Name+"."+f.Name] = true
			}
		}
	}
}

// goType renders a TypeRef; q is the models qualifier ("" inside models, "models." elsewhere).
func goType(r ir.TypeRef, q string) string {
	switch r.Kind {
	case ir.RefPrimitive:
		switch r.Primitive {
		case "string":
			return "string"
		case "integer":
			if r.Format == "int32" {
				return "int32"
			}
			return "int64"
		case "number":
			if r.Format == "float" {
				return "float32"
			}
			return "float64"
		case "boolean":
			return "bool"
		case "binary":
			return "[]byte"
		default:
			return "any"
		}
	case ir.RefNamed:
		return q + typeName(r.Ref)
	case ir.RefArray:
		if r.Items == nil {
			return "[]any"
		}
		return "[]" + goType(*r.Items, q)
	case ir.RefMap:
		if r.Values == nil {
			return "map[string]any"
		}
		return "map[string]" + goType(*r.Values, q)
	}
	return "any"
}

// shape classifies what a reference is in Go after resolving aliases.
type shape int

const (
	shapeScalar  shape = iota // string, number, bool, enum: optional -> pointer
	shapeStruct               // object: optional -> pointer
	shapeUnion                // union struct: optional -> omitzero
	shapeNilable              // slice, map, any: optional -> omitempty
)

func (g *gen) shapeOf(r ir.TypeRef) shape {
	r = g.resolve(r)
	switch r.Kind {
	case ir.RefArray, ir.RefMap:
		return shapeNilable
	case ir.RefPrimitive:
		if r.Primitive == "any" || r.Primitive == "binary" || r.Primitive == "" {
			return shapeNilable
		}
		switch r.Primitive {
		case "string", "integer", "number", "boolean":
			return shapeScalar
		}
		return shapeNilable
	case ir.RefNamed:
		t := g.types[r.Ref]
		if t == nil {
			return shapeNilable
		}
		switch t.Kind {
		case ir.KindObject:
			return shapeStruct
		case ir.KindUnion:
			return shapeUnion
		case ir.KindEnum:
			return shapeScalar
		}
	}
	return shapeNilable
}

// fieldGo returns the Go type and JSON tag options of an object field.
func (g *gen) fieldGo(t *ir.Type, f ir.Field, q string) (typ, tagOpt string) {
	base := goType(f.Type, q)
	if f.Nullable || f.Type.Nullable {
		if f.Required {
			return q + "Opt[" + base + "]", ""
		}
		return q + "Opt[" + base + "]", ",omitzero"
	}
	sh := g.shapeOf(f.Type)
	if f.Required {
		if g.ptrEdges[t.Name+"."+f.Name] {
			return "*" + base, ""
		}
		return base, ""
	}
	switch sh {
	case shapeNilable:
		return base, ",omitempty"
	case shapeUnion:
		return base, ",omitzero"
	}
	return "*" + base, ",omitempty"
}

func (g *gen) emitModels(files map[string]*goFile) {
	objects := newFile("models")
	enums := newFile("models")
	unions := newFile("models")
	aliases := newFile("models")
	for i := range g.doc.Types {
		t := &g.doc.Types[i]
		switch t.Kind {
		case ir.KindObject:
			g.writeObject(objects, t)
		case ir.KindEnum:
			g.writeEnum(enums, t)
		case ir.KindUnion:
			g.writeUnion(unions, t)
		case ir.KindAlias:
			g.writeAlias(aliases, t)
		}
	}
	files["models/objects.go"] = objects
	files["models/enums.go"] = enums
	files["models/unions.go"] = unions
	files["models/aliases.go"] = aliases
	opt := newFile("models")
	opt.use("encoding/json")
	opt.WriteString(optSource)
	files["models/opt.go"] = opt
	doc := newFile("models")
	doc.pkgDoc = `Package models holds the Port OS API and capability types generated from the contract.

Optional fields are pointers (or nil-able slices and maps); fields that may also be JSON null use
Opt[T], which tells absent, null and a value apart. Enums are open string types: unknown values
decode and re-encode unchanged. Unions keep their raw JSON, so unknown variants round-trip.`
	files["models/doc.go"] = doc
}

func (g *gen) writeObject(b *goFile, t *ir.Type) {
	name := typeName(t.Name)
	b.WriteString(docComment(name, t.Description, "", t.Deprecated))
	fmt.Fprintf(b, "type %s struct {\n", name)
	for _, f := range t.Fields {
		fn := g.fieldNames[t.Name+"."+f.Name]
		typ, opt := g.fieldGo(t, f, "")
		desc := f.Description
		if f.ReadOnly {
			desc = strings.TrimSpace(desc + "\n\nRead-only: set by the server.")
		}
		if desc != "" {
			b.WriteString(comment(desc, "\t"))
		}
		if f.Deprecated {
			if desc != "" {
				b.WriteString("\t//\n")
			}
			b.WriteString("\t// Deprecated: the Port OS contract marks this field as deprecated.\n")
		}
		fmt.Fprintf(b, "\t%s %s `json:%s`\n", fn, typ, strconv.Quote(f.Name+opt))
	}
	if t.AdditionalProperties != nil {
		b.WriteString("\t// AdditionalProperties holds the keys not declared above; they round-trip unchanged.\n")
		fmt.Fprintf(b, "\tAdditionalProperties map[string]%s `json:\"-\"`\n", goType(*t.AdditionalProperties, ""))
	}
	b.WriteString("}\n\n")
	if t.AdditionalProperties == nil {
		return
	}
	b.use("encoding/json")
	b.use("sort")
	known := make([]string, 0, len(t.Fields))
	for _, f := range t.Fields {
		known = append(known, strconv.Quote(f.Name))
	}
	vt := goType(*t.AdditionalProperties, "")
	fmt.Fprintf(b, `// MarshalJSON encodes the declared fields followed by AdditionalProperties in key order.
func (v %[1]s) MarshalJSON() ([]byte, error) {
	type plain %[1]s
	out, err := json.Marshal(plain(v))
	if err != nil || len(v.AdditionalProperties) == 0 {
		return out, err
	}
	keys := make([]string, 0, len(v.AdditionalProperties))
	for k := range v.AdditionalProperties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out = out[:len(out)-1]
	for _, k := range keys {
		kb, _ := json.Marshal(k)
		vb, err := json.Marshal(v.AdditionalProperties[k])
		if err != nil {
			return nil, err
		}
		if len(out) > 1 {
			out = append(out, ',')
		}
		out = append(append(append(out, kb...), ':'), vb...)
	}
	return append(out, '}'), nil
}

// UnmarshalJSON decodes the declared fields and keeps every other key in AdditionalProperties.
func (v *%[1]s) UnmarshalJSON(data []byte) error {
	type plain %[1]s
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	for _, k := range []string{%[2]s} {
		delete(all, k)
	}
	p.AdditionalProperties = nil
	if len(all) > 0 {
		p.AdditionalProperties = make(map[string]%[3]s, len(all))
		for k, raw := range all {
			var x %[3]s
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			p.AdditionalProperties[k] = x
		}
	}
	*v = %[1]s(p)
	return nil
}

`, name, strings.Join(known, ", "), vt)
}

func enumValueName(typ string, v any, i int) string {
	switch x := v.(type) {
	case string:
		if x == "" {
			return typ + "Empty"
		}
		if p := pascalWords(x); p != "" {
			return typ + p
		}
		return fmt.Sprintf("%sValue%d", typ, i)
	case float64:
		n := int64(x)
		if n < 0 {
			return fmt.Sprintf("%sNeg%d", typ, -n)
		}
		return fmt.Sprintf("%s%d", typ, n)
	}
	return fmt.Sprintf("%sValue%d", typ, i)
}

func enumLiteral(v any) string {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x)
	case float64:
		return strconv.FormatInt(int64(x), 10)
	}
	return strconv.Quote(fmt.Sprint(v))
}

func (g *gen) writeEnum(b *goFile, t *ir.Type) {
	name := typeName(t.Name)
	base := "string"
	if t.EnumBase == "integer" {
		base = "int64"
	}
	b.WriteString(docComment(name, t.Description, "", t.Deprecated))
	b.WriteString("//\n// The enum is open: values not listed below decode and re-encode unchanged.\n")
	fmt.Fprintf(b, "type %s %s\n\n", name, base)
	if len(t.Values) == 0 {
		return
	}
	used := idents{}
	var consts []string
	b.WriteString("const (\n")
	for i, v := range t.Values {
		cn := used.unique(enumValueName(name, v.Value, i))
		if g.globalTaken(cn, t.Name) {
			cn = used.unique(cn + "Value")
		}
		consts = append(consts, cn)
		if v.Description != "" {
			b.WriteString(comment(v.Description, "\t"))
		}
		if v.Deprecated {
			b.WriteString("\t// Deprecated: the Port OS contract marks this value as deprecated.\n")
		}
		fmt.Fprintf(b, "\t%s %s = %s\n", cn, name, enumLiteral(v.Value))
	}
	b.WriteString(")\n\n")
	b.use("slices")
	fmt.Fprintf(b, "// Known%[1]sValues lists the values of %[1]s this SDK was generated with.\nfunc Known%[1]sValues() []%[1]s {\n\treturn []%[1]s{%[2]s}\n}\n\n", name, strings.Join(consts, ", "))
	fmt.Fprintf(b, "// IsKnown reports whether v is one of the values this SDK was generated with.\nfunc (v %[1]s) IsKnown() bool {\n\treturn slices.Contains(Known%[1]sValues(), v)\n}\n\n", name)
}

// globalTaken reports whether a constant name would collide with a type name in models.
func (g *gen) globalTaken(name, self string) bool {
	if name == typeName(self) {
		return true
	}
	if _, ok := g.types[name]; ok {
		return true
	}
	return reservedModelNames[name]
}

// variantName is the accessor suffix for a union variant.
func variantName(r ir.TypeRef) string {
	switch r.Kind {
	case ir.RefNamed:
		return typeName(r.Ref)
	case ir.RefPrimitive:
		switch goType(r, "") {
		case "string":
			return "String"
		case "int64", "int32":
			return "Integer"
		case "float64", "float32":
			return "Number"
		case "bool":
			return "Boolean"
		case "[]byte":
			return "Binary"
		}
		return "Any"
	case ir.RefArray:
		if r.Items == nil {
			return "List"
		}
		return variantName(*r.Items) + "List"
	case ir.RefMap:
		if r.Values == nil {
			return "Map"
		}
		return variantName(*r.Values) + "Map"
	}
	return "Variant"
}

func (g *gen) writeUnion(b *goFile, t *ir.Type) {
	name := typeName(t.Name)
	b.WriteString(docComment(name, t.Description, "", t.Deprecated))
	b.WriteString("//\n// The union is open: it keeps the raw JSON, so a variant this SDK does not know round-trips unchanged.\n")
	b.use("encoding/json")
	fmt.Fprintf(b, "type %s struct {\n\traw json.RawMessage\n}\n\n", name)
	fmt.Fprintf(b, `// %[1]sFromRaw wraps raw JSON as a %[1]s without checking it.
func %[1]sFromRaw(raw json.RawMessage) %[1]s {
	return %[1]s{raw: append(json.RawMessage(nil), raw...)}
}

// Raw returns the JSON of the value as received or built.
func (u %[1]s) Raw() json.RawMessage { return u.raw }

// IsZero reports whether the union holds no value (absent from its parent).
func (u %[1]s) IsZero() bool { return len(u.raw) == 0 }

// MarshalJSON writes the raw JSON (null when unset).
func (u %[1]s) MarshalJSON() ([]byte, error) {
	if len(u.raw) == 0 {
		return []byte("null"), nil
	}
	return u.raw, nil
}

// UnmarshalJSON keeps a copy of the raw JSON.
func (u *%[1]s) UnmarshalJSON(data []byte) error {
	u.raw = append(json.RawMessage(nil), data...)
	return nil
}

`, name)
	var tags map[string][]string // variant type -> tags
	if t.Discriminator != nil {
		tags = map[string][]string{}
		keys := make([]string, 0, len(t.Discriminator.Mapping))
		for k := range t.Discriminator.Mapping {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := t.Discriminator.Mapping[k]
			tags[v] = append(tags[v], k)
		}
		fmt.Fprintf(b, `// Discriminator returns the value of the %[2]q property, or "" when absent.
func (u %[1]s) Discriminator() string {
	var probe struct {
		Tag json.RawMessage `+"`json:%[3]s`"+`
	}
	if json.Unmarshal(u.raw, &probe) != nil || len(probe.Tag) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(probe.Tag, &s) == nil {
		return s
	}
	return string(probe.Tag)
}

`, name, t.Discriminator.Property, strconv.Quote(t.Discriminator.Property))
	}
	used := idents{"Raw": true, "IsZero": true, "MarshalJSON": true, "UnmarshalJSON": true, "Discriminator": true}
	for _, v := range t.Variants {
		vn := used.unique(variantName(v))
		vt := goType(v, "")
		var vtags []string
		if tags != nil && v.Kind == ir.RefNamed {
			vtags = tags[v.Ref]
		}
		fmt.Fprintf(b, "// As%[2]s decodes the value as the %[3]s variant.\nfunc (u %[1]s) As%[2]s() (%[3]s, error) {\n\tvar v %[3]s\n", name, vn, vt)
		if len(vtags) > 0 {
			b.use("fmt")
			quoted := make([]string, len(vtags))
			for i, s := range vtags {
				quoted[i] = strconv.Quote(s)
			}
			fmt.Fprintf(b, "\tswitch tag := u.Discriminator(); tag {\n\tcase %s:\n\tdefault:\n\t\treturn v, fmt.Errorf(\"%s: variant %%q is not %s\", tag)\n\t}\n", strings.Join(quoted, ", "), name, vn)
		}
		b.WriteString("\terr := json.Unmarshal(u.raw, &v)\n\treturn v, err\n}\n\n")
		fmt.Fprintf(b, "// %[1]sFrom%[2]s builds a %[1]s holding the %[3]s variant.\nfunc %[1]sFrom%[2]s(v %[3]s) (%[1]s, error) {\n\traw, err := json.Marshal(v)\n\tif err != nil {\n\t\treturn %[1]s{}, err\n\t}\n", name, vn, vt)
		if len(vtags) == 1 && g.shapeOf(v) == shapeStruct {
			fmt.Fprintf(b, `	var probe map[string]json.RawMessage
	if json.Unmarshal(raw, &probe) == nil {
		if tag, ok := probe[%[1]s]; !ok || string(tag) == "\"\"" || string(tag) == "null" {
			probe[%[1]s], _ = json.Marshal(%[2]s)
			raw, err = json.Marshal(probe)
			if err != nil {
				return %[3]s{}, err
			}
		}
	}
`, strconv.Quote(t.Discriminator.Property), strconv.Quote(vtags[0]), name)
		}
		fmt.Fprintf(b, "\treturn %s{raw: raw}, nil\n}\n\n", name)
	}
}

func (g *gen) writeAlias(b *goFile, t *ir.Type) {
	name := typeName(t.Name)
	b.WriteString(docComment(name, t.Description, "", t.Deprecated))
	if t.Target == nil {
		fmt.Fprintf(b, "type %s = any\n\n", name)
		return
	}
	target := goType(*t.Target, "")
	if t.Target.Kind == ir.RefNamed || target == "any" {
		fmt.Fprintf(b, "type %s = %s\n\n", name, target)
		return
	}
	fmt.Fprintf(b, "type %s %s\n\n", name, target)
}

const optSource = `// Opt is a field that can be absent, JSON null, or a value. The zero Opt is absent and is
// left out of the JSON when its field is tagged omitzero.
type Opt[T any] struct {
	value T
	state uint8 // 0 absent, 1 null, 2 value
}

// Some returns an Opt holding v.
func Some[T any](v T) Opt[T] { return Opt[T]{value: v, state: 2} }

// Null returns an Opt that encodes as JSON null.
func Null[T any]() Opt[T] { return Opt[T]{state: 1} }

// Get returns the value and whether there is one (false when absent or null).
func (o Opt[T]) Get() (T, bool) { return o.value, o.state == 2 }

// Or returns the value, or def when absent or null.
func (o Opt[T]) Or(def T) T {
	if o.state == 2 {
		return o.value
	}
	return def
}

// IsNull reports whether the field was JSON null.
func (o Opt[T]) IsNull() bool { return o.state == 1 }

// IsSet reports whether the field was present (null or a value).
func (o Opt[T]) IsSet() bool { return o.state != 0 }

// IsZero reports whether the field is absent; omitzero uses it.
func (o Opt[T]) IsZero() bool { return o.state == 0 }

// MarshalJSON encodes the value, or null when absent or null.
func (o Opt[T]) MarshalJSON() ([]byte, error) {
	if o.state != 2 {
		return []byte("null"), nil
	}
	return json.Marshal(o.value)
}

// UnmarshalJSON decodes null or a value.
func (o *Opt[T]) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		var zero T
		o.value, o.state = zero, 1
		return nil
	}
	if err := json.Unmarshal(data, &o.value); err != nil {
		return err
	}
	o.state = 2
	return nil
}
`
