// Package diff compares two IR documents and classifies the change for SDK versioning:
// "breaking" (a major bump), "feature" (a minor bump) or "none" (a patch, e.g. docs only).
//
// Breaking: a removed operation, type, field, enum value, union variant, capability, capability
// message or attribute; a field or parameter that became required (or a new required one); a
// changed type, kind, HTTP method or path; a field that became nullable; a new scope.
// Feature: anything added. Descriptions, examples and the contract version are not changes.
package diff

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

// Level is a change classification, ordered by severity.
type Level int

const (
	None Level = iota
	Feature
	Breaking
)

func (l Level) String() string {
	switch l {
	case Breaking:
		return "breaking"
	case Feature:
		return "feature"
	}
	return "none"
}

// Change is one difference between two IR documents.
type Change struct {
	Level Level
	Text  string
}

func (c Change) String() string { return c.Level.String() + ": " + c.Text }

type differ struct{ changes []Change }

func (d *differ) add(l Level, format string, args ...any) {
	d.changes = append(d.changes, Change{l, fmt.Sprintf(format, args...)})
}

// Compare returns the overall level and every change, breaking first, then by text.
func Compare(oldDoc, newDoc *ir.Document) (Level, []Change) {
	d := &differ{}
	d.types(oldDoc.Types, newDoc.Types)
	d.operations(oldDoc.Operations, newDoc.Operations)
	d.capabilities(oldDoc.Capabilities, newDoc.Capabilities)
	d.enumValues("error code", oldDoc.ErrorCodes, newDoc.ErrorCodes)
	d.enumValues("error family", oldDoc.ErrorFamilies, newDoc.ErrorFamilies)
	sort.SliceStable(d.changes, func(i, j int) bool {
		a, b := d.changes[i], d.changes[j]
		if a.Level != b.Level {
			return a.Level > b.Level
		}
		return a.Text < b.Text
	})
	level := None
	for _, c := range d.changes {
		if c.Level > level {
			level = c.Level
		}
	}
	return level, d.changes
}

// Format renders the report: the level on the first line, then one change per line.
func Format(level Level, changes []Change) string {
	var b strings.Builder
	b.WriteString(level.String())
	b.WriteByte('\n')
	for _, c := range changes {
		b.WriteString(c.String())
		b.WriteByte('\n')
	}
	return b.String()
}

func refString(r *ir.TypeRef) string {
	if r == nil {
		return "<none>"
	}
	var s string
	switch r.Kind {
	case ir.RefPrimitive:
		s = r.Primitive
		if r.Format != "" {
			s += "(" + r.Format + ")"
		}
	case ir.RefNamed:
		s = r.Ref
	case ir.RefArray:
		s = "[]" + refString(r.Items)
	case ir.RefMap:
		s = "map[string]" + refString(r.Values)
	default:
		s = string(r.Kind)
	}
	return s
}

// sameShape compares two refs ignoring nullability at the top level.
func sameShape(a, b *ir.TypeRef) bool { return refString(a) == refString(b) }

