package rust

import (
	"fmt"
	"sort"

	"github.com/portpowered/portos-sdkgen/ir"
)

type gen struct {
	doc   *ir.Document
	types map[string]*ir.Type // by IR name
	names map[string]string   // IR name -> Rust type name
	// boxed marks direct references that close a cycle: "<owner IR name>\x00<field wire name or variant index>".
	boxed map[string]bool
	// newtype marks aliases whose expansion contains themselves; they become tuple structs.
	newtype map[string]bool
	// raw marks discriminator-less unions kept as raw JSON (see rawUnion).
	raw map[string]bool
	// envelope marks types reachable only through a raw union's variants (the per-message
	// capability envelopes and their headers). They go to envelopes.rs behind the
	// `envelopes` feature, which halves the model count the default build compiles.
	envelope map[string]bool
}

func newGen(doc *ir.Document) (*gen, error) {
	g := &gen{
		doc:     doc,
		types:   map[string]*ir.Type{},
		names:   map[string]string{},
		boxed:   map[string]bool{},
		newtype: map[string]bool{},
	}
	used := newUniquer("")
	for i := range doc.Types {
		t := &doc.Types[i]
		if _, dup := g.types[t.Name]; dup {
			return nil, fmt.Errorf("rust emitter: duplicate type %q", t.Name)
		}
		g.types[t.Name] = t
		g.names[t.Name] = used.name(typeName(t.Name))
	}
	if err := g.checkRefs(); err != nil {
		return nil, err
	}
	g.findNewtypes()
	g.findBoxes()
	g.findEnvelopes()
	return g, nil
}

func (g *gen) findEnvelopes() {
	g.raw = map[string]bool{}
	g.envelope = map[string]bool{}
	for i := range g.doc.Types {
		t := &g.doc.Types[i]
		if t.Kind == ir.KindUnion && t.Discriminator == nil {
			vs := g.variants(t)
			if len(vs) > maxTriedVariants || g.ambiguous(vs) {
				g.raw[t.Name] = true
			}
		}
	}
	// reached walks every reference except raw-union variants.
	reached := map[string]bool{}
	var visit func(r *ir.TypeRef)
	visit = func(r *ir.TypeRef) {
		walkRef(r, func(n string) {
			if reached[n] {
				return
			}
			reached[n] = true
			t := g.types[n]
			for i := range t.Fields {
				visit(&t.Fields[i].Type)
			}
			if !g.raw[n] {
				for i := range t.Variants {
					visit(&t.Variants[i])
				}
			}
			visit(t.AdditionalProperties)
			visit(t.Target)
		})
	}
	for i := range g.doc.Operations {
		op := &g.doc.Operations[i]
		for _, ps := range [][]ir.Param{op.PathParams, op.QueryParams, op.HeaderParams} {
			for j := range ps {
				visit(&ps[j].Type)
			}
		}
		if op.RequestBody != nil {
			visit(&op.RequestBody.Type)
		}
		for j := range op.Responses {
			visit(op.Responses[j].Type)
		}
		visit(op.Success)
	}
	for i := range g.doc.Capabilities {
		c := &g.doc.Capabilities[i]
		for j := range c.Messages {
			visit(&c.Messages[j].Payload)
		}
		for j := range c.Attributes {
			visit(&c.Attributes[j].Type)
		}
		visit(c.Configuration)
	}
	api := reached
	reached = map[string]bool{}
	for i := range g.doc.Types {
		t := &g.doc.Types[i]
		if g.raw[t.Name] {
			for j := range t.Variants {
				visit(&t.Variants[j])
			}
		}
	}
	for n := range reached {
		if !api[n] {
			g.envelope[n] = true
		}
	}
}

func (g *gen) checkRefs() error {
	var bad []string
	visit := func(where string, r *ir.TypeRef) {
		walkRef(r, func(n string) {
			if _, ok := g.types[n]; !ok {
				bad = append(bad, where+" -> "+n)
			}
		})
	}
	for _, t := range g.doc.Types {
		for i := range t.Fields {
			visit(t.Name, &t.Fields[i].Type)
		}
		for i := range t.Variants {
			visit(t.Name, &t.Variants[i])
		}
		visit(t.Name, t.AdditionalProperties)
		visit(t.Name, t.Target)
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return fmt.Errorf("rust emitter: unknown type references: %v", bad)
	}
	return nil
}

// walkRef calls fn for every named type anywhere inside r.
func walkRef(r *ir.TypeRef, fn func(string)) {
	if r == nil {
		return
	}
	switch r.Kind {
	case ir.RefNamed:
		fn(r.Ref)
	case ir.RefArray:
		walkRef(r.Items, fn)
	case ir.RefMap:
		walkRef(r.Values, fn)
	}
}

