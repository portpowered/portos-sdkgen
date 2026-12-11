// Package build turns the published contract (openapi.json + capabilities.json) into the IR.
//
// See naming.go for the naming rules (BuildNaming), excluded.go for the operations left out
// of the SDKs, and validate.go for the checks every output passes before it is written.
package build

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

// Input names the contract files.
type Input struct {
	OpenAPIPath      string // generated/openapi/openapi.json
	CapabilitiesPath string // generated/capabilities/capabilities.json
	// OpenAPI and Capabilities, when set, are the contract files' bytes; the paths are then not read.
	OpenAPI         []byte
	Capabilities    []byte
	ContractPackage string // "@portpowered/reference-data"
	ContractVersion string // e.g. "0.5.27"
	// Warn, if set, receives non-fatal findings (e.g. an OpenAPI capability component that
	// does not match capabilities.json and was therefore not reused).
	Warn func(msg string)
}

type builder struct {
	spec     obj
	schemas  obj // components.schemas
	oas      *doc
	compName map[string]string // component key -> type name
	built    map[string]bool   // component key -> built
	memo     map[string]string // canonical source -> type name
	names    *names
	types    map[string]*ir.Type
	errs     []string
	warnFn   func(string)
}

func (b *builder) warn(format string, args ...any) {
	if b.warnFn != nil {
		b.warnFn(fmt.Sprintf(format, args...))
	}
}

func (b *builder) fail(format string, args ...any) {
	b.errs = append(b.errs, fmt.Sprintf(format, args...))
}

// Build reads the contract and returns the IR document.
func Build(in Input) (*ir.Document, error) {
	oasBytes, capBytes := in.OpenAPI, in.Capabilities
	var err error
	if oasBytes == nil {
		if oasBytes, err = os.ReadFile(in.OpenAPIPath); err != nil {
			return nil, err
		}
	}
	if capBytes == nil {
		if capBytes, err = os.ReadFile(in.CapabilitiesPath); err != nil {
			return nil, err
		}
	}
	return buildBytes(oasBytes, capBytes, in.ContractPackage, in.ContractVersion, in.Warn)
}

func decode(b []byte, what string) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return v, nil
}

// BuildBytes builds the IR from the raw contract files.
func BuildBytes(oasBytes, capBytes []byte, pkg, version string) (*ir.Document, error) {
	return buildBytes(oasBytes, capBytes, pkg, version, nil)
}