func (d *differ) types(oldTypes, newTypes []ir.Type) {
	om, nm := map[string]*ir.Type{}, map[string]*ir.Type{}
	for i := range oldTypes {
		om[oldTypes[i].Name] = &oldTypes[i]
	}
	for i := range newTypes {
		nm[newTypes[i].Name] = &newTypes[i]
	}
	for name, o := range om {
		n, ok := nm[name]
		if !ok {
			d.add(Breaking, "type %s removed", name)
			continue
		}
		if o.Kind != n.Kind {
			d.add(Breaking, "type %s changed kind %s -> %s", name, o.Kind, n.Kind)
			continue
		}
		switch o.Kind {
		case ir.KindObject:
			d.fields(name, o.Fields, n.Fields)
			if !sameShape(o.AdditionalProperties, n.AdditionalProperties) {
				lvl := Breaking
				if o.AdditionalProperties == nil {
					lvl = Feature
				}
				d.add(lvl, "type %s additional properties %s -> %s", name, refString(o.AdditionalProperties), refString(n.AdditionalProperties))
			}
		case ir.KindEnum:
			if o.EnumBase != n.EnumBase {
				d.add(Breaking, "enum %s base %s -> %s", name, o.EnumBase, n.EnumBase)
			}
			d.enumValues("enum "+name, o.Values, n.Values)
		case ir.KindUnion:
			ov, nv := map[string]bool{}, map[string]bool{}
			for i := range o.Variants {
				ov[refString(&o.Variants[i])] = true
			}
			for i := range n.Variants {
				nv[refString(&n.Variants[i])] = true
			}
			for v := range ov {
				if !nv[v] {
					d.add(Breaking, "union %s variant %s removed", name, v)
				}
			}
			for v := range nv {
				if !ov[v] {
					d.add(Feature, "union %s variant %s added", name, v)
				}
			}
			d.discriminator(name, o.Discriminator, n.Discriminator)
		case ir.KindAlias:
			if !sameShape(o.Target, n.Target) {
				d.add(Breaking, "alias %s target %s -> %s", name, refString(o.Target), refString(n.Target))
			}
		}
	}
	for name := range nm {
		if _, ok := om[name]; !ok {
			d.add(Feature, "type %s added", name)
		}
	}
}

func (d *differ) fields(typeName string, oldFields, newFields []ir.Field) {
	om, nm := map[string]*ir.Field{}, map[string]*ir.Field{}
	for i := range oldFields {
		om[oldFields[i].Name] = &oldFields[i]
	}
	for i := range newFields {
		nm[newFields[i].Name] = &newFields[i]
	}
	for name, o := range om {
		n, ok := nm[name]
		if !ok {
			d.add(Breaking, "field %s.%s removed", typeName, name)
			continue
		}
		if !sameShape(&o.Type, &n.Type) {
			d.add(Breaking, "field %s.%s type %s -> %s", typeName, name, refString(&o.Type), refString(&n.Type))
		}
		if !o.Required && n.Required {
			d.add(Breaking, "field %s.%s became required", typeName, name)
		}
		if o.Required && !n.Required {
			d.add(Feature, "field %s.%s became optional", typeName, name)
		}
		if !(o.Nullable || o.Type.Nullable) && (n.Nullable || n.Type.Nullable) {
			d.add(Breaking, "field %s.%s became nullable", typeName, name)
		}
	}
	for name, n := range nm {
		if _, ok := om[name]; ok {
			continue
		}
		if n.Required {
			d.add(Breaking, "required field %s.%s added", typeName, name)
		} else {
			d.add(Feature, "field %s.%s added", typeName, name)
		}
	}
}

func (d *differ) enumValues(what string, oldVals, newVals []ir.EnumValue) {
	ov, nv := map[string]bool{}, map[string]bool{}
	for _, v := range oldVals {
		ov[fmt.Sprint(v.Value)] = true
	}
	for _, v := range newVals {
		nv[fmt.Sprint(v.Value)] = true
	}
	for v := range ov {
		if !nv[v] {
			d.add(Breaking, "%s value %s removed", what, v)
		}
	}
	for v := range nv {
		if !ov[v] {
			d.add(Feature, "%s value %s added", what, v)
		}
	}
}

func (d *differ) discriminator(name string, o, n *ir.Discriminator) {
	switch {
	case o == nil && n == nil:
		return
	case o == nil:
		d.add(Feature, "union %s discriminator %s added", name, n.Property)
		return
	case n == nil:
		d.add(Breaking, "union %s discriminator %s removed", name, o.Property)
		return
	}
	if o.Property != n.Property {
		d.add(Breaking, "union %s discriminator %s -> %s", name, o.Property, n.Property)
	}
	for k, v := range o.Mapping {
		nv, ok := n.Mapping[k]
		switch {
		case !ok:
			d.add(Breaking, "union %s tag %s removed", name, k)
		case nv != v:
			d.add(Breaking, "union %s tag %s maps %s -> %s", name, k, v, nv)
		}
	}
	for k := range n.Mapping {
		if _, ok := o.Mapping[k]; !ok {
			d.add(Feature, "union %s tag %s added", name, k)
		}
	}
}

