package python

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

type capModule struct {
	module string // python module name
	cap    *ir.Capability
	latest bool
}

// versionLess compares dotted numeric versions ("1.9" < "1.10"), falling back to strings.
func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		na, ea := strconv.Atoi(pa[i])
		nb, eb := strconv.Atoi(pb[i])
		if ea != nil || eb != nil {
			if pa[i] != pb[i] {
				return pa[i] < pb[i]
			}
			continue
		}
		if na != nb {
			return na < nb
		}
	}
	return len(pa) < len(pb)
}

// capModules names one module per capability interface version. A capability with one
// version gets module <name>; with several, the latest is <name> and every version also
// gets <name>_v<major>_<minor>.
func (g *gen) capModules() []capModule {
	byName := map[string][]*ir.Capability{}
	var names []string
	for i := range g.doc.Capabilities {
		c := &g.doc.Capabilities[i]
		if _, ok := byName[c.Name]; !ok {
			names = append(names, c.Name)
		}
		byName[c.Name] = append(byName[c.Name], c)
	}
	sort.Strings(names)
	taken := uniquer{"MODULES": true, "LATEST": true}
	var out []capModule
	for _, n := range names {
		vs := byName[n]
		sort.SliceStable(vs, func(i, j int) bool { return versionLess(vs[i].Version, vs[j].Version) })
		base := safeIdent(snake(n), nil)
		latest := vs[len(vs)-1]
		out = append(out, capModule{module: taken.take(base), cap: latest, latest: true})
		if len(vs) > 1 {
			for _, c := range vs {
				v := strings.NewReplacer(".", "_", "-", "_").Replace(c.Version)
				out = append(out, capModule{module: taken.take(base + "_v" + v), cap: c})
			}
		}
	}
	return out
}

func (g *gen) capabilityModules() map[string][]byte {
	mods := g.capModules()
	files := map[string][]byte{}
	for _, m := range mods {
		files[m.module+".py"] = g.capabilityModule(m)
	}

	var b strings.Builder
	b.WriteString(g.header("Capability interfaces: one module per interface version, with message builders and attribute decoders.\n\nUse ``from portos.capabilities import power`` then ``power.turn_off()``. Modules are imported on first access."))
	b.WriteString("\nimport importlib as _importlib\nimport typing as _t\n\n")
	if len(mods) > 0 {
		b.WriteString("if _t.TYPE_CHECKING:\n")
		fmt.Fprintf(&b, "    from %s._generated.capabilities import (\n", g.pkg)
		for _, m := range mods {
			fmt.Fprintf(&b, "        %s,\n", m.module)
		}
		b.WriteString("    )\n\n")
	}
	b.WriteString("MODULES: _t.Final[_t.Mapping[_t.Tuple[str, str], str]] = {\n")
	for _, m := range mods {
		if m.latest && hasVersionedTwin(mods, m) {
			continue
		}
		fmt.Fprintf(&b, "    (%s, %s): %s,\n", pyStr(m.cap.Namespace), pyStr(m.cap.Version), pyStr(m.module))
	}
	b.WriteString("}\n")
	b.WriteString(docstring("", "Module name per (namespace, version)."))
	b.WriteString("\nLATEST: _t.Final[_t.Mapping[str, str]] = {\n")
	for _, m := range mods {
		if m.latest {
			fmt.Fprintf(&b, "    %s: %s,\n", pyStr(m.cap.Namespace), pyStr(m.module))
		}
	}
	b.WriteString("}\n")
	b.WriteString(docstring("", "Module name of the latest version per namespace."))
	b.WriteString("\n__all__ = [\n    \"LATEST\",\n    \"MODULES\",\n")
	for _, m := range mods {
		fmt.Fprintf(&b, "    %s,\n", pyStr(m.module))
	}
	b.WriteString("]\n")
	b.WriteString(`

def __getattr__(name: str) -> _t.Any:
    if name in __all__:
        return _importlib.import_module(f"{__name__}.{name}")
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


def __dir__() -> _t.List[str]:
    return sorted(set(globals()) | set(__all__))
`)
	files["__init__.py"] = []byte(b.String())
	return files
}

