// Package kotlin emits the Kotlin SDK's generated source tree (portos-kotlin/src/generated/kotlin) from the IR.
//
// Output files, relative to the output directory, under the base package (default
// com.portoperatingsystem.portos; emit.Options.PackageName overrides it):
//
//	<pkg>/Contract.kt                    CONTRACT_VERSION, SPEC_HASH, servers, OAuth facts, error codes and families
//	<pkg>/models/Models<A-Z>.kt          one type per IR type, files split by the first letter of the name
//	<pkg>/api/<Group>Api.kt              one class per operation group with its parameter classes
//	<pkg>/api/PortosApi.kt               every group, one property each
//	<pkg>/capabilities/<Name>.kt         typed capability message builders and attribute descriptors
//	<pkg>/capabilities/Capabilities.kt   CAPABILITIES, every interface version by "<name>@<version>"
//
// The generated code relies on the hand-written runtime in the base package (PortosJson,
// RequestExecutor, RequestSpec, RequestOptions, HttpResult, OpenUnionSerializer, paginate,
// CapabilityMessage, CapabilityAttribute, CapabilityInterface).
//
// Naming rules (stable, documented in the SDK README):
//   - Types keep their IR name (PascalCased when it is not an identifier); a name that would shadow
//     a Kotlin default import, a kotlinx type or a runtime name gets the suffix "Model" (Error -> ErrorModel).
//   - Properties are camelCase of the wire name, with @SerialName when they differ; hard keywords are
//     escaped with backticks.
//   - Enums are open value classes: PowerState("ON"), with known values as companion constants in
//     UPPER_SNAKE (PowerState.ON); unknown values round-trip.
//   - Unions are sealed interfaces with one wrapper class per variant and Unknown(json); unions without
//     a discriminator whose variants cannot be told apart (the capability envelope unions) keep raw JSON.
//   - Operation methods are the operationId verbatim (portos.api.endpoints.listEndpoints); paginated
//     operations also get <operationId>All returning a Flow of items.
//   - Capability objects are PascalCase interface names (Power, ColorTemperature); with several versions,
//     PowerV1_0, PowerV2_0 and Power (the highest). Messages are lowerCamel (Power.turnOff()); attributes
//     live in the nested Attributes object.
package kotlin

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

// DefaultPackage is the base package of the Kotlin SDK.
const DefaultPackage = "com.portoperatingsystem.portos"

const headerLine = "// " + emit.Header + "\n"

