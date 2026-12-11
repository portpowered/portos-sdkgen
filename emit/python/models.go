package python

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

// modelsModules renders models.py and its stub models.pyi from every IR type in IR order.
//
//   - object -> class X(_Model) with snake_case attributes aliased to wire names; the base
//     model keeps unknown fields (extra="allow") and defers schema building to first use.
//   - enum   -> X = Union[Literal[known...], str]  (open) plus class XValues with constants.
//   - union  -> discriminated: Annotated[Union[Annotated["A", Tag("A")], ..., Unknown], Discriminator]
//     where an unknown tag validates into UnknownVariant (raw fields kept);
//     objects without a discriminator: a RawUnion class (raw JSON plus typed accessors);
//     otherwise Union[A, B, Any] so a value matching no variant is kept as raw JSON.
//   - alias  -> X = <target>.
//
// Creating thousands of pydantic classes and typing objects at import is slow, so models.py
// defines every name inside a function and creates it on first attribute access (module
// __getattr__), together with every type it can reach (_DEPS), so pydantic resolves all
// forward references when it builds the schema. models.pyi holds the same definitions at
// module level for type checkers and IDEs.
//
// Alias definitions are evaluated at import, so every named reference in them is quoted;
// class annotations are lazy (from __future__ import annotations) and resolved by pydantic.
func (g *gen) modelsModules() (py, pyi []byte) {
	var head strings.Builder
	head.WriteString(g.header(fmt.Sprintf("Models for every Port OS API and capability type (%s %s).", g.doc.Contract.Package, g.doc.Contract.Version)))
	head.WriteString("\nimport functools as _functools\nimport re as _re\nimport threading as _threading\nimport typing as _t\n\nimport pydantic as _p\n\n")
	fmt.Fprintf(&head, "from %s._base import Model as _Model\n", g.pkg)
	fmt.Fprintf(&head, "from %s._base import RawUnion as _RawUnion\n", g.pkg)
	fmt.Fprintf(&head, "from %s._base import UnknownVariant as _UnknownVariant\n", g.pkg)
	fmt.Fprintf(&head, "from %s._base import discriminator as _discriminator\n", g.pkg)

	var all []string
	for _, t := range g.doc.Types {
		all = append(all, g.pyName[t.Name])
		if v, ok := g.valuesOf[t.Name]; ok {
			all = append(all, v)
		}
	}
	sort.Strings(all)
	head.WriteString("\n__all__ = [\n")
	for _, n := range all {
		fmt.Fprintf(&head, "    %s,\n", pyStr(n))
	}
	head.WriteString("]\n")

	var lazy, eager strings.Builder
	lazy.WriteString(head.String())
	eager.WriteString(head.String())
	var lazyNames []string
	define := func(name, src string, class bool) {
		lazyNames = append(lazyNames, name)
		fmt.Fprintf(&lazy, "\n\ndef _d_%s() -> _t.Any:\n", name)
		for _, line := range strings.Split(strings.TrimRight(src, "\n"), "\n") {
			if line != "" {
				lazy.WriteString("    " + line)
			}
			lazy.WriteString("\n")
		}
		if class {
			fmt.Fprintf(&lazy, "\n    %s.__qualname__ = %s\n", name, pyStr(name))
		}
		fmt.Fprintf(&lazy, "    return %s\n", name)
	}
	for i := range g.doc.Types {
		t := &g.doc.Types[i]
		name := g.pyName[t.Name]
		var tb strings.Builder
		switch {
		case t.Kind == ir.KindObject:
			g.writeObject(&tb, t)
			define(name, tb.String(), true)
		case t.Kind == ir.KindEnum:
			g.writeEnum(&tb, t)
			src := tb.String()
			split := strings.Index(src, "\n\nclass "+g.valuesOf[t.Name]+":")
			define(name, src[:split], false)
			define(g.valuesOf[t.Name], src[split+2:], true)
		case t.Kind == ir.KindUnion && !g.discriminated(t) && g.allNamedObjects(t):
			g.writeRawUnion(&tb, t)
			define(name, tb.String(), true)
		case t.Kind == ir.KindUnion:
			g.writeUnion(&tb, t)
			define(name, tb.String(), false)
		default:
			g.writeAlias(&tb, t, false)
			define(name, tb.String(), false)
			tb.Reset()
			g.writeAlias(&tb, t, true)
		}
		eager.WriteString("\n\n" + tb.String())
	}

	lazy.WriteString("\n\n_DEFS: _t.Dict[str, _t.Callable[[], _t.Any]] = {\n")
	for _, n := range lazyNames {
		fmt.Fprintf(&lazy, "    %s: _d_%s,\n", pyStr(n), n)
	}
	lazy.WriteString("}\n\n_DEPS: _t.Dict[str, _t.Tuple[str, ...]] = {\n")
	for i := range g.doc.Types {
		t := &g.doc.Types[i]
		deps := g.directDeps(t)
		if len(deps) == 0 {
			continue
		}
		quoted := make([]string, len(deps))
		for j, d := range deps {
			quoted[j] = pyStr(d)
		}
		fmt.Fprintf(&lazy, "    %s: (%s,),\n", pyStr(g.pyName[t.Name]), strings.Join(quoted, ", "))
	}
	lazy.WriteString("}\n")
	lazy.WriteString(lazyRuntime)

	eager.WriteString("\n\ndef _adapter(expr: str) -> _p.TypeAdapter[_t.Any]: ...\n")
	return []byte(lazy.String()), []byte(eager.String())
}

