package build

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

type msgKey struct{ namespace, name, version string }

func (b *builder) capabilities(root obj) ([]ir.Capability, error) {
	// OpenAPI components that already describe a capability message body.
	msgComp := map[msgKey]string{}
	for _, k := range sortedKeys(b.schemas) {
		s := asObj(b.schemas[k])
		if str(s, "x-type") != "message" {
			continue
		}
		mk := msgKey{str(s, "x-namespace"), str(s, "x-name"), str(s, "x-version")}
		if prev, dup := msgComp[mk]; dup {
			return nil, fmt.Errorf("openapi: %s and %s both describe message %v", prev, k, mk)
		}
		msgComp[mk] = k
	}
	// OpenAPI components that already describe a capability configuration.
	cfgComp := map[msgKey]string{}
	for _, k := range sortedKeys(b.schemas) {
		s := asObj(b.schemas[k])
		if str(s, "x-type") != "configuration" {
			continue
		}
		ck := msgKey{str(s, "x-namespace"), "", str(s, "x-version")}
		if prev, dup := cfgComp[ck]; dup {
			return nil, fmt.Errorf("openapi: %s and %s both describe configuration %v", prev, k, ck)
		}
		cfgComp[ck] = k
	}

	ifaces := asList(root["interfaces"])
	sort.SliceStable(ifaces, func(i, j int) bool {
		a, c := asObj(ifaces[i]), asObj(ifaces[j])
		if str(a, "name") != str(c, "name") {
			return str(a, "name") < str(c, "name")
		}
		return str(a, "version") < str(c, "version")
	})
	out := []ir.Capability{}
	for _, iv := range ifaces {
		in := asObj(iv)
		name, version, ns := str(in, "name"), str(in, "version"), str(in, "namespace")
		if name == "" || version == "" {
			return nil, fmt.Errorf("capabilities.json: interface without name/version")
		}
		id := "capability:" + name + "@" + version
		c := ir.Capability{
			Name:        name,
			Version:     version,
			Namespace:   ns,
			Description: str(in, "description"),
			Messages:    []ir.CapabilityMessage{},
			Attributes:  []ir.CapabilityAttribute{},
		}
		msgs := asList(in["messages"])
		sort.SliceStable(msgs, func(i, j int) bool { return str(asObj(msgs[i]), "name") < str(asObj(msgs[j]), "name") })
		for _, mv := range msgs {
			m := asObj(mv)
			mname := str(m, "name")
			dir := str(m, "directionality")
			switch dir {
			case "in", "out", "both":
			case "bidirectional", "inout":
				dir = "both"
			default:
				return nil, fmt.Errorf("%s: message %s has directionality %q", id, mname, dir)
			}
			var payload ir.TypeRef
			if comp, ok := b.reusable(msgComp[msgKey{ns, mname, version}], m["schema"], id+" message "+mname); ok {
				payload = named(comp)
			} else {
				payload = b.namedRoot(m["schema"], id+"/messages/"+mname, pascal(name)+pascal(mname)+"Message")
			}
			c.Messages = append(c.Messages, ir.CapabilityMessage{
				Name:        mname,
				Description: str(m, "description"),
				Direction:   dir,
				Payload:     payload,
			})
		}
		attrs := asList(in["attributes"])
		sort.SliceStable(attrs, func(i, j int) bool { return str(asObj(attrs[i]), "name") < str(asObj(attrs[j]), "name") })
		for _, av := range attrs {
			a := asObj(av)
			aname := str(a, "name")
			d := &doc{root: a["schema"], prefix: id + "/attributes/" + aname, rootHint: pascal(name) + pascal(aname) + "Attribute"}
			t := b.convert(a["schema"], loc{d: d, hint: d.rootHint})
			c.Attributes = append(c.Attributes, ir.CapabilityAttribute{Name: aname, Description: str(a, "description"), Type: t})
		}
		if cfg := in["configuration"]; cfg != nil {
			var t ir.TypeRef
			if comp, ok := b.reusable(cfgComp[msgKey{ns, "", version}], cfg, id+" configuration"); ok {
				t = named(comp)
			} else {
				t = b.namedRoot(cfg, id+"/configuration", pascal(name)+"Configuration")
			}
			c.Configuration = &t
		}
		out = append(out, c)
	}
	return out, nil
}

