// Package python emits the Python SDK's generated package (portos._generated) from the IR.
//
// Output layout under opts.OutDir (normally portos-python/src/portos/_generated):
//
//	__init__.py               contract constants (CONTRACT_VERSION, SPEC_HASH, servers, OAuth URLs)
//	errors.py                 ErrorCodes / ErrorFamilies constants
//	models.py                 one pydantic v2 model or type alias per IR type
//	operations.py             one Operation spec per operationId, sync and async group classes
//	capabilities/__init__.py  capability registry
//	capabilities/<name>.py    message builders and attribute decoders per capability interface
//
// Naming rules (stable, documented in the SDK README):
//   - types keep their IR name; a Python keyword gets a trailing "_".
//   - fields, parameters, groups and methods are snake_case of the wire name / operationId
//     ("enumerateEndpoints" -> enumerate_endpoints, "Endpoint Groups" -> endpoint_groups).
//   - an open enum X is `Union[Literal[...], str]`, with its known values as constants on XValues.
//   - generated code imports the hand-written runtime from the root package (opts.PackageName,
//     default "portos"): portos._base, portos._operation, portos._capability.
package python

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

const headerLine = "# " + emit.Header + "\n"

// Emit writes the generated Python package for doc into opts.OutDir.
func Emit(doc *ir.Document, opts emit.Options) error {
	if opts.OutDir == "" {
		return fmt.Errorf("python emitter: OutDir is required")
	}
	files, err := Render(doc, opts.PackageName)
	if err != nil {
		return err
	}
	return writeFiles(opts.OutDir, files)
}

// Render returns the generated files (path relative to OutDir, slash separated) without writing them.
func Render(doc *ir.Document, pkg string) (map[string][]byte, error) {
	if pkg == "" {
		pkg = "portos"
	}
	g, err := newGen(doc, pkg)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{
		"__init__.py":   g.initModule(),
		"errors.py":     g.errorsModule(),
		"operations.py": g.operationsModule(),
	}
	files["models.py"], files["models.pyi"] = g.modelsModules()
	capFiles := g.capabilityModules()
	for name, b := range capFiles {
		files["capabilities/"+name] = b
	}
	return files, nil
}

