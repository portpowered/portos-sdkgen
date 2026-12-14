// Package swift emits the Swift SDK's generated folder (portos-swift/Sources/PortOS/Generated) from the IR.
//
// Output files (all in the PortOS module, next to the hand-written runtime):
//
//	Contract.swift         PortOSContract: contract version, spec hash, servers, OAuth facts, error codes and families
//	Models+<L>.swift       one declaration per IR type whose Swift name starts with <L>: structs, open enums
//	                       (RawRepresentable structs), open unions (enums with an unknown case), typealiases
//	API.swift              PortOSAPI: one property per operation group
//	API+<Group>.swift      one struct per operation group, one async method per operation, parameter structs,
//	                       pagination sequences
//	Capabilities.swift     the capability index (PortOSCapabilities.all)
//	Capabilities+<L>.swift typed capability message builders and attribute descriptors
//
// Models are split by first letter so the Swift compiler type-checks them in parallel batches and
// a contract change touches few files.
//
// Naming rules (stable, documented in the SDK README):
//   - Types keep their IR name (PascalCased when it is not an identifier: Configuration-2 ->
//     Configuration2); a name that would shadow a Swift standard-library, Foundation or runtime type
//     gets the suffix "Model" (Error -> ErrorModel).
//   - Properties, parameters and enum values are lowerCamelCase of the wire name (device_type ->
//     deviceType, LIGHT_BULB -> lightBulb, Idempotency-Key -> idempotencyKey); keywords are escaped
//     with backticks; a name starting with a digit gets "_".
//   - Operation methods are the operationId verbatim (client.api.endpoints.listEndpoints); operations
//     with pagination also get <operationId>All, an AsyncSequence over every item.
//   - Groups are the IR group verbatim (api.endpointGroups); their structs are <Group>API.
//   - Capability constants are the lowerCamel interface name (power, colorTemperature) of type
//     <Interface>Capability; messages are the lowerCamel message name (power.turnOff()); attributes
//     live under .attributes.
package swift

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

const header = "// " + emit.Header + "\n\n"