// namedRoot converts a capability schema that must be a named type (message payloads,
// configurations); a schema that is not an object, enum or union becomes an alias.
func (b *builder) namedRoot(schema any, prefix, hint string) ir.TypeRef {
	d := &doc{root: schema, prefix: prefix, rootHint: hint}
	l := loc{d: d, hint: hint}
	s := asObj(schema)
	if s == nil {
		s = obj{}
	}
	// An object schema with no properties is still a (possibly empty) named object here.
	if t, _ := schemaType(s); (t == "object" || t == "") && s["properties"] == nil && s["$ref"] == nil &&
		s["allOf"] == nil && s["oneOf"] == nil && s["anyOf"] == nil && s["enum"] == nil && asObj(s["additionalProperties"]) == nil {
		return b.namedObject(s, l)
	}
	r := b.convert(s, l)
	if r.Kind == ir.RefNamed {
		return r
	}
	src := l.source()
	if name, ok := b.memo[src]; ok {
		return named(name)
	}
	name := b.names.claim(hint, src)
	b.memo[src] = name
	b.addType(&ir.Type{Name: name, Source: src, Kind: ir.KindAlias, Description: str(s, "description"), Target: &r})
	return named(name)
}

// reusable reports whether OpenAPI component comp (may be "") can stand for the capability
// schema capSchema: it must have the same structure (see structureOf). On a mismatch it warns
// and the caller builds the type from capabilities.json instead. It returns the type name.
func (b *builder) reusable(comp string, capSchema any, what string) (string, bool) {
	if comp == "" {
		return "", false
	}
	a, errA := json.Marshal(b.structureOf(b.schemas[comp], b.oas.root, nil))
	c, errC := json.Marshal(b.structureOf(capSchema, capSchema, nil))
	if errA != nil || errC != nil || !bytes.Equal(a, c) {
		b.warn("%s: OpenAPI component %s differs from capabilities.json; built from capabilities.json instead", what, comp)
		return "", false
	}
	b.ensureComponent(comp)
	return b.compName[comp], true
}

// structureOf returns a schema's shape for comparison: $refs inlined (OpenAPI components,
// or pointers relative to root for capability schemas), and documentation dropped (x-*,
// title, description, example, examples). Required lists are sorted, a lone allOf wrapper
// is unwrapped, and a discriminator keeps only its property and tag values (mapping targets
// differ in form between the two files). A $ref cycle becomes "<cycle:ref>".
func (b *builder) structureOf(n any, root any, stack []string) any {
	switch t := n.(type) {
	case map[string]any:
		if ref, ok := t["$ref"].(string); ok {
			for _, s := range stack {
				if s == ref {
					return "<cycle:" + ref + ">"
				}
			}
			var target any
			const p = "#/components/schemas/"
			if strings.HasPrefix(ref, p) {
				target = b.schemas[unescapePtr(ref[len(p):])]
			} else {
				target = jsonPointer(root, ref)
			}
			if target == nil {
				return "<unresolved:" + ref + ">"
			}
			return b.structureOf(target, root, append(stack, ref))
		}
		out := map[string]any{}
		for k, v := range t {
			switch {
			case strings.HasPrefix(k, "x-"), k == "title", k == "description", k == "example", k == "examples":
			case k == "required":
				var req []string
				for _, r := range asList(v) {
					if rs, ok := r.(string); ok {
						req = append(req, rs)
					}
				}
				sort.Strings(req)
				out[k] = req
			case k == "discriminator":
				d := asObj(v)
				out[k] = map[string]any{"propertyName": d["propertyName"], "tags": sortedKeys(asObj(d["mapping"]))}
			default:
				out[k] = b.structureOf(v, root, stack)
			}
		}
		if all := asList(out["allOf"]); len(out) == 1 && len(all) == 1 {
			return all[0]
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, v := range t {
			out[i] = b.structureOf(v, root, stack)
		}
		return out
	}
	return n
}

// jsonPointer resolves a "#/a/b/0" pointer inside root, or returns nil.
func jsonPointer(root any, ref string) any {
	if !strings.HasPrefix(ref, "#") {
		return nil
	}
	n := root
	p := strings.TrimPrefix(strings.TrimPrefix(ref, "#"), "/")
	if p == "" {
		return n
	}
	for _, seg := range strings.Split(p, "/") {
		seg = unescapePtr(seg)
		switch t := n.(type) {
		case map[string]any:
			n = t[seg]
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(t) {
				return nil
			}
			n = t[i]
		default:
			return nil
		}
		if n == nil {
			return nil
		}
	}
	return n
}
