// Package golang emits the Go SDK's generated/ folder from the IR.
//
// Layout under opts.OutDir (import base github.com/portpowered/portos-go/generated, or
// opts.PackageName when set):
//
//	contract/                   contract version, spec hash, servers, OAuth facts, error codes
//	models/                     every IR type: structs, open enums, open unions, aliases, Opt[T]
//	api/                        one <Group>Service per Operation.Group, one method per operation,
//	                            Request/Doer (the transport seam the hand-written client implements)
//	capabilities/               Message (a typed capability message ready for sendMessage)
//	capabilities/<interface>/   per interface: Namespace/Version, message builders, attribute decoders
//
// See names.go for the naming rules.
package golang

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

// DefaultImportBase is the import path of the generated folder in the Go SDK.
const DefaultImportBase = "github.com/portpowered/portos-go/generated"

// goFile is one Go source file under construction.
type goFile struct {
	pkg     string
	pkgDoc  string
	imports map[string]bool
	bytes.Buffer
}

func newFile(pkg string) *goFile { return &goFile{pkg: pkg, imports: map[string]bool{}} }

func (f *goFile) use(path string) { f.imports[path] = true }

func (f *goFile) render() string {
	var b strings.Builder
	b.WriteString("// " + emit.Header + "\n\n")
	if f.pkgDoc != "" {
		b.WriteString(comment(f.pkgDoc, ""))
	}
	b.WriteString("package " + f.pkg + "\n\n")
	if len(f.imports) > 0 {
		paths := make([]string, 0, len(f.imports))
		for p := range f.imports {
			paths = append(paths, p)
		}
		isStd := func(p string) bool {
			first, _, _ := strings.Cut(p, "/")
			return !strings.Contains(first, ".")
		}
		sort.Slice(paths, func(i, j int) bool {
			if si, sj := isStd(paths[i]), isStd(paths[j]); si != sj {
				return si
			}
			return paths[i] < paths[j]
		})
		b.WriteString("import (\n")
		for i, p := range paths {
			if i > 0 && isStd(paths[i-1]) && !isStd(p) {
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "\t%q\n", p)
		}
		b.WriteString(")\n\n")
	}
	b.Write(f.Bytes())
	return b.String()
}

// Emit writes the generated Go code for doc into opts.OutDir.
func Emit(doc *ir.Document, opts emit.Options) error {
	if opts.OutDir == "" {
		return fmt.Errorf("golang emitter: OutDir is required")
	}
	files, err := Render(doc, opts)
	if err != nil {
		return err
	}
	if err := clean(opts.OutDir); err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p := filepath.Join(opts.OutDir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, files[n], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Render returns the generated files (slash-separated path relative to OutDir -> gofmt'd source).
func Render(doc *ir.Document, opts emit.Options) (map[string][]byte, error) {
	base := DefaultImportBase
	if opts.PackageName != "" {
		base = opts.PackageName
	}
	g := newGen(doc, base)
	files := map[string]*goFile{}
	g.emitContract(files)
	g.emitModels(files)
	g.emitAPI(files)
	g.emitCapabilities(files)
	out := make(map[string][]byte, len(files))
	for name, f := range files {
		src := f.render()
		formatted, err := format.Source([]byte(src))
		if err != nil {
			return nil, fmt.Errorf("golang emitter: %s: %w\n%s", name, err, numbered(src, err))
		}
		out[name] = formatted
	}
	return out, nil
}

// numbered returns the lines around a gofmt error, for debugging the emitter.
func numbered(src string, err error) string {
	lines := strings.Split(src, "\n")
	var line int
	if _, e := fmt.Sscanf(err.Error(), "%d:", &line); e != nil || line == 0 {
		return ""
	}
	var b strings.Builder
	for i := max(0, line-6); i < min(len(lines), line+5); i++ {
		fmt.Fprintf(&b, "%5d  %s\n", i+1, lines[i])
	}
	return b.String()
}

// clean removes the files a previous run generated (those starting with the header) and the
// directories left empty, so renamed or removed types do not linger.
func clean(dir string) error {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	var dirs []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.HasPrefix(b, []byte("// "+emit.Header)) {
			return os.Remove(p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i > 0; i-- {
		if entries, err := os.ReadDir(dirs[i]); err == nil && len(entries) == 0 {
			_ = os.Remove(dirs[i])
		}
	}
	return nil
}

func (g *gen) emitContract(files map[string]*goFile) {
	f := newFile("contract")
	f.pkgDoc = "Package contract records the Port OS contract this SDK was generated from."
	c := g.doc.Contract
	fmt.Fprintf(f, `const (
	// Package is the contract package the SDK was generated from.
	Package = %q
	// Version is the contract package version, sent in the User-Agent.
	Version = %q
	// APIVersion is the OpenAPI info.version.
	APIVersion = %q
	// SpecHash identifies the exact contract files ("sha256:<hex>").
	SpecHash = %q
	// IRVersion is the IR schema version the generator read.
	IRVersion = %d
)

`, c.Package, c.Version, c.APIVersion, c.SpecHash, g.doc.IRVersion)
	var servers []string
	for _, s := range g.doc.Servers {
		servers = append(servers, fmt.Sprintf("%q", s.URL))
	}
	def := ""
	if len(g.doc.Servers) > 0 {
		def = g.doc.Servers[0].URL
	}
	fmt.Fprintf(f, "// DefaultServerURL is the first server of the contract.\nconst DefaultServerURL = %q\n\n", def)
	fmt.Fprintf(f, "// ServerURLs lists every server of the contract.\nvar ServerURLs = []string{%s}\n\n", strings.Join(servers, ", "))
	fmt.Fprintf(f, "// OAuth endpoints from the contract's security schemes.\nconst (\n\tAuthorizationURL = %q\n\tTokenURL = %q\n)\n\n", g.doc.Auth.AuthorizationURL, g.doc.Auth.TokenURL)
	scopes := make([]string, 0, len(g.doc.Auth.Scopes))
	for s := range g.doc.Auth.Scopes {
		scopes = append(scopes, s)
	}
	sort.Strings(scopes)
	f.WriteString("// Scopes maps each OAuth scope to its description.\nvar Scopes = map[string]string{\n")
	for _, s := range scopes {
		fmt.Fprintf(f, "\t%q: %q,\n", s, g.doc.Auth.Scopes[s])
	}
	f.WriteString("}\n\n")
	writeValues := func(name, what string, vals []ir.EnumValue) {
		fmt.Fprintf(f, "// %s lists the %s the contract enumerates.\nvar %s = []string{\n", name, what, name)
		for _, v := range vals {
			fmt.Fprintf(f, "\t%q,\n", fmt.Sprint(v.Value))
		}
		f.WriteString("}\n\n")
	}
	writeValues("ErrorCodes", "API error codes", g.doc.ErrorCodes)
	writeValues("ErrorFamilies", "API error families", g.doc.ErrorFamilies)
	files["contract/contract.go"] = f
}