func hasVersionedTwin(mods []capModule, m capModule) bool {
	for _, o := range mods {
		if !o.latest && o.cap == m.cap {
			return true
		}
	}
	return false
}

func (g *gen) capabilityModule(m capModule) []byte {
	c := m.cap
	var b strings.Builder
	doc := fmt.Sprintf("The ``%s`` capability interface, version %s (``%s``).", c.Name, c.Version, c.Namespace)
	if c.Description != "" {
		doc += "\n\n" + c.Description
	}
	b.WriteString(g.header(doc))
	b.WriteString("\nimport typing as _t\n\n")
	fmt.Fprintf(&b, "from %s._capability import CapabilityMessage as _Message\n", g.pkg)
	fmt.Fprintf(&b, "from %s._capability import compact as _compact\n", g.pkg)
	fmt.Fprintf(&b, "from %s._capability import decode as _decode\n", g.pkg)
	fmt.Fprintf(&b, "from %s._generated import models as _m\n", g.pkg)

	fixed := []string{"NAME", "VERSION", "NAMESPACE", "MESSAGES", "ATTRIBUTES", "CONFIGURATION",
		"decode_attribute", "decode_message", "decode_configuration"}
	u := uniquer{}
	for _, f := range fixed {
		u[f] = true
	}
	builders := make([]string, len(c.Messages))
	for i, msg := range c.Messages {
		if msg.Direction == "out" {
			continue
		}
		builders[i] = u.take(safeIdent(snake(msg.Name), nil))
	}
	decoders := make([]string, len(c.Attributes))
	for i, a := range c.Attributes {
		decoders[i] = u.take("decode_" + snake(a.Name))
	}

	all := append([]string{}, fixed...)
	for _, n := range builders {
		if n != "" {
			all = append(all, n)
		}
	}
	all = append(all, decoders...)
	sort.Strings(all)
	b.WriteString("\n__all__ = [\n")
	for _, n := range all {
		fmt.Fprintf(&b, "    %s,\n", pyStr(n))
	}
	b.WriteString("]\n\n")

	fmt.Fprintf(&b, "NAME: _t.Final = %s\n", pyStr(c.Name))
	fmt.Fprintf(&b, "VERSION: _t.Final = %s\n", pyStr(c.Version))
	fmt.Fprintf(&b, "NAMESPACE: _t.Final = %s\n", pyStr(c.Namespace))
	b.WriteString("\nMESSAGES: _t.Final[_t.Mapping[str, _t.Tuple[str, str]]] = {\n")
	for _, msg := range c.Messages {
		fmt.Fprintf(&b, "    %s: (%s, %s),\n", pyStr(msg.Name), pyStr(msg.Direction), pyStr(g.typeExpr(msg.Payload, "", false)))
	}
	b.WriteString("}\n")
	b.WriteString(docstring("", "Message wire name -> (direction, payload type)."))
	b.WriteString("\nATTRIBUTES: _t.Final[_t.Mapping[str, str]] = {\n")
	for _, a := range c.Attributes {
		fmt.Fprintf(&b, "    %s: %s,\n", pyStr(a.Name), pyStr(g.typeExpr(a.Type, "", false)))
	}
	b.WriteString("}\n")
	b.WriteString(docstring("", "Attribute wire name -> value type."))
	if c.Configuration != nil {
		fmt.Fprintf(&b, "\nCONFIGURATION: _t.Final[_t.Optional[str]] = %s\n", pyStr(g.typeExpr(*c.Configuration, "", false)))
	} else {
		b.WriteString("\nCONFIGURATION: _t.Final[_t.Optional[str]] = None\n")
	}
	b.WriteString(docstring("", "Configuration type, if the interface has one."))

	for i, msg := range c.Messages {
		if builders[i] != "" {
			g.writeBuilder(&b, builders[i], msg)
		}
	}
	for i, a := range c.Attributes {
		fmt.Fprintf(&b, "\n\ndef %s(value: _t.Any) -> %s:\n", decoders[i], g.typeExpr(a.Type, "_m.", false))
		d := fmt.Sprintf("Decode the ``%s`` attribute value.", a.Name)
		if a.Description != "" {
			d += "\n\n" + a.Description
		}
		b.WriteString(docstring("    ", d))
		fmt.Fprintf(&b, "    return _t.cast(_t.Any, _decode(ATTRIBUTES[%s], value))\n", pyStr(a.Name))
	}
	cfgRet := "_t.Any"
	if c.Configuration != nil {
		cfgRet = g.typeExpr(*c.Configuration, "_m.", false)
	}
	fmt.Fprintf(&b, `

def decode_attribute(name: str, value: _t.Any) -> _t.Any:
    """Decode an attribute value by wire name; an unknown name returns the value unchanged."""
    return _decode(ATTRIBUTES.get(name), value)


def decode_message(name: str, body: _t.Any) -> _t.Any:
    """Decode a message body by wire name; an unknown name returns the body unchanged."""
    entry = MESSAGES.get(name)
    return _decode(entry[1] if entry else None, body)


def decode_configuration(value: _t.Any) -> %s:
    """Decode this interface's configuration object."""
    return _t.cast(_t.Any, _decode(CONFIGURATION, value))
`, cfgRet)
	return []byte(b.String())
}

