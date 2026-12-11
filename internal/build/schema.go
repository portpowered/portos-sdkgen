package build

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

// doc is a JSON document that $ref pointers resolve against: the OpenAPI spec, or one
// capability schema (message, attribute or configuration) whose "#/..." refs are relative
// to the schema itself.
type doc struct {
	root     any
	prefix   string // "" for OpenAPI; "capability:power@1.0/attributes/power" for capability schemas
	rootHint string // name hint of the root (capability schemas only)
	openapi  bool
}

// loc is where a schema sits: its document, JSON pointer segments and name hint.
type loc struct {
	d    *doc
	ptr  []string
	hint string
}

func (l loc) child(hint string, segs ...string) loc {
	p := make([]string, 0, len(l.ptr)+len(segs))
	p = append(p, l.ptr...)
	p = append(p, segs...)
	return loc{d: l.d, ptr: p, hint: hint}
}

// source is the canonical location string of a schema. Single "allOf/<i>" hops are
// dropped so a wrapper and its member share one name.
func (l loc) source() string {
	var segs []string
	for i := 0; i < len(l.ptr); i++ {
		if l.ptr[i] == "allOf" && i+1 < len(l.ptr) {
			i++
			continue
		}
		segs = append(segs, escapePtr(l.ptr[i]))
	}
	p := ""
	if len(segs) > 0 {
		p = "#/" + strings.Join(segs, "/")
	}
	if l.d.openapi {
		if p == "" {
			return "#"
		}
		return p
	}
	return l.d.prefix + p
}

func (l loc) isComponentRoot() bool {
	return l.d.openapi && len(l.ptr) == 3 && l.ptr[0] == "components" && l.ptr[1] == "schemas"
}

