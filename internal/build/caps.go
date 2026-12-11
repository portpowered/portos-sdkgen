package build

import (
	"fmt"
	"sort"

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
			if comp, ok := msgComp[msgKey{ns, mname, version}]; ok {
				b.ensureComponent(comp)
				payload = named(b.compName[comp])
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
			t := b.namedRoot(cfg, id+"/configuration", pascal(name)+"Configuration")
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