// Emit writes the generated Kotlin sources for doc into opts.OutDir, which it owns completely.
func Emit(doc *ir.Document, opts emit.Options) error {
	if opts.OutDir == "" {
		return fmt.Errorf("kotlin emitter: OutDir is required")
	}
	files, err := Render(doc, opts.PackageName)
	if err != nil {
		return err
	}
	for name, content := range files {
		p := filepath.Join(opts.OutDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return err
		}
	}
	// Remove files the emitter no longer produces, then empty directories.
	var dirs []string
	err = filepath.WalkDir(opts.OutDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != opts.OutDir {
				dirs = append(dirs, p)
			}
			return nil
		}
		rel, err := filepath.Rel(opts.OutDir, p)
		if err != nil {
			return err
		}
		if _, ok := files[filepath.ToSlash(rel)]; !ok {
			return os.Remove(p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		if entries, err := os.ReadDir(d); err == nil && len(entries) == 0 {
			if err := os.Remove(d); err != nil {
				return err
			}
		}
	}
	return nil
}

// Render returns the generated files by slash-separated relative path. It is a pure function of doc.
func Render(doc *ir.Document, pkg string) (map[string]string, error) {
	if pkg == "" {
		pkg = DefaultPackage
	}
	g, err := newGen(doc, pkg)
	if err != nil {
		return nil, err
	}
	dir := strings.ReplaceAll(pkg, ".", "/")
	files := map[string]string{dir + "/Contract.kt": g.meta()}
	for name, content := range g.models() {
		files[dir+"/models/"+name] = content
	}
	for name, content := range g.operations() {
		files[dir+"/api/"+name] = content
	}
	for name, content := range g.capabilities() {
		files[dir+"/capabilities/"+name] = content
	}
	return files, nil
}

type gen struct {
	doc    *ir.Document
	pkg    string
	types  map[string]*ir.Type
	ktName map[string]string            // IR type name -> Kotlin name
	consts map[string]map[string]string // enum IR name -> value -> constant name
	raw    map[string]bool              // unions kept as raw JSON
	groups []*group
	caps   []*capGroup
}

func newGen(doc *ir.Document, pkg string) (*gen, error) {
	g := &gen{
		doc:    doc,
		pkg:    pkg,
		types:  map[string]*ir.Type{},
		ktName: map[string]string{},
		consts: map[string]map[string]string{},
		raw:    map[string]bool{},
	}
	for i := range doc.Types {
		t := &doc.Types[i]
		if _, dup := g.types[t.Name]; dup {
			return nil, fmt.Errorf("kotlin emitter: duplicate type %q", t.Name)
		}
		g.types[t.Name] = t
	}
	u := newUniquer()
	for n := range reservedTypeNames {
		u.used[n] = true
	}
	for _, t := range doc.Types {
		base := t.Name
		if !isIdent(base) {
			base = pascal(base)
		}
		if reservedTypeNames[base] || hardKeywords[base] {
			base += "Model"
		}
		g.ktName[t.Name] = u.name(base)
	}
	for _, t := range doc.Types {
		if t.Kind != ir.KindEnum {
			continue
		}
		cu := newUniquer("Companion")
		m := map[string]string{}
		for _, v := range t.Values {
			key := fmt.Sprint(v.Value)
			if _, ok := m[key]; ok {
				continue
			}
			var c string
			if t.EnumBase == "integer" {
				c = "V" + strings.ReplaceAll(jsonText(v.Value), "-", "NEG")
			} else {
				c = screaming(key)
			}
			m[key] = cu.name(c)
		}
		g.consts[t.Name] = m
	}
	for i := range doc.Types {
		t := &doc.Types[i]
		if t.Kind == ir.KindUnion && t.Discriminator == nil && (len(t.Variants) > maxTriedVariants || g.ambiguous(t)) {
			g.raw[t.Name] = true
		}
	}
	g.buildGroups()
	g.buildCaps()
	return g, nil
}

// qualified is the fully qualified Kotlin name of a model.
func (g *gen) qualified(irName string) string { return g.pkg + ".models." + g.ktName[irName] }

// kt renders a type reference. fq qualifies model names fully (inside union bodies, where a
// variant wrapper class can shadow the model it wraps).
func (g *gen) kt(r ir.TypeRef, fq bool) string {
	var s string
	switch r.Kind {
	case ir.RefPrimitive:
		s = primitive(r)
	case ir.RefNamed:
		if _, ok := g.ktName[r.Ref]; !ok {
			s = "JsonElement"
		} else if fq {
			s = g.qualified(r.Ref)
		} else {
			s = g.ktName[r.Ref]
		}
	case ir.RefArray:
		inner := "JsonElement"
		if r.Items != nil {
			inner = g.kt(*r.Items, fq)
		}
		s = "List<" + inner + ">"
	case ir.RefMap:
		inner := "JsonElement"
		if r.Values != nil {
			inner = g.kt(*r.Values, fq)
		}
		s = "Map<String, " + inner + ">"
	default:
		s = "JsonElement"
	}
	if r.Nullable {
		s += "?"
	}
	return s
}

func primitive(r ir.TypeRef) string {
	switch r.Primitive {
	case "string", "binary":
		return "String"
	case "integer":
		if r.Format == "int32" {
			return "Int"
		}
		return "Long"
	case "number":
		if r.Format == "float" {
			return "Float"
		}
		return "Double"
	case "boolean":
		return "Boolean"
	}
	return "JsonElement"
}

// resolve follows aliases to the underlying non-alias reference.
func (g *gen) resolve(r ir.TypeRef) ir.TypeRef {
	for i := 0; i < 32 && r.Kind == ir.RefNamed; i++ {
		t, ok := g.types[r.Ref]
		if !ok || t.Kind != ir.KindAlias || t.Target == nil {
			return r
		}
		nullable := r.Nullable
		r = *t.Target
		r.Nullable = r.Nullable || nullable
	}
	return r
}

func (g *gen) namedType(r ir.TypeRef) *ir.Type {
	r = g.resolve(r)
	if r.Kind != ir.RefNamed {
		return nil
	}
	return g.types[r.Ref]
}

func fileHeader(pkg string, imports []string) string {
	var b strings.Builder
	b.WriteString(headerLine)
	b.WriteString("@file:Suppress(\"ktlint\", \"RedundantVisibilityModifier\", \"unused\")\n\n")
	b.WriteString("package " + pkg + "\n\n")
	sort.Strings(imports)
	prev := ""
	for _, imp := range imports {
		if imp == prev {
			continue
		}
		prev = imp
		b.WriteString("import " + imp + "\n")
	}
	if len(imports) > 0 {
		b.WriteString("\n")
	}
	return b.String()
}

// importsFor returns the imports a file body needs, from a candidate list of fully qualified names.
func importsFor(body string, candidates ...string) []string {
	var out []string
	for _, c := range candidates {
		simple := c[strings.LastIndex(c, ".")+1:]
		if containsWord(body, simple) {
			out = append(out, c)
		}
	}
	return out
}

// containsWord reports whether w occurs in s as a whole identifier.
func containsWord(s, w string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], w)
		if j < 0 {
			return false
		}
		j += i
		before := j == 0 || !isIdentRune(s[j-1])
		after := j+len(w) >= len(s) || !isIdentRune(s[j+len(w)])
		if before && after {
			return true
		}
		i = j + 1
	}
}