func (g *gen) writeBuilder(b *strings.Builder, fn string, msg ir.CapabilityMessage) {
	payload := g.resolve(msg.Payload)
	var obj *ir.Type
	if payload.Kind == ir.RefNamed {
		if t := g.types[payload.Ref]; t != nil && t.Kind == ir.KindObject {
			obj = t
		}
	}
	d := msg.Description
	if d == "" {
		d = fmt.Sprintf("Build the ``%s`` message.", msg.Name)
	}
	if obj == nil {
		fmt.Fprintf(b, "\n\ndef %s(body: %s) -> _Message:\n", fn, g.typeExpr(msg.Payload, "_m.", false))
		b.WriteString(docstring("    ", d))
		fmt.Fprintf(b, "    return _Message(NAMESPACE, %s, VERSION, body)\n", pyStr(msg.Name))
		return
	}
	attrs := g.fields[obj.Name]
	fmt.Fprintf(b, "\n\ndef %s(", fn)
	var args []string
	for _, req := range []bool{true, false} {
		for i, f := range obj.Fields {
			if f.Required != req {
				continue
			}
			ref := f.Type
			if f.Nullable {
				ref.Nullable = true
			}
			annot := g.typeExpr(ref, "_m.", false)
			if req {
				args = append(args, fmt.Sprintf("%s: %s", attrs[i], annot))
			} else {
				if !strings.HasPrefix(annot, "_t.Optional[") && annot != "_t.Any" {
					annot = "_t.Optional[" + annot + "]"
				}
				args = append(args, fmt.Sprintf("%s: %s = None", attrs[i], annot))
			}
		}
	}
	args = append(args, "**_extra: _t.Any")
	if len(args) == 1 {
		b.WriteString("**_extra: _t.Any) -> _Message:\n")
	} else {
		b.WriteString("\n    *,\n")
		for _, a := range args {
			fmt.Fprintf(b, "    %s,\n", a)
		}
		b.WriteString(") -> _Message:\n")
	}
	var argDocs []string
	for i, f := range obj.Fields {
		fd := strings.Join(strings.Fields(f.Description), " ")
		if fd == "" {
			fd = fmt.Sprintf("``%s``.", f.Name)
		}
		argDocs = append(argDocs, "    "+attrs[i]+": "+fd)
	}
	argDocs = append(argDocs, "    _extra: Extra body fields by wire name, sent as given.")
	d += fmt.Sprintf("\n\nBuilds ``%s`` (direction %s) with a :class:`%s` body.\n\nArgs:\n%s", msg.Name, msg.Direction, g.pyName[obj.Name], strings.Join(argDocs, "\n"))
	b.WriteString(docstring("    ", d))
	var kws []string
	for i := range obj.Fields {
		kws = append(kws, attrs[i]+"="+attrs[i])
	}
	kws = append(kws, "**_extra")
	fmt.Fprintf(b, "    body = _m.%s(**_compact(%s))\n", g.pyName[obj.Name], strings.Join(kws, ", "))
	fmt.Fprintf(b, "    return _Message(NAMESPACE, %s, VERSION, body)\n", pyStr(msg.Name))
}
