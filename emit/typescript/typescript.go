// Package typescript emits the TypeScript SDK's generated folder (portos-js/src/generated) from the IR.
//
// Output files, all ESM with ".ts" relative imports (the SDK compiles them with
// rewriteRelativeImportExtensions):
//
//	models.ts        one interface/type per IR type, open enums, open unions with type guards
//	operations.ts    one class per operation group, one method per operation, pagination iterators
//	capabilities.ts  typed capability message builders and attribute decoders
//	meta.ts          CONTRACT_VERSION, SPEC_HASH, servers, OAuth facts, error codes and families
//	index.ts         re-exports
//
// Naming rules (stable, documented in the SDK README):
//   - Types keep their IR name (PascalCased when it is not an identifier: Configuration-2 ->
//     Configuration2); a name that would shadow an ECMAScript/TypeScript/fetch global or a
//     runtime export gets the suffix "Model" (Error -> ErrorModel).
//   - Operation methods are the operationId verbatim (client.endpoints.listEndpoints); operations
//     with pagination also get <operationId>All, an async iterator over every item.
//   - Groups are the IR group verbatim (client.endpointGroups); their classes are <Group>Api.
//   - Capability objects are the lowerCamel interface name (power, colorTemperature); messages are
//     the lowerCamel message name (power.turnOff()); attributes live under ATTRIBUTES.
package typescript

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

const header = "// " + emit.Header + "\n\n"