// writeFiles writes files under dir and removes generated .py/.pyi files that are no longer produced.
// Only files starting with the generated header are ever deleted.
func writeFiles(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	keep := map[string]bool{}
	for rel := range files {
		keep[filepath.Clean(filepath.Join(dir, filepath.FromSlash(rel)))] = true
	}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !(strings.HasSuffix(path, ".py") || strings.HasSuffix(path, ".pyi")) || keep[filepath.Clean(path)] {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.HasPrefix(b, []byte(headerLine)) {
			return os.Remove(path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for rel := range files {
		names = append(names, rel)
	}
	sort.Strings(names)
	for _, rel := range names {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, files[rel]) {
			continue
		}
		if err := os.WriteFile(p, files[rel], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// gen holds the naming decisions shared by every module.
type gen struct {
	doc      *ir.Document
	pkg      string
	types    map[string]*ir.Type // IR name -> type
	pyName   map[string]string   // IR name -> Python name
	valuesOf map[string]string   // enum IR name -> constants class name
	fields   map[string][]string // object IR name -> Python attribute name per field
}

func newGen(doc *ir.Document, pkg string) (*gen, error) {
	g := &gen{
		doc:      doc,
		pkg:      pkg,
		types:    map[string]*ir.Type{},
		pyName:   map[string]string{},
		valuesOf: map[string]string{},
		fields:   map[string][]string{},
	}
	taken := uniquer{}
	for i := range doc.Types {
		t := &doc.Types[i]
		if _, dup := g.types[t.Name]; dup {
			return nil, fmt.Errorf("python emitter: duplicate type name %q", t.Name)
		}
		g.types[t.Name] = t
		g.pyName[t.Name] = taken.take(safeIdent(typeIdent(t.Name), nil))
	}
	for i := range doc.Types {
		t := &doc.Types[i]
		if t.Kind == ir.KindEnum {
			g.valuesOf[t.Name] = taken.take(g.pyName[t.Name] + "Values")
		}
		if t.Kind == ir.KindObject {
			u := uniquer{}
			names := make([]string, len(t.Fields))
			for j, f := range t.Fields {
				names[j] = u.take(safeIdent(strings.TrimLeft(snake(f.Name), "_"), fieldReserved))
			}
			g.fields[t.Name] = names
		}
	}
	return g, nil
}

// typeExpr renders a type reference. prefix qualifies named types ("" or "_m.");
// quote wraps named types in string quotes (for eagerly evaluated alias definitions).
func (g *gen) typeExpr(r ir.TypeRef, prefix string, quote bool) string {
	var s string
	switch r.Kind {
	case ir.RefPrimitive:
		switch r.Primitive {
		case "string":
			s = "str"
		case "integer":
			s = "int"
		case "number":
			s = "float"
		case "boolean":
			s = "bool"
		case "binary":
			s = "bytes"
		default:
			s = "_t.Any"
		}
	case ir.RefNamed:
		name, ok := g.pyName[r.Ref]
		if !ok {
			s = "_t.Any"
			break
		}
		s = prefix + name
		if quote {
			s = pyStr(s)
		}
	case ir.RefArray:
		inner := "_t.Any"
		if r.Items != nil {
			inner = g.typeExpr(*r.Items, prefix, quote)
		}
		s = "_t.List[" + inner + "]"
	case ir.RefMap:
		inner := "_t.Any"
		if r.Values != nil {
			inner = g.typeExpr(*r.Values, prefix, quote)
		}
		s = "_t.Dict[str, " + inner + "]"
	default:
		s = "_t.Any"
	}
	if r.Nullable && s != "_t.Any" {
		s = "_t.Optional[" + s + "]"
	}
	return s
}

// resolve follows aliases from a reference to the type that is not an alias.
func (g *gen) resolve(r ir.TypeRef) ir.TypeRef {
	for i := 0; i < 32 && r.Kind == ir.RefNamed; i++ {
		t := g.types[r.Ref]
		if t == nil || t.Kind != ir.KindAlias || t.Target == nil {
			return r
		}
		r = *t.Target
	}
	return r
}

// fieldPath resolves a dotted wire path ("paginationContext.nextToken") through object types.
func (g *gen) fieldPath(r ir.TypeRef, path string) (ir.TypeRef, bool) {
	for _, part := range strings.Split(path, ".") {
		r = g.resolve(r)
		if r.Kind != ir.RefNamed {
			return r, false
		}
		t := g.types[r.Ref]
		if t == nil || t.Kind != ir.KindObject {
			return r, false
		}
		found := false
		for _, f := range t.Fields {
			if f.Name == part {
				r, found = f.Type, true
				break
			}
		}
		if !found {
			return r, false
		}
	}
	return r, true
}

func (g *gen) header(doc string) string {
	var b strings.Builder
	b.WriteString(headerLine)
	b.WriteString(docstring("", doc))
	b.WriteString("\nfrom __future__ import annotations\n")
	return b.String()
}

func (g *gen) initModule() []byte {
	d := g.doc
	var b strings.Builder
	b.WriteString(g.header(fmt.Sprintf("Contract constants for the generated Port OS client (%s %s).", d.Contract.Package, d.Contract.Version)))
	b.WriteString("\nimport typing as _t\n\n")
	fmt.Fprintf(&b, "IR_VERSION: _t.Final = %d\n", d.IRVersion)
	fmt.Fprintf(&b, "CONTRACT_PACKAGE: _t.Final = %s\n", pyStr(d.Contract.Package))
	fmt.Fprintf(&b, "CONTRACT_VERSION: _t.Final = %s\n", pyStr(d.Contract.Version))
	fmt.Fprintf(&b, "API_VERSION: _t.Final = %s\n", pyStr(d.Contract.APIVersion))
	fmt.Fprintf(&b, "SPEC_HASH: _t.Final = %s\n", pyStr(d.Contract.SpecHash))
	defaultURL := ""
	if len(d.Servers) > 0 {
		defaultURL = d.Servers[0].URL
	}
	fmt.Fprintf(&b, "DEFAULT_BASE_URL: _t.Final = %s\n", pyStr(defaultURL))
	b.WriteString("SERVERS: _t.Final = (\n")
	for _, s := range d.Servers {
		fmt.Fprintf(&b, "    (%s, %s),\n", pyStr(s.URL), pyStr(s.Description))
	}
	b.WriteString(")\n")
	fmt.Fprintf(&b, "AUTHORIZATION_URL: _t.Final = %s\n", pyStr(d.Auth.AuthorizationURL))
	fmt.Fprintf(&b, "TOKEN_URL: _t.Final = %s\n", pyStr(d.Auth.TokenURL))
	scopes := make([]string, 0, len(d.Auth.Scopes))
	for k := range d.Auth.Scopes {
		scopes = append(scopes, k)
	}
	sort.Strings(scopes)
	b.WriteString("SCOPES: _t.Final[_t.Mapping[str, str]] = {\n")
	for _, k := range scopes {
		fmt.Fprintf(&b, "    %s: %s,\n", pyStr(k), pyStr(d.Auth.Scopes[k]))
	}
	b.WriteString("}\n")
	return []byte(b.String())
}

func (g *gen) errorsModule() []byte {
	var b strings.Builder
	b.WriteString(g.header("API error codes and families. Both sets are open: the API may return values not listed here."))
	b.WriteString("\nimport typing as _t\n\n__all__ = [\"ErrorCodes\", \"ErrorFamilies\", \"KNOWN_ERROR_CODES\", \"KNOWN_ERROR_FAMILIES\"]\n")
	writeConsts := func(class, doc, set string, vals []ir.EnumValue) {
		fmt.Fprintf(&b, "\n\nclass %s:\n", class)
		b.WriteString(docstring("    ", doc))
		u := uniquer{}
		var literals []string
		for _, v := range vals {
			s, ok := v.Value.(string)
			if !ok {
				continue
			}
			name := u.take(safeIdent(upperSnake(s), nil))
			fmt.Fprintf(&b, "\n    %s: _t.Final = %s\n", name, pyStr(s))
			if v.Description != "" {
				b.WriteString(docstring("    ", v.Description))
			}
			literals = append(literals, pyStr(s))
		}
		fmt.Fprintf(&b, "\n\n%s: _t.Final[_t.FrozenSet[str]] = frozenset({", set)
		if len(literals) > 0 {
			b.WriteString("\n")
			for _, l := range literals {
				fmt.Fprintf(&b, "    %s,\n", l)
			}
		}
		b.WriteString("})\n")
	}
	writeConsts("ErrorCodes", "Known values of ApiError.code.", "KNOWN_ERROR_CODES", g.doc.ErrorCodes)
	writeConsts("ErrorFamilies", "Known values of ApiError.family.", "KNOWN_ERROR_FAMILIES", g.doc.ErrorFamilies)
	return []byte(b.String())
}