func isIdentRune(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func (g *gen) meta() string {
	var b strings.Builder
	b.WriteString(headerLine)
	b.WriteString("@file:JvmName(\"Contract\")\n\n")
	b.WriteString("package " + g.pkg + "\n\n")
	c := g.doc.Contract
	b.WriteString("/** The contract package this SDK was generated from. */\n")
	fmt.Fprintf(&b, "public const val CONTRACT_PACKAGE: String = %s\n\n", str(c.Package))
	b.WriteString("/** The contract package version this SDK was generated from; sent in the User-Agent. */\n")
	fmt.Fprintf(&b, "public const val CONTRACT_VERSION: String = %s\n\n", str(c.Version))
	b.WriteString("/** The OpenAPI info.version of the contract. */\n")
	fmt.Fprintf(&b, "public const val API_VERSION: String = %s\n\n", str(c.APIVersion))
	b.WriteString("/** sha256 of the contract's openapi.json and capabilities.json. */\n")
	fmt.Fprintf(&b, "public const val SPEC_HASH: String = %s\n\n", str(c.SpecHash))
	b.WriteString("/** The IR schema version the generator read. */\n")
	fmt.Fprintf(&b, "public const val IR_VERSION: Int = %d\n\n", g.doc.IRVersion)

	b.WriteString("/** A server the contract lists. */\n")
	b.WriteString("public data class ContractServer(public val url: String, public val description: String? = null)\n\n")
	b.WriteString("/** The servers the contract lists. */\n")
	b.WriteString("public val SERVERS: List<ContractServer> = listOf(\n")
	for _, s := range g.doc.Servers {
		if s.Description != "" {
			fmt.Fprintf(&b, "    ContractServer(%s, %s),\n", str(s.URL), str(s.Description))
		} else {
			fmt.Fprintf(&b, "    ContractServer(%s),\n", str(s.URL))
		}
	}
	b.WriteString(")\n\n")
	base := ""
	if len(g.doc.Servers) > 0 {
		base = g.doc.Servers[0].URL
	}
	b.WriteString("/** The default API base URL (the contract's first server). */\n")
	fmt.Fprintf(&b, "public const val DEFAULT_BASE_URL: String = %s\n\n", str(base))

	a := g.doc.Auth
	b.WriteString("/** The OAuth authorization endpoint from the contract's security schemes. */\n")
	fmt.Fprintf(&b, "public const val OAUTH_AUTHORIZATION_URL: String = %s\n\n", str(a.AuthorizationURL))
	b.WriteString("/** The OAuth token endpoint from the contract's security schemes. */\n")
	fmt.Fprintf(&b, "public const val OAUTH_TOKEN_URL: String = %s\n\n", str(a.TokenURL))
	b.WriteString("/** The OAuth scopes the contract declares, with their descriptions. */\n")
	b.WriteString("public val OAUTH_SCOPES: Map<String, String> = linkedMapOf(\n")
	scopes := make([]string, 0, len(a.Scopes))
	for s := range a.Scopes {
		scopes = append(scopes, s)
	}
	sort.Strings(scopes)
	for _, s := range scopes {
		fmt.Fprintf(&b, "    %s to %s,\n", str(s), str(a.Scopes[s]))
	}
	b.WriteString(")\n\n")
	writeList := func(name, doc string, vals []ir.EnumValue) {
		b.WriteString("/** " + doc + " */\n")
		fmt.Fprintf(&b, "public val %s: List<String> = listOf(\n", name)
		for _, v := range vals {
			fmt.Fprintf(&b, "    %s,\n", str(fmt.Sprint(v.Value)))
		}
		b.WriteString(")\n")
	}
	writeList("ERROR_CODES", "Every API error code the contract enumerates.", g.doc.ErrorCodes)
	b.WriteString("\n")
	writeList("ERROR_FAMILIES", "Every API error family the contract enumerates.", g.doc.ErrorFamilies)
	return b.String()
}