func (d *differ) operations(oldOps, newOps []ir.Operation) {
	om, nm := map[string]*ir.Operation{}, map[string]*ir.Operation{}
	for i := range oldOps {
		om[oldOps[i].OperationID] = &oldOps[i]
	}
	for i := range newOps {
		nm[newOps[i].OperationID] = &newOps[i]
	}
	for id, o := range om {
		n, ok := nm[id]
		if !ok {
			d.add(Breaking, "operation %s removed", id)
			continue
		}
		if o.HTTPMethod != n.HTTPMethod || o.Path != n.Path {
			d.add(Breaking, "operation %s moved %s %s -> %s %s", id, o.HTTPMethod, o.Path, n.HTTPMethod, n.Path)
		}
		if o.Group != n.Group {
			d.add(Breaking, "operation %s group %s -> %s", id, o.Group, n.Group)
		}
		d.params(id, "path", o.PathParams, n.PathParams)
		d.params(id, "query", o.QueryParams, n.QueryParams)
		d.params(id, "header", o.HeaderParams, n.HeaderParams)
		d.body(id, o.RequestBody, n.RequestBody)
		if !sameShape(o.Success, n.Success) {
			d.add(Breaking, "operation %s result %s -> %s", id, refString(o.Success), refString(n.Success))
		}
		if o.Auth != n.Auth {
			lvl := Breaking
			if n.Auth == "none" {
				lvl = Feature
			}
			d.add(lvl, "operation %s auth %s -> %s", id, o.Auth, n.Auth)
		}
		os := map[string]bool{}
		for _, s := range o.Scopes {
			os[s] = true
		}
		for _, s := range n.Scopes {
			if !os[s] {
				d.add(Breaking, "operation %s requires scope %s", id, s)
			}
		}
		switch {
		case o.Pagination != nil && n.Pagination == nil:
			d.add(Breaking, "operation %s no longer paginated", id)
		case o.Pagination == nil && n.Pagination != nil:
			d.add(Feature, "operation %s paginated", id)
		case o.Pagination != nil && *o.Pagination != *n.Pagination:
			d.add(Breaking, "operation %s pagination changed", id)
		}
		if o.Idempotent && !n.Idempotent {
			d.add(Breaking, "operation %s no longer idempotent", id)
		}
	}
	for id := range nm {
		if _, ok := om[id]; !ok {
			d.add(Feature, "operation %s added", id)
		}
	}
}

func (d *differ) params(op, in string, oldPs, newPs []ir.Param) {
	om, nm := map[string]*ir.Param{}, map[string]*ir.Param{}
	for i := range oldPs {
		om[oldPs[i].Name] = &oldPs[i]
	}
	for i := range newPs {
		nm[newPs[i].Name] = &newPs[i]
	}
	for name, o := range om {
		n, ok := nm[name]
		if !ok {
			d.add(Breaking, "operation %s %s parameter %s removed", op, in, name)
			continue
		}
		if !sameShape(&o.Type, &n.Type) {
			d.add(Breaking, "operation %s %s parameter %s type %s -> %s", op, in, name, refString(&o.Type), refString(&n.Type))
		}
		if !o.Required && n.Required {
			d.add(Breaking, "operation %s %s parameter %s became required", op, in, name)
		}
		if o.Required && !n.Required {
			d.add(Feature, "operation %s %s parameter %s became optional", op, in, name)
		}
	}
	for name, n := range nm {
		if _, ok := om[name]; ok {
			continue
		}
		if n.Required {
			d.add(Breaking, "operation %s required %s parameter %s added", op, in, name)
		} else {
			d.add(Feature, "operation %s %s parameter %s added", op, in, name)
		}
	}
}