func escapePtr(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

func unescapePtr(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
}

type obj = map[string]any

func asObj(v any) obj {
	o, _ := v.(map[string]any)
	return o
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func str(o obj, k string) string {
	s, _ := o[k].(string)
	return s
}

func sortedKeys(o obj) []string {
	ks := make([]string, 0, len(o))
	for k := range o {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func prim(p, format string) ir.TypeRef {
	return ir.TypeRef{Kind: ir.RefPrimitive, Primitive: p, Format: format}
}

func named(name string) ir.TypeRef { return ir.TypeRef{Kind: ir.RefNamed, Ref: name} }

// schemaType returns the JSON-schema type and whether "null" was listed.
func schemaType(s obj) (string, bool) {
	switch t := s["type"].(type) {
	case string:
		return t, false
	case []any:
		out, null := "", false
		for _, v := range t {
			if v == "null" {
				null = true
			} else if vs, ok := v.(string); ok && out == "" {
				out = vs
			}
		}
		return out, null
	}
	return "", false
}

// structural reports whether a schema says anything about shape (vs. a pure constraint such
// as {"required": [...]}).
func structural(s obj) bool {
	for _, k := range []string{"type", "properties", "$ref", "allOf", "oneOf", "anyOf", "enum", "items", "additionalProperties", "const"} {
		if _, ok := s[k]; ok {
			return true
		}
	}
	return false
}

func unionMembers(s obj) (string, []any) {
	for _, k := range []string{"oneOf", "anyOf"} {
		if m := asList(s[k]); len(m) > 0 {
			anyStructural := false
			for _, v := range m {
				if structural(asObj(v)) {
					anyStructural = true
				}
			}
			if anyStructural {
				return k, m
			}
		}
	}
	return "", nil
}

// convert maps a schema at location l to a TypeRef, creating named types as needed.
func (b *builder) convert(n any, l loc) ir.TypeRef {
	s := asObj(n)
	if s == nil {
		return prim("any", "")
	}
	r := b.convert0(s, l)
	if s["nullable"] == true {
		r.Nullable = true
	}
	if _, null := schemaType(s); null {
		r.Nullable = true
	}
	return r
}

func (b *builder) convert0(s obj, l loc) ir.TypeRef {
	if ref, ok := s["$ref"].(string); ok {
		return b.convertRef(ref, l)
	}
	// x-go-type naming an existing component schema on an inline schema means "this is that
	// type" (used for the 198 inline capability-envelope headers, which are MessageHeader).
	if gt := str(s, "x-go-type"); gt != "" && l.d.openapi && !l.isComponentRoot() {
		if _, ok := b.compName[gt]; ok {
			b.ensureComponent(gt)
			return named(b.compName[gt])
		}
	}
	if m := asList(s["allOf"]); len(m) > 0 {
		if len(m) == 1 && s["properties"] == nil {
			return b.convert(m[0], l.child(l.hint, "allOf", "0"))
		}
		return b.namedObject(s, l)
	}
	if k, m := unionMembers(s); k != "" && s["properties"] == nil {
		return b.namedUnion(s, k, m, l)
	}
	t, _ := schemaType(s)
	if _, ok := s["enum"]; ok && t != "boolean" {
		return b.namedEnum(s, l)
	}
	if c, ok := s["const"]; ok && t != "boolean" {
		s2 := obj{"enum": []any{c}}
		for k, v := range s {
			if k != "const" {
				s2[k] = v
			}
		}
		return b.namedEnum(s2, l)
	}
	switch t {
	case "array":
		items := b.convert(s["items"], l.child(l.hint+"Item", "items"))
		return ir.TypeRef{Kind: ir.RefArray, Items: &items}
	case "string":
		if f := str(s, "format"); f == "binary" {
			return prim("binary", f)
		}
		return prim("string", str(s, "format"))
	case "integer", "number", "boolean":
		return prim(t, str(s, "format"))
	}
	_, hasProps := s["properties"]
	addl, hasAddl := s["additionalProperties"]
	if t == "object" || hasProps || hasAddl {
		if hasProps || addl == false {
			return b.namedObject(s, l)
		}
		var v ir.TypeRef
		if ao := asObj(addl); ao != nil {
			v = b.convert(ao, l.child(l.hint+"Value", "additionalProperties"))
		} else {
			v = prim("any", "")
		}
		return ir.TypeRef{Kind: ir.RefMap, Values: &v}
	}
	return prim("any", "")
}

// convertRef resolves a $ref relative to l's document.
func (b *builder) convertRef(ref string, l loc) ir.TypeRef {
	if l.d.openapi {
		const p = "#/components/schemas/"
		if strings.HasPrefix(ref, p) && !strings.Contains(ref[len(p):], "/") {
			c := unescapePtr(ref[len(p):])
			if _, ok := b.compName[c]; !ok {
				b.fail("%s: $ref to missing schema %s", l.source(), ref)
				return prim("any", "")
			}
			b.ensureComponent(c)
			return named(b.compName[c])
		}
	}
	target, tl, err := b.resolve(ref, l.d)
	if err != nil {
		b.fail("%s: %v", l.source(), err)
		return prim("any", "")
	}
	return b.convert(target, tl)
}

// resolve follows a JSON pointer inside d and computes the name hint of the target from
// its path (same rules as the traversal).
func (b *builder) resolve(ref string, d *doc) (any, loc, error) {
	if !strings.HasPrefix(ref, "#") {
		return nil, loc{}, fmt.Errorf("external $ref %q not supported", ref)
	}
	var segs []string
	if p := strings.TrimPrefix(ref, "#"); p != "" {
		for _, s := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
			segs = append(segs, unescapePtr(s))
		}
	}
	node := d.root
	hint := d.rootHint
	i := 0
	if d.openapi {
		if len(segs) < 3 || segs[0] != "components" || segs[1] != "schemas" {
			return nil, loc{}, fmt.Errorf("$ref %q: only #/components/schemas/... is supported", ref)
		}
		c := segs[2]
		if _, ok := b.compName[c]; !ok {
			return nil, loc{}, fmt.Errorf("$ref %q: no such schema", ref)
		}
		hint = b.compName[c]
		node = asObj(asObj(asObj(d.root)["components"])["schemas"])[c]
		i = 3
	}
	for i < len(segs) {
		seg := segs[i]
		o := asObj(node)
		if o == nil {
			return nil, loc{}, fmt.Errorf("$ref %q: path breaks at %q", ref, seg)
		}
		switch seg {
		case "properties":
			if i+1 >= len(segs) {
				return nil, loc{}, fmt.Errorf("$ref %q: dangling properties", ref)
			}
			hint += pascal(segs[i+1])
			node = asObj(o["properties"])[segs[i+1]]
			i += 2
		case "items":
			hint += "Item"
			node = o["items"]
			i++
		case "additionalProperties":
			hint += "Value"
			node = o["additionalProperties"]
			i++
		case "allOf", "oneOf", "anyOf":
			if i+1 >= len(segs) {
				return nil, loc{}, fmt.Errorf("$ref %q: dangling %s", ref, seg)
			}
			idx, err := strconv.Atoi(segs[i+1])
			list := asList(o[seg])
			if err != nil || idx < 0 || idx >= len(list) {
				return nil, loc{}, fmt.Errorf("$ref %q: bad index %q", ref, segs[i+1])
			}
			if seg != "allOf" {
				hint = b.variantHint(hint, o, list, idx)
			}
			node = list[idx]
			i += 2
		default:
			return nil, loc{}, fmt.Errorf("$ref %q: unsupported segment %q", ref, seg)
		}
		if node == nil {
			return nil, loc{}, fmt.Errorf("$ref %q: target not found", ref)
		}
	}
	return node, loc{d: d, ptr: segs, hint: hint}, nil
}

// ensureComponent builds component schema c (once). A component whose schema is not
// itself an object, enum or union becomes an alias type.
func (b *builder) ensureComponent(c string) {
	if b.built[c] {
		return
	}
	b.built[c] = true
	node := asObj(b.schemas[c])
	l := loc{d: b.oas, ptr: []string{"components", "schemas", c}, hint: b.compName[c]}
	r := b.convert(node, l)
	name := b.compName[c]
	if r.Kind == ir.RefNamed && r.Ref == name {
		return
	}
	b.addType(&ir.Type{
		Name:        name,
		Source:      l.source(),
		Kind:        ir.KindAlias,
		Description: str(node, "description"),
		Deprecated:  node["deprecated"] == true,
		Target:      &r,
		Example:     node["example"],
	})
}

func (b *builder) addType(t *ir.Type) {
	if _, dup := b.types[t.Name]; dup {
		b.fail("duplicate type name %s (%s)", t.Name, t.Source)
		return
	}
	b.types[t.Name] = t
}

// newNamed claims a name for l and registers an empty type; it returns false when l was
// already converted (the existing name is returned).
func (b *builder) newNamed(s obj, l loc, kind ir.TypeKind) (*ir.Type, bool) {
	src := l.source()
	if name, ok := b.memo[src]; ok {
		return b.types[name], false
	}
	name := b.names.claim(l.hint, src)
	t := &ir.Type{
		Name:        name,
		Source:      src,
		Kind:        kind,
		Description: str(s, "description"),
		Deprecated:  s["deprecated"] == true,
		Example:     s["example"],
	}
	b.memo[src] = name
	b.addType(t)
	return t, true
}

func (b *builder) namedObject(s obj, l loc) ir.TypeRef {
	t, fresh := b.newNamed(s, l, ir.KindObject)
	if !fresh {
		return named(t.Name)
	}
	fields := map[string]*ir.Field{}
	required := map[string]bool{}
	var addl *ir.TypeRef
	b.collectFields(s, loc{d: l.d, ptr: l.ptr, hint: t.Name}, fields, required, &addl, 0)
	for _, k := range sortedFieldNames(fields) {
		f := fields[k]
		f.Required = required[k]
		t.Fields = append(t.Fields, *f)
	}
	t.AdditionalProperties = addl
	return named(t.Name)
}

func sortedFieldNames(m map[string]*ir.Field) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// collectFields flattens properties, allOf members and $ref'd members into fields.
func (b *builder) collectFields(s obj, l loc, fields map[string]*ir.Field, required map[string]bool, addl **ir.TypeRef, depth int) {
	if depth > 32 {
		b.fail("%s: allOf nesting too deep", l.source())
		return
	}
	if ref, ok := s["$ref"].(string); ok {
		target, tl, err := b.resolveForFields(ref, l)
		if err != nil {
			b.fail("%s: %v", l.source(), err)
			return
		}
		b.collectFields(asObj(target), tl, fields, required, addl, depth+1)
		return
	}
	for i, m := range asList(s["allOf"]) {
		b.collectFields(asObj(m), l.child(l.hint, "allOf", strconv.Itoa(i)), fields, required, addl, depth+1)
	}
	for _, r := range asList(s["required"]) {
		if rs, ok := r.(string); ok {
			required[rs] = true
		}
	}
	props := asObj(s["properties"])
	for _, k := range sortedKeys(props) {
		ps := asObj(props[k])
		ft := b.convert(ps, l.child(l.hint+pascal(k), "properties", k))
		f := &ir.Field{
			Name:        k,
			Description: fieldDescription(ps),
			Type:        ft,
			Nullable:    ft.Nullable,
			Deprecated:  ps["deprecated"] == true,
			ReadOnly:    ps["readOnly"] == true,
			WriteOnly:   ps["writeOnly"] == true,
			Default:     ps["default"],
		}
		fields[k] = f
	}
	switch a := s["additionalProperties"].(type) {
	case map[string]any:
		v := b.convert(a, l.child(l.hint+"Value", "additionalProperties"))
		*addl = &v
	case bool:
		if a {
			v := prim("any", "")
			*addl = &v
		}
	}
}

// resolveForFields resolves an allOf member $ref to the node and location whose fields
// are flattened.
func (b *builder) resolveForFields(ref string, l loc) (any, loc, error) {
	if l.d.openapi {
		const p = "#/components/schemas/"
		if strings.HasPrefix(ref, p) && !strings.Contains(ref[len(p):], "/") {
			c := unescapePtr(ref[len(p):])
			if _, ok := b.compName[c]; !ok {
				return nil, loc{}, fmt.Errorf("$ref to missing schema %s", ref)
			}
			return b.schemas[c], loc{d: b.oas, ptr: []string{"components", "schemas", c}, hint: b.compName[c]}, nil
		}
	}
	return b.resolve(ref, l.d)
}

func fieldDescription(ps obj) string {
	if d := str(ps, "description"); d != "" {
		return d
	}
	return ""
}

func (b *builder) namedEnum(s obj, l loc) ir.TypeRef {
	t, fresh := b.newNamed(s, l, ir.KindEnum)
	if !fresh {
		return named(t.Name)
	}
	st, _ := schemaType(s)
	t.EnumBase = "string"
	if st == "integer" {
		t.EnumBase = "integer"
	}
	descs := asList(s["x-enum-descriptions"])
	for i, v := range asList(s["enum"]) {
		if v == nil {
			continue
		}
		ev := ir.EnumValue{Value: v}
		if i < len(descs) {
			ev.Description, _ = descs[i].(string)
		}
		t.Values = append(t.Values, ev)
	}
	if st == "" {
		if len(t.Values) > 0 {
			if _, isNum := t.Values[0].Value.(json.Number); isNum {
				t.EnumBase = "integer"
			}
		}
	}
	return named(t.Name)
}

// tagProperty returns the property that tags the variants: the discriminator, or else a
// property every object variant declares with a single enum/const value.
func (b *builder) tagProperty(s obj, members []any) string {
	if d := asObj(s["discriminator"]); d != nil {
		return str(d, "propertyName")
	}
	var common map[string]bool
	for _, m := range members {
		mo := b.deref(asObj(m))
		props := asObj(mo["properties"])
		if props == nil {
			return ""
		}
		here := map[string]bool{}
		for k, p := range props {
			if singleValue(asObj(p)) != nil {
				here[k] = true
			}
		}
		if common == nil {
			common = here
		} else {
			for k := range common {
				if !here[k] {
					delete(common, k)
				}
			}
		}
	}
	ks := make([]string, 0, len(common))
	for k := range common {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	if len(ks) > 0 {
		return ks[0]
	}
	return ""
}

// deref follows a component $ref (OpenAPI) one level, for inspection only.
func (b *builder) deref(s obj) obj {
	for i := 0; i < 8 && s != nil; i++ {
		ref, ok := s["$ref"].(string)
		if !ok {
			return s
		}
		const p = "#/components/schemas/"
		if !strings.HasPrefix(ref, p) {
			return s
		}
		s = asObj(b.schemas[unescapePtr(ref[len(p):])])
	}
	return s
}

func singleValue(p obj) any {
	if p == nil {
		return nil
	}
	if c, ok := p["const"]; ok {
		return c
	}
	if e := asList(p["enum"]); len(e) == 1 {
		return e[0]
	}
	return nil
}

func (b *builder) variantHint(unionHint string, s obj, members []any, i int) string {
	v := asObj(members[i])
	if tag := b.tagProperty(s, members); tag != "" {
		if val := singleValue(asObj(asObj(b.deref(v)["properties"])[tag])); val != nil {
			return unionHint + pascal(fmt.Sprint(val))
		}
	}
	if t := str(v, "title"); t != "" {
		return unionHint + pascal(t)
	}
	return unionHint + "Option" + strconv.Itoa(i+1)
}

func (b *builder) namedUnion(s obj, key string, members []any, l loc) ir.TypeRef {
	t, fresh := b.newNamed(s, l, ir.KindUnion)
	if !fresh {
		return named(t.Name)
	}
	for i, m := range members {
		v := b.convert(m, l.child(b.variantHint(t.Name, s, members, i), key, strconv.Itoa(i)))
		t.Variants = append(t.Variants, v)
	}
	d := asObj(s["discriminator"])
	if d == nil {
		return named(t.Name)
	}
	disc := &ir.Discriminator{Property: str(d, "propertyName"), Mapping: map[string]string{}}
	mp := asObj(d["mapping"])
	for _, v := range mp {
		// Mappings that point outside the document (e.g. "SpatialPolygon.yaml", a leftover of
		// the contract's bundling) are ignored; the tag values are derived from the variants.
		ref, _ := v.(string)
		if _, isComp := b.compName[ref]; !strings.HasPrefix(ref, "#") && !(l.d.openapi && isComp) {
			mp = nil
			break
		}
	}
	if len(mp) > 0 {
		for _, k := range sortedKeys(mp) {
			ref, _ := mp[k].(string)
			if !strings.HasPrefix(ref, "#") {
				ref = "#/components/schemas/" + ref
			}
			tr := b.convertRef(ref, l)
			if tr.Kind != ir.RefNamed {
				b.fail("%s: discriminator mapping %s=%s is not a named type", l.source(), k, ref)
				continue
			}
			disc.Mapping[k] = tr.Ref
		}
	} else {
		for i, m := range members {
			if t.Variants[i].Kind != ir.RefNamed {
				continue
			}
			p := asObj(asObj(b.deref(asObj(m))["properties"])[disc.Property])
			vals := asList(p["enum"])
			if c, ok := p["const"]; ok {
				vals = []any{c}
			}
			for _, v := range vals {
				disc.Mapping[fmt.Sprint(v)] = t.Variants[i].Ref
			}
		}
	}
	t.Discriminator = disc
	return named(t.Name)
}
