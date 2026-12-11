package golang

import (
	"fmt"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

func (g *gen) emitCapabilities(files map[string]*goFile) {
	base := newFile("capabilities")
	base.pkgDoc = "Package capabilities holds the typed capability message type. Each capability interface has its\n" +
		"own package below this one (capabilities/power, capabilities/brightness, ...) with message builders\n" +
		"and attribute decoders."
	base.use("encoding/json")
	base.WriteString(capabilitiesSource)
	var list strings.Builder

	// Package names: the latest version of an interface gets the plain name, older ones a version suffix.
	latest := map[string]int{}
	for i, c := range g.doc.Capabilities {
		latest[c.Name] = i
	}
	usedPkgs := idents{}
	for i := range g.doc.Capabilities {
		c := &g.doc.Capabilities[i]
		pkg := packageName(c.Name)
		if latest[c.Name] != i {
			pkg += "v" + strings.NewReplacer(".", "_", "-", "_").Replace(c.Version)
		}
		pkg = usedPkgs.unique(pkg)
		files["capabilities/"+pkg+"/"+pkg+".go"] = g.capabilityFile(c, pkg)
		fmt.Fprintf(&list, "\t{Name: %q, Version: %q, Namespace: %q},\n", c.Name, c.Version, c.Namespace)
	}
	base.WriteString("// Interfaces lists every capability interface this SDK was generated with.\nvar Interfaces = []Interface{\n")
	base.WriteString(list.String())
	base.WriteString("}\n")
	files["capabilities/capabilities.go"] = base
}

func (g *gen) capabilityFile(c *ir.Capability, pkg string) *goFile {
	f := newFile(pkg)
	desc := strings.TrimSpace(c.Description)
	doc := fmt.Sprintf("Package %s is the %s capability interface (%s@%s, namespace %s).", pkg, c.Name, c.Name, c.Version, c.Namespace)
	if desc != "" {
		doc += "\n\n" + desc
	}
	f.pkgDoc = doc
	f.use(g.importBase + "/capabilities")
	used := idents{"Name": true, "Version": true, "Namespace": true, "Interface": true, "Configuration": true}
	fmt.Fprintf(f, `const (
	// Name is the interface name.
	Name = %q
	// Version is the interface version these builders send.
	Version = %q
	// Namespace is the header namespace of every message of this interface.
	Namespace = %q
)

// Interface identifies this interface version.
var Interface = capabilities.Interface{Name: Name, Version: Version, Namespace: Namespace}

`, c.Name, c.Version, c.Namespace)
	if c.Configuration != nil {
		f.use(g.importBase + "/models")
		fmt.Fprintf(f, "// Configuration is the interface configuration an endpoint publishes.\ntype Configuration = %s\n\n", goType(*c.Configuration, "models."))
	}

	type entry struct{ fn, constName string }
	msgs := make([]entry, len(c.Messages))
	attrs := make([]entry, len(c.Attributes))
	for i, m := range c.Messages {
		p := pascal(m.Name)
		msgs[i] = entry{fn: used.unique(p), constName: used.unique("Message" + p)}
	}
	for i, a := range c.Attributes {
		p := pascal(a.Name)
		attrs[i] = entry{fn: used.unique("Decode" + p), constName: used.unique("Attribute" + p)}
	}
	if len(c.Messages) > 0 {
		f.WriteString("// Message names.\nconst (\n")
		for i, m := range c.Messages {
			fmt.Fprintf(f, "\t%s = %q // direction: %s\n", msgs[i].constName, m.Name, m.Direction)
		}
		f.WriteString(")\n\n")
	}
	if len(c.Attributes) > 0 {
		f.WriteString("// Attribute names.\nconst (\n")
		for i, a := range c.Attributes {
			fmt.Fprintf(f, "\t%s = %q\n", attrs[i].constName, a.Name)
		}
		f.WriteString(")\n\n")
	}
	for i, m := range c.Messages {
		if m.Direction == "out" {
			continue
		}
		f.use(g.importBase + "/models")
		payload := g.bodyOf(m.Payload)
		bt := goType(payload, "models.")
		text := fmt.Sprintf("%s builds the %s message (%s@%s).", msgs[i].fn, m.Name, c.Name, c.Version)
		if d := strings.TrimSpace(m.Description); d != "" {
			text += "\n\n" + d
		}
		f.WriteString(comment(text, ""))
		if g.emptyObject(payload) {
			fmt.Fprintf(f, "func %s() capabilities.Message {\n\treturn capabilities.Message{Namespace: Namespace, Name: %s, Version: Version, Body: %s{}}\n}\n\n", msgs[i].fn, msgs[i].constName, bt)
			continue
		}
		fmt.Fprintf(f, "func %s(body %s) capabilities.Message {\n\treturn capabilities.Message{Namespace: Namespace, Name: %s, Version: Version, Body: body}\n}\n\n", msgs[i].fn, bt, msgs[i].constName)
	}
	for i, a := range c.Attributes {
		at := goType(a.Type, "models.")
		if strings.Contains(at, "models.") {
			f.use(g.importBase + "/models")
		}
		text := fmt.Sprintf("%s decodes the value of the %s attribute (an AttributeState value, raw JSON or a decoded map).", attrs[i].fn, a.Name)
		if d := strings.TrimSpace(a.Description); d != "" {
			text += "\n\n" + d
		}
		f.WriteString(comment(text, ""))
		fmt.Fprintf(f, "func %s(value any) (%s, error) {\n\treturn capabilities.Decode[%s](value)\n}\n\n", attrs[i].fn, at, at)
	}
	return f
}

// emptyObject reports whether a payload is an object with no fields and no extra keys.
func (g *gen) emptyObject(r ir.TypeRef) bool {
	r = g.resolve(r)
	if r.Kind != ir.RefNamed {
		return false
	}
	t := g.types[r.Ref]
	return t != nil && t.Kind == ir.KindObject && len(t.Fields) == 0 && t.AdditionalProperties == nil
}

const capabilitiesSource = `// Interface identifies one capability interface version.
type Interface struct {
	Name      string
	Version   string
	Namespace string
}

// Message is a capability message ready to send with sendMessage: the header namespace, name and
// version select the message, and Body is its typed payload.
type Message struct {
	Namespace string
	Name      string
	Version   string
	Body      any
}

// Header is the JSON message header.
type Header struct {
	Namespace string ` + "`json:\"namespace\"`" + `
	Name      string ` + "`json:\"name\"`" + `
	Version   string ` + "`json:\"version\"`" + `
}

type envelope struct {
	Header Header ` + "`json:\"header\"`" + `
	Body   any    ` + "`json:\"body\"`" + `
}

// MarshalJSON encodes the message as {"header": {...}, "body": {...}}.
func (m Message) MarshalJSON() ([]byte, error) {
	body := m.Body
	if body == nil {
		body = struct{}{}
	}
	return json.Marshal(envelope{Header: Header{Namespace: m.Namespace, Name: m.Name, Version: m.Version}, Body: body})
}

// String returns "namespace/name@version" without the body.
func (m Message) String() string { return m.Namespace + "/" + m.Name + "@" + m.Version }

// Decode converts an attribute or message value into T. The value may be raw JSON
// (json.RawMessage or []byte) or an already decoded value such as map[string]any.
func Decode[T any](value any) (T, error) {
	var out T
	var raw []byte
	switch v := value.(type) {
	case json.RawMessage:
		raw = v
	case []byte:
		raw = v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return out, err
		}
		raw = b
	}
	err := json.Unmarshal(raw, &out)
	return out, err
}

`

// bodyOf returns the body type of a payload. Payloads are body types; should one be a full
// envelope ({header, body}), the builders still take only the body.
func (g *gen) bodyOf(r ir.TypeRef) ir.TypeRef {
	res := g.resolve(r)
	if res.Kind != ir.RefNamed {
		return r
	}
	t := g.types[res.Ref]
	if t == nil || t.Kind != ir.KindObject {
		return r
	}
	var header bool
	var body *ir.TypeRef
	for i := range t.Fields {
		switch t.Fields[i].Name {
		case "header":
			header = true
		case "body":
			body = &t.Fields[i].Type
		}
	}
	if header && body != nil {
		return *body
	}
	return r
}