// findNewtypes marks aliases that reach themselves through alias expansion only
// (type A = Vec<A> is illegal in Rust; struct A(Vec<A>) is fine).
func (g *gen) findNewtypes() {
	for _, t := range g.doc.Types {
		if t.Kind != ir.KindAlias {
			continue
		}
		seen := map[string]bool{}
		var reaches func(name string) bool
		reaches = func(name string) bool {
			found := false
			walkRef(g.types[name].Target, func(n string) {
				if found {
					return
				}
				if n == t.Name {
					found = true
					return
				}
				if g.types[n].Kind == ir.KindAlias && !seen[n] {
					seen[n] = true
					found = reaches(n)
				}
			})
			return found
		}
		if reaches(t.Name) {
			g.newtype[t.Name] = true
		}
	}
}

type edge struct {
	from, key, to string
}

// directEdges lists references stored inline (not behind Vec or a map).
func (g *gen) directEdges() []edge {
	var out []edge
	for _, t := range g.doc.Types {
		switch t.Kind {
		case ir.KindObject:
			for _, f := range t.Fields {
				if f.Type.Kind == ir.RefNamed {
					out = append(out, edge{t.Name, f.Name, f.Type.Ref})
				}
			}
		case ir.KindUnion:
			for i, v := range t.Variants {
				if v.Kind == ir.RefNamed {
					out = append(out, edge{t.Name, fmt.Sprint(i), v.Ref})
				}
			}
		case ir.KindAlias:
			if t.Target != nil && t.Target.Kind == ir.RefNamed {
				out = append(out, edge{t.Name, "", t.Target.Ref})
			}
		}
	}
	return out
}

// findBoxes boxes every direct reference whose ends share a strongly connected component.
func (g *gen) findBoxes() {
	edges := g.directEdges()
	adj := map[string][]string{}
	for _, e := range edges {
		adj[e.from] = append(adj[e.from], e.to)
	}
	comp := tarjan(g.doc.Types, adj)
	for _, e := range edges {
		if comp[e.from] == comp[e.to] && e.key != "" {
			g.boxed[e.from+"\x00"+e.key] = true
		}
	}
}

func tarjan(types []ir.Type, adj map[string][]string) map[string]int {
	index := map[string]int{}
	low := map[string]int{}
	onStack := map[string]bool{}
	comp := map[string]int{}
	var stack []string
	next, ncomp := 0, 0
	var strong func(v string)
	strong = func(v string) {
		index[v], low[v] = next, next
		next++
		stack = append(stack, v)
		onStack[v] = true
		for _, w := range adj[v] {
			if _, ok := index[w]; !ok {
				strong(w)
				low[v] = min(low[v], low[w])
			} else if onStack[w] {
				low[v] = min(low[v], index[w])
			}
		}
		if low[v] == index[v] {
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp[w] = ncomp
				if w == v {
					break
				}
			}
			ncomp++
		}
	}
	for _, t := range types {
		if _, ok := index[t.Name]; !ok {
			strong(t.Name)
		}
	}
	return comp
}

// rtype renders a type reference. prefix qualifies named types ("" inside models.rs, "m::" elsewhere).
func (g *gen) rtype(r ir.TypeRef, prefix string) string {
	inner := g.rtypeNonNull(r, prefix)
	if r.Nullable {
		return "Option<" + inner + ">"
	}
	return inner
}

func (g *gen) rtypeNonNull(r ir.TypeRef, prefix string) string {
	switch r.Kind {
	case ir.RefNamed:
		return prefix + g.names[r.Ref]
	case ir.RefArray:
		if r.Items == nil {
			return "Vec<serde_json::Value>"
		}
		return "Vec<" + g.rtype(*r.Items, prefix) + ">"
	case ir.RefMap:
		if r.Values == nil {
			return "serde_json::Map<String, serde_json::Value>"
		}
		return "std::collections::BTreeMap<String, " + g.rtype(*r.Values, prefix) + ">"
	default:
		return primitive(r)
	}
}

func primitive(r ir.TypeRef) string {
	switch r.Primitive {
	case "string", "binary":
		return "String"
	case "integer":
		return "i64"
	case "number":
		return "f64"
	case "boolean":
		return "bool"
	default:
		return "serde_json::Value"
	}
}

// resolve follows aliases (not newtypes) to the underlying reference.
func (g *gen) resolve(r ir.TypeRef) ir.TypeRef {
	for i := 0; i < 32 && r.Kind == ir.RefNamed; i++ {
		t := g.types[r.Ref]
		if t.Kind != ir.KindAlias || g.newtype[t.Name] || t.Target == nil {
			break
		}
		nullable := r.Nullable
		r = *t.Target
		r.Nullable = r.Nullable || nullable
	}
	return r
}