func (d *differ) body(op string, o, n *ir.Body) {
	switch {
	case o == nil && n == nil:
	case o == nil:
		lvl := Feature
		if n.Required {
			lvl = Breaking
		}
		d.add(lvl, "operation %s request body %s added", op, refString(&n.Type))
	case n == nil:
		d.add(Breaking, "operation %s request body removed", op)
	default:
		if o.ContentType != n.ContentType {
			d.add(Breaking, "operation %s request content type %s -> %s", op, o.ContentType, n.ContentType)
		}
		if !sameShape(&o.Type, &n.Type) {
			d.add(Breaking, "operation %s request body %s -> %s", op, refString(&o.Type), refString(&n.Type))
		}
		if !o.Required && n.Required {
			d.add(Breaking, "operation %s request body became required", op)
		}
	}
}

func (d *differ) capabilities(oldCaps, newCaps []ir.Capability) {
	key := func(c *ir.Capability) string { return c.Name + "@" + c.Version }
	om, nm := map[string]*ir.Capability{}, map[string]*ir.Capability{}
	for i := range oldCaps {
		om[key(&oldCaps[i])] = &oldCaps[i]
	}
	for i := range newCaps {
		nm[key(&newCaps[i])] = &newCaps[i]
	}
	for k, o := range om {
		n, ok := nm[k]
		if !ok {
			d.add(Breaking, "capability %s removed", k)
			continue
		}
		if o.Namespace != n.Namespace {
			d.add(Breaking, "capability %s namespace %s -> %s", k, o.Namespace, n.Namespace)
		}
		omsg, nmsg := map[string]*ir.CapabilityMessage{}, map[string]*ir.CapabilityMessage{}
		for i := range o.Messages {
			omsg[o.Messages[i].Name] = &o.Messages[i]
		}
		for i := range n.Messages {
			nmsg[n.Messages[i].Name] = &n.Messages[i]
		}
		for name, om := range omsg {
			nmm, ok := nmsg[name]
			if !ok {
				d.add(Breaking, "capability %s message %s removed", k, name)
				continue
			}
			if om.Direction != nmm.Direction {
				d.add(Breaking, "capability %s message %s direction %s -> %s", k, name, om.Direction, nmm.Direction)
			}
			if !sameShape(&om.Payload, &nmm.Payload) {
				d.add(Breaking, "capability %s message %s payload %s -> %s", k, name, refString(&om.Payload), refString(&nmm.Payload))
			}
		}
		for name := range nmsg {
			if _, ok := omsg[name]; !ok {
				d.add(Feature, "capability %s message %s added", k, name)
			}
		}
		oa, na := map[string]*ir.CapabilityAttribute{}, map[string]*ir.CapabilityAttribute{}
		for i := range o.Attributes {
			oa[o.Attributes[i].Name] = &o.Attributes[i]
		}
		for i := range n.Attributes {
			na[n.Attributes[i].Name] = &n.Attributes[i]
		}
		for name, a := range oa {
			b, ok := na[name]
			if !ok {
				d.add(Breaking, "capability %s attribute %s removed", k, name)
				continue
			}
			if !sameShape(&a.Type, &b.Type) {
				d.add(Breaking, "capability %s attribute %s type %s -> %s", k, name, refString(&a.Type), refString(&b.Type))
			}
		}
		for name := range na {
			if _, ok := oa[name]; !ok {
				d.add(Feature, "capability %s attribute %s added", k, name)
			}
		}
		switch {
		case o.Configuration == nil && n.Configuration != nil:
			d.add(Feature, "capability %s configuration added", k)
		case o.Configuration != nil && n.Configuration == nil:
			d.add(Breaking, "capability %s configuration removed", k)
		case !sameShape(o.Configuration, n.Configuration):
			d.add(Breaking, "capability %s configuration %s -> %s", k, refString(o.Configuration), refString(n.Configuration))
		}
	}
	for k := range nm {
		if _, ok := om[k]; !ok {
			d.add(Feature, "capability %s added", k)
		}
	}
}
