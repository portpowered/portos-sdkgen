package build

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

// Validate checks the rules in the ir package comment: unique sorted type names, every
// Ref names an existing type, operations sorted by (Group, OperationID) and unique,
// capabilities sorted by (Name, Version) and unique, payloads named.
func Validate(d *ir.Document) error {
	var errs []string
	bad := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }

	if d.IRVersion != ir.Version {
		bad("irVersion %d, want %d", d.IRVersion, ir.Version)
	}
	types := map[string]*ir.Type{}
	for i := range d.Types {
		t := &d.Types[i]
		if t.Name == "" {
			bad("type with empty name (%s)", t.Source)
			continue
		}
		if !identRE.MatchString(t.Name) {
			bad("type name %q (%s) is not an identifier matching %s", t.Name, t.Source, identRE)
		}
		if _, dup := types[t.Name]; dup {
			bad("duplicate type %s", t.Name)
		}
		types[t.Name] = t
		if i > 0 && d.Types[i-1].Name >= t.Name {
			bad("types not sorted at %s", t.Name)
		}
	}
	var checkRef func(where string, r *ir.TypeRef)
	checkRef = func(where string, r *ir.TypeRef) {
		if r == nil {
			return
		}
		switch r.Kind {
		case ir.RefPrimitive:
			switch r.Primitive {
			case "string", "integer", "number", "boolean", "any", "binary":
			default:
				bad("%s: unknown primitive %q", where, r.Primitive)
			}
		case ir.RefNamed:
			if _, ok := types[r.Ref]; !ok {
				bad("%s: dangling ref %q", where, r.Ref)
			}
		case ir.RefArray:
			if r.Items == nil {
				bad("%s: array without items", where)
			}
			checkRef(where+"[]", r.Items)
		case ir.RefMap:
			if r.Values == nil {
				bad("%s: map without values", where)
			}
			checkRef(where+"{}", r.Values)
		default:
			bad("%s: unknown ref kind %q", where, r.Kind)
		}
	}
	for i := range d.Types {
		t := &d.Types[i]
		switch t.Kind {
		case ir.KindObject:
			seen := map[string]bool{}
			for j := range t.Fields {
				f := &t.Fields[j]
				if seen[f.Name] {
					bad("%s: duplicate field %s", t.Name, f.Name)
				}
				seen[f.Name] = true
				checkRef(t.Name+"."+f.Name, &f.Type)
			}
			checkRef(t.Name+".additionalProperties", t.AdditionalProperties)
		case ir.KindEnum:
			if t.EnumBase != "string" && t.EnumBase != "integer" {
				bad("%s: enumBase %q", t.Name, t.EnumBase)
			}
		case ir.KindUnion:
			if len(t.Variants) == 0 {
				bad("%s: union without variants", t.Name)
			}
			for j := range t.Variants {
				checkRef(fmt.Sprintf("%s|%d", t.Name, j), &t.Variants[j])
			}
			if t.Discriminator != nil {
				for k, v := range t.Discriminator.Mapping {
					if _, ok := types[v]; !ok {
						bad("%s: discriminator %s -> dangling %q", t.Name, k, v)
					}
				}
			}
		case ir.KindAlias:
			if t.Target == nil {
				bad("%s: alias without target", t.Name)
			}
			checkRef(t.Name, t.Target)
		default:
			bad("%s: unknown kind %q", t.Name, t.Kind)
		}
	}
	ops := map[string]bool{}
	for i := range d.Operations {
		o := &d.Operations[i]
		if ops[o.OperationID] {
			bad("duplicate operation %s", o.OperationID)
		}
		ops[o.OperationID] = true
		if i > 0 {
			p := &d.Operations[i-1]
			if p.Group > o.Group || (p.Group == o.Group && p.OperationID >= o.OperationID) {
				bad("operations not sorted at %s", o.OperationID)
			}
		}
		if o.Auth != "none" && o.Auth != "bearer" {
			bad("%s: auth %q", o.OperationID, o.Auth)
		}
		for _, ps := range [][]ir.Param{o.PathParams, o.QueryParams, o.HeaderParams} {
			for j := range ps {
				checkRef(o.OperationID+"."+ps[j].Name, &ps[j].Type)
			}
		}
		for _, pp := range o.PathParams {
			if !strings.Contains(o.Path, "{"+pp.Name+"}") {
				bad("%s: path param %s not in %s", o.OperationID, pp.Name, o.Path)
			}
		}
		if o.RequestBody != nil {
			checkRef(o.OperationID+".body", &o.RequestBody.Type)
		}
		if !sort.SliceIsSorted(o.Responses, func(a, b int) bool { return o.Responses[a].Status < o.Responses[b].Status }) {
			bad("%s: responses not sorted", o.OperationID)
		}
		for j := range o.Responses {
			checkRef(o.OperationID+"."+o.Responses[j].Status, o.Responses[j].Type)
		}
		checkRef(o.OperationID+".success", o.Success)
	}
	caps := map[string]bool{}
	for i := range d.Capabilities {
		c := &d.Capabilities[i]
		key := c.Name + "@" + c.Version
		if caps[key] {
			bad("duplicate capability %s", key)
		}
		caps[key] = true
		if i > 0 {
			p := &d.Capabilities[i-1]
			if p.Name > c.Name || (p.Name == c.Name && p.Version >= c.Version) {
				bad("capabilities not sorted at %s", key)
			}
		}
		for j := range c.Messages {
			m := &c.Messages[j]
			if m.Payload.Kind != ir.RefNamed {
				bad("%s/%s: payload is not a named type", key, m.Name)
			}
			switch m.Direction {
			case "in", "out", "both":
			default:
				bad("%s/%s: direction %q", key, m.Name, m.Direction)
			}
			checkRef(key+"/"+m.Name, &m.Payload)
		}
		for j := range c.Attributes {
			checkRef(key+"/"+c.Attributes[j].Name, &c.Attributes[j].Type)
		}
		if c.Configuration != nil && c.Configuration.Kind != ir.RefNamed {
			bad("%s: configuration is not a named type", key)
		}
		checkRef(key+"/configuration", c.Configuration)
	}
	if len(errs) > 0 {
		if len(errs) > 50 {
			errs = append(errs[:50], fmt.Sprintf("... and %d more", len(errs)-50))
		}
		return fmt.Errorf("invalid IR:\n  %s", strings.Join(errs, "\n  "))
	}
	return nil
}