// Emit writes the generated TypeScript code for doc into opts.OutDir.
func Emit(doc *ir.Document, opts emit.Options) error {
	if opts.OutDir == "" {
		return fmt.Errorf("typescript emitter: OutDir is required")
	}
	files, err := Render(doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(opts.OutDir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	// The emitter owns OutDir: remove files it no longer produces.
	entries, err := os.ReadDir(opts.OutDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if _, ok := files[e.Name()]; !ok {
			if err := os.Remove(filepath.Join(opts.OutDir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// Render returns the generated files by name. It is a pure function of doc.
func Render(doc *ir.Document) (map[string]string, error) {
	g, err := newGen(doc)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"models.ts":       g.models(),
		"operations.ts":   g.operations(),
		"capabilities.ts": g.capabilities(),
		"meta.ts":         g.meta(),
		"index.ts": header +
			"export * from './models.ts';\n" +
			"export * from './operations.ts';\n" +
			"export * from './capabilities.ts';\n" +
			"export * from './meta.ts';\n",
	}, nil
}

type gen struct {
	doc    *ir.Document
	types  map[string]*ir.Type
	tsName map[string]string // IR type name -> exported TS name
	used   map[string]bool   // every exported name (models, operations, capabilities, meta, runtime)

	guards     map[string]string // IR type name -> guard function name
	groups     []group
	caps       []capGroup
	capVarName map[*ir.Capability]string
}

type group struct {
	name  string // IR group, e.g. "endpointGroups"
	class string // EndpointGroupsApi
	tag   string
	ops   []*opInfo
}

type capGroup struct {
	name     string
	alias    string           // unversioned alias of the highest version, when there are several
	versions []*ir.Capability // ascending
}

var metaNames = []string{
	"API_VERSION", "CAPABILITIES", "CONTRACT_PACKAGE", "CONTRACT_VERSION", "DEFAULT_BASE_URL",
	"ERROR_CODES", "ERROR_FAMILIES", "IR_VERSION", "OAUTH", "PortosApi", "SERVERS", "SPEC_HASH",
}

func newGen(doc *ir.Document) (*gen, error) {
	g := &gen{
		doc:        doc,
		types:      map[string]*ir.Type{},
		tsName:     map[string]string{},
		used:       map[string]bool{},
		guards:     map[string]string{},
		capVarName: map[*ir.Capability]string{},
	}
	for n := range runtimeNames {
		g.used[n] = true
	}
	for _, n := range metaNames {
		g.used[n] = true
	}
	for i := range doc.Types {
		t := &doc.Types[i]
		if _, dup := g.types[t.Name]; dup {
			return nil, fmt.Errorf("typescript emitter: duplicate type %q", t.Name)
		}
		g.types[t.Name] = t
	}
	// 1. Type names, in IR order (sorted by name).
	for _, t := range doc.Types {
		base := t.Name
		if !isIdent(base) {
			base = pascal(base) // "Configuration-2" -> "Configuration2"
		}
		if globalTypeNames[base] || runtimeNames[base] || reservedWords[base] {
			base += "Model"
		}
		g.tsName[t.Name] = g.alloc(base)
	}
	// 2. Type guards for union variants.
	for _, name := range g.variantTypes() {
		g.guards[name] = g.alloc("is" + g.tsName[name])
	}
	// 3. Operation groups, params interfaces, classes.
	g.buildGroups()
	// 4. Capability objects.
	g.buildCaps()
	return g, nil
}

// alloc reserves base (or base2, base3, ...) as an exported name.
func (g *gen) alloc(base string) string {
	name := base
	for i := 2; g.used[name]; i++ {
		name = fmt.Sprintf("%s%d", base, i)
	}
	g.used[name] = true
	return name
}

// ref renders a type reference; q is the qualifier for named types ("" or "M.").
func (g *gen) ref(r ir.TypeRef, q string) string {
	var s string
	switch r.Kind {
	case ir.RefPrimitive:
		switch r.Primitive {
		case "string":
			s = "string"
		case "integer", "number":
			s = "number"
		case "boolean":
			s = "boolean"
		case "binary":
			s = "Blob"
		default:
			s = "unknown"
		}
	case ir.RefNamed:
		if n, ok := g.tsName[r.Ref]; ok {
			s = q + n
		} else {
			s = "unknown"
		}
	case ir.RefArray:
		inner := "unknown"
		if r.Items != nil {
			inner = g.ref(*r.Items, q)
		}
		if strings.ContainsAny(inner, " |&{") {
			s = "Array<" + inner + ">"
		} else {
			s = inner + "[]"
		}
	case ir.RefMap:
		inner := "unknown"
		if r.Values != nil {
			inner = g.ref(*r.Values, q)
		}
		s = "{ [key: string]: " + inner + " }"
	default:
		s = "unknown"
	}
	if r.Nullable && s != "unknown" {
		s += " | null"
	}
	return s
}

// resolve follows aliases from a reference to the underlying non-alias reference.
func (g *gen) resolve(r ir.TypeRef) ir.TypeRef {
	for i := 0; i < 32 && r.Kind == ir.RefNamed; i++ {
		t, ok := g.types[r.Ref]
		if !ok || t.Kind != ir.KindAlias || t.Target == nil {
			return r
		}
		r = *t.Target
	}
	return r
}

// namedType returns the named type a reference resolves to, if any.
func (g *gen) namedType(r ir.TypeRef) *ir.Type {
	r = g.resolve(r)
	if r.Kind != ir.RefNamed {
		return nil
	}
	return g.types[r.Ref]
}

// variantTypes lists the named object types used as union variants, sorted.
func (g *gen) variantTypes() []string {
	seen := map[string]bool{}
	for _, t := range g.doc.Types {
		if t.Kind != ir.KindUnion {
			continue
		}
		for _, v := range t.Variants {
			if v.Kind != ir.RefNamed {
				continue
			}
			if vt, ok := g.types[v.Ref]; ok && vt.Kind == ir.KindObject {
				seen[v.Ref] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (g *gen) meta() string {
	var b strings.Builder
	b.WriteString(header)
	c := g.doc.Contract
	b.WriteString("/** The contract package this SDK was generated from. */\n")
	fmt.Fprintf(&b, "export const CONTRACT_PACKAGE = %s;\n", quote(c.Package))
	b.WriteString("/** The contract package version this SDK was generated from; sent in the User-Agent. */\n")
	fmt.Fprintf(&b, "export const CONTRACT_VERSION = %s;\n", quote(c.Version))
	b.WriteString("/** The OpenAPI info.version of the contract. */\n")
	fmt.Fprintf(&b, "export const API_VERSION = %s;\n", quote(c.APIVersion))
	b.WriteString("/** sha256 of the contract's openapi.json and capabilities.json. */\n")
	fmt.Fprintf(&b, "export const SPEC_HASH = %s;\n", quote(c.SpecHash))
	b.WriteString("/** The IR schema version the generator read. */\n")
	fmt.Fprintf(&b, "export const IR_VERSION = %d;\n\n", g.doc.IRVersion)

	b.WriteString("/** The servers the contract lists. */\n")
	b.WriteString("export const SERVERS: readonly { readonly url: string; readonly description?: string }[] = [\n")
	for _, s := range g.doc.Servers {
		if s.Description != "" {
			fmt.Fprintf(&b, "  { url: %s, description: %s },\n", quote(s.URL), quote(s.Description))
		} else {
			fmt.Fprintf(&b, "  { url: %s },\n", quote(s.URL))
		}
	}
	b.WriteString("];\n\n")
	base := ""
	if len(g.doc.Servers) > 0 {
		base = g.doc.Servers[0].URL
	}
	b.WriteString("/** The default API base URL (the contract's first server). */\n")
	fmt.Fprintf(&b, "export const DEFAULT_BASE_URL = %s;\n\n", quote(base))

	a := g.doc.Auth
	b.WriteString("/** OAuth facts from the contract's security schemes. */\n")
	b.WriteString("export const OAUTH = {\n")
	fmt.Fprintf(&b, "  authorizationUrl: %s,\n", quote(a.AuthorizationURL))
	fmt.Fprintf(&b, "  tokenUrl: %s,\n", quote(a.TokenURL))
	b.WriteString("  scopes: {\n")
	scopes := make([]string, 0, len(a.Scopes))
	for s := range a.Scopes {
		scopes = append(scopes, s)
	}
	sort.Strings(scopes)
	for _, s := range scopes {
		fmt.Fprintf(&b, "    %s: %s,\n", key(s), quote(a.Scopes[s]))
	}
	b.WriteString("  },\n} as const;\n\n")

	writeList := func(name, doc string, vals []ir.EnumValue) {
		b.WriteString("/** " + doc + " */\n")
		fmt.Fprintf(&b, "export const %s = [\n", name)
		for _, v := range vals {
			fmt.Fprintf(&b, "  %s,\n", literal(v.Value))
		}
		b.WriteString("] as const;\n")
	}
	writeList("ERROR_CODES", "Every API error code the contract enumerates.", g.doc.ErrorCodes)
	b.WriteString("\n")
	writeList("ERROR_FAMILIES", "Every API error family the contract enumerates.", g.doc.ErrorFamilies)
	return b.String()
}