func buildBytes(oasBytes, capBytes []byte, pkg, version string, warn func(string)) (*ir.Document, error) {
	specAny, err := decode(oasBytes, "openapi.json")
	if err != nil {
		return nil, err
	}
	capsAny, err := decode(capBytes, "capabilities.json")
	if err != nil {
		return nil, err
	}
	spec := asObj(specAny)
	if spec == nil {
		return nil, errors.New("openapi.json: not an object")
	}
	b := &builder{
		warnFn:   warn,
		spec:     spec,
		schemas:  asObj(asObj(spec["components"])["schemas"]),
		compName: map[string]string{},
		built:    map[string]bool{},
		memo:     map[string]string{},
		names:    newNames(),
		types:    map[string]*ir.Type{},
	}
	b.oas = &doc{root: spec, openapi: true}

	// 1. Reserve every component name first, so inline names never take them. Plain
	// identifier keys go first; keys that need a derived name (see componentNames) come
	// second, so a derived name never takes a spec name.
	derived := map[string][]string{}
	for _, k := range sortedKeys(b.schemas) {
		if cands := componentCandidates(k, asObj(b.schemas[k]), b.schemas); cands != nil {
			derived[k] = cands
			continue
		}
		src := loc{d: b.oas, ptr: []string{"components", "schemas", k}}.source()
		b.compName[k] = b.names.claim(upperFirst(k), src)
	}
	for _, k := range sortedKeys(b.schemas) {
		if cands, ok := derived[k]; ok {
			src := loc{d: b.oas, ptr: []string{"components", "schemas", k}}.source()
			b.compName[k] = b.names.claimFirst(cands, src)
		}
	}

	// 2. Operations (decides which components only excluded operations use).
	rawOps := b.collectOperations()
	dropped := b.droppedComponents(rawOps)

	// 3. Components, in name order.
	for _, k := range sortedKeys(b.schemas) {
		if !dropped[k] {
			b.ensureComponent(k)
		}
	}

	// 4. Operations, in (group, operationId) order.
	doc := &ir.Document{
		IRVersion: ir.Version,
		Contract: ir.Contract{
			Package:    pkg,
			Version:    version,
			APIVersion: str(asObj(spec["info"]), "version"),
			SpecHash:   specHash(oasBytes, capBytes),
		},
		Servers:      []ir.Server{},
		Types:        []ir.Type{},
		Operations:   []ir.Operation{},
		Capabilities: []ir.Capability{},
	}
	for _, s := range asList(spec["servers"]) {
		so := asObj(s)
		doc.Servers = append(doc.Servers, ir.Server{URL: str(so, "url"), Description: str(so, "description")})
	}
	doc.Auth = b.auth()
	for _, ro := range rawOps {
		if ro.excluded != "" {
			continue
		}
		doc.Operations = append(doc.Operations, b.operation(ro))
	}

	// 5. Capabilities.
	caps, err := b.capabilities(asObj(capsAny))
	if err != nil {
		return nil, err
	}
	doc.Capabilities = caps

	// 6. Types, pagination, errors.
	for _, k := range sortedTypeNames(b.types) {
		doc.Types = append(doc.Types, *b.types[k])
	}
	for i := range doc.Operations {
		doc.Operations[i].Pagination = pagination(&doc.Operations[i], b.types)
	}
	doc.ErrorCodes, doc.ErrorFamilies = errorEnums(b.types)

	if len(b.errs) > 0 {
		return nil, fmt.Errorf("build failed:\n  %s", strings.Join(b.errs, "\n  "))
	}
	if err := Validate(doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func sortedTypeNames(m map[string]*ir.Type) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func specHash(oas, caps []byte) string {
	h := sha256.New()
	h.Write(oas)
	h.Write(caps)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func (b *builder) auth() ir.Auth {
	var a ir.Auth
	schemes := asObj(asObj(b.spec["components"])["securitySchemes"])
	for _, k := range sortedKeys(schemes) {
		s := asObj(schemes[k])
		if str(s, "type") != "oauth2" {
			continue
		}
		flows := asObj(s["flows"])
		for _, fk := range []string{"authorizationCode", "deviceCode", "clientCredentials", "implicit", "password"} {
			f := asObj(flows[fk])
			if f == nil {
				continue
			}
			if a.AuthorizationURL == "" {
				a.AuthorizationURL = str(f, "authorizationUrl")
			}
			if a.TokenURL == "" {
				a.TokenURL = str(f, "tokenUrl")
			}
			for sk, sv := range asObj(f["scopes"]) {
				if a.Scopes == nil {
					a.Scopes = map[string]string{}
				}
				if _, ok := a.Scopes[sk]; !ok {
					a.Scopes[sk], _ = sv.(string)
				}
			}
		}
	}
	return a
}

// errorEnums reads the Error schema's code and family enums.
func errorEnums(types map[string]*ir.Type) (codes, families []ir.EnumValue) {
	e := types["Error"]
	if e == nil {
		return nil, nil
	}
	for _, f := range e.Fields {
		if f.Type.Kind != ir.RefNamed {
			continue
		}
		t := types[f.Type.Ref]
		if t == nil || t.Kind != ir.KindEnum {
			continue
		}
		switch f.Name {
		case "code":
			codes = t.Values
		case "family":
			families = t.Values
		}
	}
	return codes, families
}

// Marshal renders the IR as portos.ir.json: two-space indented, HTML characters unescaped,
// map keys sorted (encoding/json), trailing newline. Same document in, same bytes out.
func Marshal(doc *ir.Document) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