// Emit writes the generated Swift code for doc into opts.OutDir.
func Emit(doc *ir.Document, opts emit.Options) error {
	if opts.OutDir == "" {
		return fmt.Errorf("swift emitter: OutDir is required")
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
	files := map[string]string{
		"Contract.swift":     g.meta(),
		"API.swift":          g.rootAPI(),
		"Capabilities.swift": g.capabilityIndex(),
	}
	for name, content := range g.models() {
		files[name] = content
	}
	for name, content := range g.operationFiles() {
		files[name] = content
	}
	for name, content := range g.capabilityFiles() {
		files[name] = content
	}
	return files, nil
}

type gen struct {
	doc       *ir.Document
	types     map[string]*ir.Type
	swiftName map[string]string // IR type name -> Swift type name
	used      map[string]bool   // every type-level name in the module
	values    map[string]bool   // every global value name (capability constants)
	boxed     map[string]map[string]bool

	groups     []group
	caps       []capGroup
	capType    map[*ir.Capability]string // Swift struct name
	capVarName map[*ir.Capability]string // global constant name

	rootName, contractName, capIndexName string
}

type group struct {
	name   string // IR group, e.g. "endpointGroups"
	prop   string // Swift property name on PortOSAPI
	strct  string // EndpointGroupsAPI
	tag    string
	ops    []*opInfo
	fileID string
}

type capGroup struct {
	name     string
	alias    string           // unversioned constant for the highest version, when there are several
	versions []*ir.Capability // ascending
}

func newGen(doc *ir.Document) (*gen, error) {
	g := &gen{
		doc:        doc,
		types:      map[string]*ir.Type{},
		swiftName:  map[string]string{},
		used:       map[string]bool{},
		values:     map[string]bool{},
		boxed:      map[string]map[string]bool{},
		capType:    map[*ir.Capability]string{},
		capVarName: map[*ir.Capability]string{},
	}
	for n := range runtimeNames {
		g.used[n] = true
	}
	for n := range systemTypeNames {
		g.used[n] = true
	}
	for i := range doc.Types {
		t := &doc.Types[i]
		if _, dup := g.types[t.Name]; dup {
			return nil, fmt.Errorf("swift emitter: duplicate type %q", t.Name)
		}
		g.types[t.Name] = t
	}
	// 1. Type names, in IR order (sorted by name).
	for _, t := range doc.Types {
		base := t.Name
		if !isIdent(base) {
			base = pascal(base) // "Configuration-2" -> "Configuration2"
		}
		if systemTypeNames[base] || runtimeNames[base] || keywords[base] {
			base += "Model"
		}
		g.swiftName[t.Name] = g.alloc(base)
	}
	g.rootName = g.alloc("PortOSAPI")
	g.contractName = g.alloc("PortOSContract")
	g.capIndexName = g.alloc("PortOSCapabilities")
	g.findBoxed()
	// 2. Operation groups and parameter structs.
	g.buildGroups()
	// 3. Capability structs and constants.
	g.buildCaps()
	return g, nil
}

// alloc reserves base (or base2, base3, ...) as a type-level name.
func (g *gen) alloc(base string) string {
	name := base
	for i := 2; g.used[name]; i++ {
		name = fmt.Sprintf("%s%d", base, i)
	}
	g.used[name] = true
	return name
}

// allocValue reserves base (or base2, ...) as a global value name.
func (g *gen) allocValue(base string) string {
	name := base
	for i := 2; g.values[name]; i++ {
		name = fmt.Sprintf("%s%d", base, i)
	}
	g.values[name] = true
	return name
}

// ref renders a type reference without an outer Optional.
func (g *gen) ref(r ir.TypeRef) string {
	switch r.Kind {
	case ir.RefPrimitive:
		switch r.Primitive {
		case "string":
			return "String"
		case "integer":
			if r.Format == "int64" {
				return "Int64"
			}
			return "Int"
		case "number":
			return "Double"
		case "boolean":
			return "Bool"
		case "binary":
			return "Data"
		default:
			return "JSONValue"
		}
	case ir.RefNamed:
		if n, ok := g.swiftName[r.Ref]; ok {
			return n
		}
		return "JSONValue"
	case ir.RefArray:
		if r.Items == nil {
			return "[JSONValue]"
		}
		return "[" + g.inner(*r.Items) + "]"
	case ir.RefMap:
		if r.Values == nil {
			return "[String: JSONValue]"
		}
		return "[String: " + g.inner(*r.Values) + "]"
	}
	return "JSONValue"
}

// inner renders an element type of a collection, Optional when nullable.
func (g *gen) inner(r ir.TypeRef) string {
	s := g.ref(r)
	if r.Nullable && s != "JSONValue" {
		s += "?"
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

// isStringRef reports whether a reference resolves to a plain string.
func (g *gen) isStringRef(r ir.TypeRef) bool {
	r = g.resolve(r)
	return r.Kind == ir.RefPrimitive && r.Primitive == "string"
}

// findBoxed marks object fields that close a cycle of direct (non-collection) references: a Swift
// struct cannot contain itself, so those fields are stored in an Indirect box.
func (g *gen) findBoxed() {
	direct := func(name string) []string {
		t := g.types[name]
		if t == nil || t.Kind != ir.KindObject {
			return nil
		}
		var out []string
		for _, f := range t.Fields {
			if nt := g.namedType(f.Type); nt != nil && nt.Kind == ir.KindObject {
				out = append(out, nt.Name)
			}
		}
		return out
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
			stack = append(stack, direct(n)...)
		}
		return false
	}
	for _, t := range g.doc.Types {
		if t.Kind != ir.KindObject {
			continue
		}
		for _, f := range t.Fields {
			nt := g.namedType(f.Type)
			if nt == nil || nt.Kind != ir.KindObject {
				continue
			}
			if reaches(nt.Name, t.Name) {
				if g.boxed[t.Name] == nil {
					g.boxed[t.Name] = map[string]bool{}
				}
				g.boxed[t.Name][f.Name] = true
			}
		}
	}
}

// fileKey is the file a declaration with this Swift name goes to: its first letter, upper-cased.
func fileKey(name string) string {
	r := []rune(name)
	if len(r) == 0 || !unicode.IsLetter(r[0]) {
		return "Other"
	}
	return string(unicode.ToUpper(r[0]))
}

func (g *gen) meta() string {
	var b strings.Builder
	b.WriteString(header)
	c := g.doc.Contract
	b.WriteString("/// The Port OS contract this SDK was generated from.\n")
	fmt.Fprintf(&b, "public enum %s {\n", g.contractName)
	b.WriteString("    /// The contract package this SDK was generated from.\n")
	fmt.Fprintf(&b, "    public static let package = %s\n", quote(c.Package))
	b.WriteString("    /// The contract package version this SDK was generated from; sent in the User-Agent.\n")
	fmt.Fprintf(&b, "    public static let version = %s\n", quote(c.Version))
	b.WriteString("    /// The OpenAPI info.version of the contract.\n")
	fmt.Fprintf(&b, "    public static let apiVersion = %s\n", quote(c.APIVersion))
	b.WriteString("    /// sha256 of the contract's openapi.json and capabilities.json.\n")
	fmt.Fprintf(&b, "    public static let specHash = %s\n", quote(c.SpecHash))
	b.WriteString("    /// The IR schema version the generator read.\n")
	fmt.Fprintf(&b, "    public static let irVersion = %d\n\n", g.doc.IRVersion)

	b.WriteString("    /// The server URLs the contract lists.\n")
	b.WriteString("    public static let servers: [String] = [\n")
	for _, s := range g.doc.Servers {
		fmt.Fprintf(&b, "        %s,\n", quote(s.URL))
	}
	b.WriteString("    ]\n")
	base := ""
	if len(g.doc.Servers) > 0 {
		base = g.doc.Servers[0].URL
	}
	b.WriteString("    /// The default API base URL (the contract's first server).\n")
	fmt.Fprintf(&b, "    public static let defaultBaseURL = %s\n\n", quote(base))

	a := g.doc.Auth
	b.WriteString("    /// The OAuth authorization endpoint from the contract's security schemes.\n")
	fmt.Fprintf(&b, "    public static let authorizationURL = %s\n", quote(a.AuthorizationURL))
	b.WriteString("    /// The OAuth token endpoint from the contract's security schemes.\n")
	fmt.Fprintf(&b, "    public static let tokenURL = %s\n", quote(a.TokenURL))
	b.WriteString("    /// The OAuth scopes the contract defines, with their descriptions.\n")
	scopes := make([]string, 0, len(a.Scopes))
	for s := range a.Scopes {
		scopes = append(scopes, s)
	}
	sort.Strings(scopes)
	if len(scopes) == 0 {
		b.WriteString("    public static let scopes: [String: String] = [:]\n\n")
	} else {
		b.WriteString("    public static let scopes: [String: String] = [\n")
		for _, s := range scopes {
			fmt.Fprintf(&b, "        %s: %s,\n", quote(s), quote(a.Scopes[s]))
		}
		b.WriteString("    ]\n\n")
	}

	writeList := func(name, doc string, vals []ir.EnumValue) {
		b.WriteString("    /// " + doc + "\n")
		if len(vals) == 0 {
			fmt.Fprintf(&b, "    public static let %s: [String] = []\n", name)
			return
		}
		fmt.Fprintf(&b, "    public static let %s: [String] = [\n", name)
		for _, v := range vals {
			fmt.Fprintf(&b, "        %s,\n", quote(fmt.Sprint(v.Value)))
		}
		b.WriteString("    ]\n")
	}
	writeList("errorCodes", "Every API error code the contract enumerates.", g.doc.ErrorCodes)
	writeList("errorFamilies", "Every API error family the contract enumerates.", g.doc.ErrorFamilies)
	b.WriteString("}\n")
	return b.String()
}