// lazyRuntime creates classes on first access and builds cached TypeAdapters.
const lazyRuntime = `

_lock = _threading.RLock()
_IDENT = _re.compile(r"[A-Za-z_][A-Za-z0-9_]*")


def _load(name: str) -> None:
    """Create the class called name (if lazy) and every class it can reach."""
    g = globals()
    with _lock:
        stack, seen = [name], set()
        while stack:
            n = stack.pop()
            if n in seen:
                continue
            seen.add(n)
            make = _DEFS.get(n)
            if make is not None and n not in g:
                g[n] = make()
            stack.extend(_DEPS.get(n, ()))


def __getattr__(name: str) -> _t.Any:
    if name in _DEFS:
        _load(name)
        return globals()[name]
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


def __dir__() -> _t.List[str]:
    return sorted(set(globals()) | set(_DEFS))


@_functools.lru_cache(maxsize=None)
def _adapter(expr: str) -> _p.TypeAdapter[_t.Any]:
    """Return a cached TypeAdapter for a type expression over this module's names.

    Only generated code calls this, with expressions the generator wrote.
    """
    for name in _IDENT.findall(expr):
        if name in _DEFS or name in _DEPS:
            _load(name)
    return _p.TypeAdapter(eval(expr))  # noqa: S307
`

// directDeps lists the Python names of the named types t refers to directly, sorted.
func (g *gen) directDeps(t *ir.Type) []string {
	set := map[string]bool{}
	var walk func(r *ir.TypeRef)
	walk = func(r *ir.TypeRef) {
		if r == nil {
			return
		}
		switch r.Kind {
		case ir.RefNamed:
			if pn, ok := g.pyName[r.Ref]; ok {
				set[pn] = true
			}
		case ir.RefArray:
			walk(r.Items)
		case ir.RefMap:
			walk(r.Values)
		}
	}
	for i := range t.Fields {
		walk(&t.Fields[i].Type)
	}
	walk(t.AdditionalProperties)
	for i := range t.Variants {
		walk(&t.Variants[i])
	}
	walk(t.Target)
	delete(set, g.pyName[t.Name])
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func typeDoc(t *ir.Type) string {
	doc := t.Description
	if t.Deprecated {
		doc = strings.TrimSpace("Deprecated. " + doc)
	}
	if doc == "" {
		doc = t.Name + "."
	}
	return doc
}

func (g *gen) writeObject(b *strings.Builder, t *ir.Type) {
	name := g.pyName[t.Name]
	fmt.Fprintf(b, "class %s(_Model):\n", name)
	b.WriteString(docstring("    ", typeDoc(t)))
	attrs := g.fields[t.Name]
	for i, f := range t.Fields {
		ref := f.Type
		if f.Nullable {
			ref.Nullable = true
		}
		expr := g.typeExpr(ref, "", false)
		if !f.Required && !strings.HasPrefix(expr, "_t.Optional[") && expr != "_t.Any" {
			expr = "_t.Optional[" + expr + "]"
		}
		var args []string
		if !f.Required {
			args = append(args, "default=None")
		}
		if attrs[i] != f.Name {
			args = append(args, "alias="+pyStr(f.Name))
		}
		b.WriteString("\n    " + attrs[i] + ": " + expr)
		if len(args) > 0 {
			if len(args) == 1 && args[0] == "default=None" {
				b.WriteString(" = None")
			} else {
				b.WriteString(" = _p.Field(" + strings.Join(args, ", ") + ")")
			}
		}
		b.WriteString("\n")
		doc := f.Description
		if f.Deprecated {
			doc = strings.TrimSpace("Deprecated. " + doc)
		}
		if f.Default != nil {
			doc = strings.TrimSpace(doc + "\n\nServer default: " + pyLiteral(f.Default) + ".")
		}
		b.WriteString(docstring("    ", doc))
	}
	if t.AdditionalProperties != nil {
		extra := g.typeExpr(*t.AdditionalProperties, "", false)
		if extra != "_t.Any" {
			b.WriteString("\n    __pydantic_extra__: _t.Dict[str, " + extra + "]  # type: ignore[assignment]\n")
		}
	}
}

func (g *gen) writeEnum(b *strings.Builder, t *ir.Type) {
	name := g.pyName[t.Name]
	base := "str"
	if t.EnumBase == "integer" {
		base = "int"
	}
	var lits []string
	for _, v := range t.Values {
		lits = append(lits, pyLiteral(v.Value))
	}
	if len(lits) == 0 {
		fmt.Fprintf(b, "%s = %s\n", name, base)
	} else {
		fmt.Fprintf(b, "%s = _t.Union[\n    _t.Literal[\n", name)
		for _, l := range lits {
			fmt.Fprintf(b, "        %s,\n", l)
		}
		fmt.Fprintf(b, "    ],\n    %s,\n]\n", base)
	}
	b.WriteString(docstring("", typeDoc(t)+"\n\nOpen enum: values not listed are kept as plain "+base+"."))
	fmt.Fprintf(b, "\n\nclass %s:\n", g.valuesOf[t.Name])
	b.WriteString(docstring("    ", fmt.Sprintf("Known values of %s.", name)))
	u := uniquer{}
	for _, v := range t.Values {
		var cname string
		switch x := v.Value.(type) {
		case string:
			cname = upperSnake(x)
		default:
			cname = "V_" + strings.ReplaceAll(pyLiteral(x), "-", "MINUS_")
		}
		cname = u.take(safeIdent(cname, nil))
		fmt.Fprintf(b, "\n    %s: _t.Final = %s\n", cname, pyLiteral(v.Value))
		doc := v.Description
		if v.Deprecated {
			doc = strings.TrimSpace("Deprecated. " + doc)
		}
		b.WriteString(docstring("    ", doc))
	}
}

func (g *gen) writeUnion(b *strings.Builder, t *ir.Type) {
	name := g.pyName[t.Name]
	if g.discriminated(t) {
		tags := map[string]string{} // tag value -> variant python name
		for tag, v := range t.Discriminator.Mapping {
			if pn, ok := g.pyName[v]; ok {
				tags[tag] = pn
			}
		}
		for _, v := range t.Variants {
			pn := g.pyName[v.Ref]
			mapped := false
			for _, x := range tags {
				if x == pn {
					mapped = true
				}
			}
			if !mapped {
				tags[v.Ref] = pn
			}
		}
		fmt.Fprintf(b, "%s = _t.Annotated[\n    _t.Union[\n", name)
		seen := map[string]bool{}
		for _, v := range t.Variants {
			pn := g.pyName[v.Ref]
			if seen[pn] {
				continue
			}
			seen[pn] = true
			fmt.Fprintf(b, "        _t.Annotated[%s, _p.Tag(%s)],\n", pyStr(pn), pyStr(pn))
		}
		b.WriteString("        _t.Annotated[_UnknownVariant, _p.Tag(\"\")],\n    ],\n")
		keys := make([]string, 0, len(tags))
		for k := range tags {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintf(b, "    _p.Discriminator(\n        _discriminator(\n            %s,\n            {\n", pyStr(t.Discriminator.Property))
		for _, k := range keys {
			fmt.Fprintf(b, "                %s: %s,\n", pyStr(k), pyStr(tags[k]))
		}
		b.WriteString("            },\n        )\n    ),\n]\n")
		b.WriteString(docstring("", typeDoc(t)+"\n\nOpen union: an unknown "+t.Discriminator.Property+" validates into UnknownVariant with every field kept."))
		return
	}
	if g.allNamedObjects(t) {
		g.writeRawUnion(b, t)
		return
	}
	fmt.Fprintf(b, "%s = _t.Union[\n", name)
	seen := map[string]bool{}
	for _, v := range t.Variants {
		e := g.typeExpr(v, "", true)
		if seen[e] || e == "_t.Any" {
			continue
		}
		seen[e] = true
		fmt.Fprintf(b, "    %s,\n", e)
	}
	b.WriteString("    _t.Any,\n]\n")
	b.WriteString(docstring("", typeDoc(t)+"\n\nOpen union: a value matching no variant is kept as raw JSON."))
}

// writeRawUnion renders a union of objects without a discriminator as a RawUnion: the
// value is kept as raw JSON (never validated against every variant) with typed accessors.
// When variants are capability message envelopes (a "body" field whose type is a
// capability message payload), __selectors__ maps the header (namespace, name, version)
// to the variant, so .variant() decodes the right one directly.
func (g *gen) writeRawUnion(b *strings.Builder, t *ir.Type) {
	type key struct{ ns, name, version string }
	byPayload := map[string][]key{}
	for _, c := range g.doc.Capabilities {
		for _, m := range c.Messages {
			if m.Payload.Kind == ir.RefNamed {
				byPayload[m.Payload.Ref] = append(byPayload[m.Payload.Ref], key{c.Namespace, m.Name, c.Version})
			}
		}
	}
	fmt.Fprintf(b, "class %s(_RawUnion):\n", g.pyName[t.Name])
	b.WriteString(docstring("    ", typeDoc(t)+"\n\nOpen union without a discriminator: the value is kept as raw JSON in ``.root``;\n"+
		"``.variant()`` decodes it (by message header when known), ``.as_variant(cls)`` decodes it as cls."))
	b.WriteString("\n    __variants__ = (\n")
	var selectors []string
	seen := map[string]bool{}
	for _, v := range t.Variants {
		pn := g.pyName[v.Ref]
		if seen[pn] {
			continue
		}
		seen[pn] = true
		fmt.Fprintf(b, "        %s,\n", pyStr(pn))
		for _, f := range g.types[v.Ref].Fields {
			if f.Name == "body" && f.Type.Kind == ir.RefNamed && len(byPayload[f.Type.Ref]) == 1 {
				k := byPayload[f.Type.Ref][0]
				selectors = append(selectors, fmt.Sprintf("        (%s, %s, %s): %s,\n", pyStr(k.ns), pyStr(k.name), pyStr(k.version), pyStr(pn)))
			}
		}
	}
	b.WriteString("    )\n")
	if len(selectors) > 0 {
		sort.Strings(selectors)
		b.WriteString("    __selectors__ = {\n")
		for _, s := range selectors {
			b.WriteString(s)
		}
		b.WriteString("    }\n")
	}
}

func (g *gen) allNamedObjects(t *ir.Type) bool {
	if len(t.Variants) == 0 {
		return false
	}
	for _, v := range t.Variants {
		if v.Kind != ir.RefNamed || v.Nullable {
			return false
		}
		vt := g.types[v.Ref]
		if vt == nil || vt.Kind != ir.KindObject {
			return false
		}
	}
	return true
}

// discriminated reports whether a union can use a tagged discriminator: it has one and
// every variant is a named object type.
func (g *gen) discriminated(t *ir.Type) bool {
	if t.Discriminator == nil || t.Discriminator.Property == "" || len(t.Variants) == 0 {
		return false
	}
	for _, v := range t.Variants {
		if v.Kind != ir.RefNamed || v.Nullable {
			return false
		}
		vt := g.types[v.Ref]
		if vt == nil || vt.Kind != ir.KindObject {
			return false
		}
	}
	return true
}

// writeAlias renders X = <target>. At runtime named references are quoted (the definition is
// evaluated before its targets exist); the stub (never executed) names them directly.
func (g *gen) writeAlias(b *strings.Builder, t *ir.Type, stub bool) {
	target := "_t.Any"
	if t.Target != nil {
		target = g.typeExpr(*t.Target, "", !stub)
		if strings.HasPrefix(target, `"`) {
			// A bare string is not a type; make the forward reference explicit.
			target = "_t.ForwardRef(" + target + ")"
		}
	}
	fmt.Fprintf(b, "%s = %s\n", g.pyName[t.Name], target)
	b.WriteString(docstring("", typeDoc(t)))
}
