package rust

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

func (g *gen) modFile() string {
	var w writer
	c := g.doc.Contract
	w.raw(header)
	w.line(0, "//! Code generated from the Port OS contract `%s@%s`.", c.Package, c.Version)
	w.line(0, "//!")
	w.line(0, "//! Regenerate with `portos-sdkgen emit --lang rust`; never edit by hand.")
	w.line(0, "#![allow(")
	for _, l := range []string{"clippy::all", "clippy::pedantic", "clippy::cognitive_complexity",
		"clippy::too_many_lines", "deprecated", "rustdoc::all"} {
		w.line(1, "%s,", l)
	}
	w.line(0, ")]")
	w.line(0, "")
	for _, m := range []string{"capabilities", "errors", "models", "operations", "params"} {
		w.line(0, "pub mod %s;", m)
	}
	w.line(0, "")
	w.line(0, "/// The contract package this code was generated from.")
	w.line(0, "pub const CONTRACT_PACKAGE: &str = %s;", rustString(c.Package))
	w.line(0, "/// The contract package version, sent in the User-Agent.")
	w.line(0, "pub const CONTRACT_VERSION: &str = %s;", rustString(c.Version))
	w.line(0, "/// The OpenAPI `info.version` of the contract.")
	w.line(0, "pub const API_VERSION: &str = %s;", rustString(c.APIVersion))
	w.line(0, "/// The hash of the contract files the IR was built from.")
	w.line(0, "pub const SPEC_HASH: &str = %s;", rustString(c.SpecHash))
	base := ""
	if len(g.doc.Servers) > 0 {
		base = g.doc.Servers[0].URL
	}
	w.line(0, "/// The first server in the contract: the production API.")
	w.line(0, "pub const DEFAULT_BASE_URL: &str = %s;", rustString(base))
	w.line(0, "/// The OAuth authorization endpoint.")
	w.line(0, "pub const AUTHORIZATION_URL: &str = %s;", rustString(g.doc.Auth.AuthorizationURL))
	w.line(0, "/// The OAuth token endpoint (refresh-token grant).")
	w.line(0, "pub const TOKEN_URL: &str = %s;", rustString(g.doc.Auth.TokenURL))
	var scopes []string
	for s := range g.doc.Auth.Scopes {
		scopes = append(scopes, s)
	}
	sort.Strings(scopes)
	w.line(0, "/// OAuth scopes and what each grants.")
	w.line(0, "pub const SCOPES: &[(&str, &str)] = &[")
	for _, s := range scopes {
		w.line(1, "(%s, %s),", rustString(s), rustString(g.doc.Auth.Scopes[s]))
	}
	w.line(0, "];")
	return w.String()
}

func (g *gen) errorsFile() string {
	var w writer
	w.raw(header)
	w.line(0, "//! Error codes and families of the `Error` schema, for matching [`crate::ApiError`].")
	w.line(0, "//!")
	w.line(0, "//! Both lists are open: Port OS may add values, so keep a fallback arm.")
	section := func(mod, doc string, vals []ir.EnumValue) {
		w.line(0, "")
		w.line(0, "/// %s", doc)
		w.line(0, "pub mod %s {", mod)
		u := newUniquer("_")
		for i, v := range vals {
			if i > 0 {
				w.line(0, "")
			}
			s := fmt.Sprint(v.Value)
			w.docs(1, "///", v.Description)
			if v.Description == "" {
				w.line(1, "/// `%s`", s)
			}
			if v.Deprecated {
				w.line(1, "#[deprecated]")
			}
			w.line(1, "pub const %s: &str = %s;", u.name(screaming(s)), rustString(s))
		}
		w.line(0, "}")
	}
	section("codes", "Values of [`crate::ApiError::code`].", g.doc.ErrorCodes)
	section("families", "Values of [`crate::ApiError::family`].", g.doc.ErrorFamilies)
	return w.String()
}

// capModules names one module per capability; a name with several versions gets
// _v<major>_<minor> on every version.
func (g *gen) capModules() []string {
	count := map[string]int{}
	for _, c := range g.doc.Capabilities {
		count[c.Name]++
	}
	u := newUniquer("_", "attributes")
	out := make([]string, len(g.doc.Capabilities))
	for i, c := range g.doc.Capabilities {
		n := snake(c.Name)
		if count[c.Name] > 1 {
			n += "_v" + snake(c.Version)
		}
		out[i] = ident(u.name(n))
	}
	return out
}

func (g *gen) capabilityFiles() map[string]string {
	files := map[string]string{}
	mods := g.capModules()
	var w writer
	w.raw(header)
	w.line(0, "//! Capability interfaces: typed message builders and attribute descriptors.")
	w.line(0, "//!")
	w.line(0, "//! `power::turn_off()` builds the `turn-off` message of `power@1.0`; send it with [`crate::Client::control`].")
	w.line(0, "")
	for i, c := range g.doc.Capabilities {
		w.docs(0, "///", fmt.Sprintf("`%s@%s`", c.Name, c.Version))
		w.line(0, "pub mod %s;", mods[i])
		files["capabilities/"+strings.TrimPrefix(mods[i], "r#")+".rs"] = g.capabilityFile(&c)
	}
	w.line(0, "")
	w.line(0, "/// Every interface in the contract: (name, version, namespace).")
	w.line(0, "pub const ALL: &[(&str, &str, &str)] = &[")
	for _, c := range g.doc.Capabilities {
		w.line(1, "(%s, %s, %s),", rustString(c.Name), rustString(c.Version), rustString(c.Namespace))
	}
	w.line(0, "];")
	files["capabilities/mod.rs"] = w.String()
	return files
}

func (g *gen) capabilityFile(c *ir.Capability) string {
	var w writer
	w.raw(header)
	w.docs(0, "//!", fmt.Sprintf("`%s@%s`: %s", c.Name, c.Version, c.Description))
	w.line(0, "//!")
	w.line(0, "//! Namespace `%s`.", c.Namespace)
	w.line(0, "")
	w.line(0, "#[allow(unused_imports)]")
	w.line(0, "use crate::generated::models as m;")
	w.line(0, "")
	w.line(0, "/// The interface name.")
	w.line(0, "pub const NAME: &str = %s;", rustString(c.Name))
	w.line(0, "/// The interface version.")
	w.line(0, "pub const VERSION: &str = %s;", rustString(c.Version))
	w.line(0, "/// The message header namespace.")
	w.line(0, "pub const NAMESPACE: &str = %s;", rustString(c.Namespace))
	if c.Configuration != nil {
		w.line(0, "")
		w.line(0, "/// The interface's configuration type.")
		w.line(0, "pub type Configuration = %s;", g.rtype(*c.Configuration, "m::"))
	}
	fns := newUniquer("_", "attributes")
	types := newUniquer("", "Configuration")
	for _, msg := range c.Messages {
		w.line(0, "")
		g.capMessage(&w, msg, fns, types)
	}
	if len(c.Attributes) > 0 {
		w.line(0, "")
		w.line(0, "/// Attribute descriptors: decode an attribute value with [`crate::Attribute::decode`].")
		w.line(0, "pub mod attributes {")
		w.line(1, "#[allow(unused_imports)]")
		w.line(1, "use crate::generated::models as m;")
		consts := newUniquer("_")
		for _, a := range c.Attributes {
			w.line(0, "")
			w.docs(1, "///", a.Description)
			if a.Description != "" {
				w.line(1, "///")
			}
			w.line(1, "/// Attribute `%s`.", a.Name)
			w.line(1, "pub const %s: crate::Attribute<%s> = crate::Attribute::new(super::NAMESPACE, %s);",
				consts.name(screaming(a.Name)), g.rtype(a.Type, "m::"), rustString(a.Name))
		}
		w.line(0, "}")
	}
	return w.String()
}

// capMessage writes a payload type alias for every message and a builder for messages
// sent to endpoints (direction "in" or "both"). Builder arguments are the payload's
// required fields in order; a non-object payload is taken whole.
func (g *gen) capMessage(w *writer, msg ir.CapabilityMessage, fns, types *uniquer) {
	payload := g.rtype(msg.Payload, "m::")
	alias := types.name(pascal(msg.Name))
	w.docs(0, "///", msg.Description)
	if msg.Description != "" {
		w.line(0, "///")
	}
	w.line(0, "/// Payload of message `%s` (direction `%s`).", msg.Name, msg.Direction)
	w.line(0, "pub type %s = %s;", alias, payload)
	if msg.Direction != "in" && msg.Direction != "both" {
		return
	}
	fn := fns.name(ident(snake(msg.Name)))
	var args, inits []string
	ctor := payload + "::default()"
	t := g.types[msg.Payload.Ref]
	if msg.Payload.Kind == ir.RefNamed && t.Kind == ir.KindObject && !msg.Payload.Nullable {
		for _, fi := range g.fields(t, "m::") {
			if !fi.f.Required {
				continue
			}
			ty := fi.ty
			val := fi.ident
			if fi.boxed && fi.depth == 0 {
				ty = strings.TrimSuffix(strings.TrimPrefix(ty, "Box<"), ">")
				val = fi.ident + ": Box::new(" + fi.ident + ")"
			}
			args = append(args, fi.ident+": "+ty)
			inits = append(inits, val)
		}
		if len(inits) > 0 {
			ctor = payload + " { " + strings.Join(inits, ", ") + ", ..Default::default() }"
		}
	} else {
		args = []string{"payload: " + payload}
		ctor = "payload"
	}
	w.line(0, "")
	w.docs(0, "///", msg.Description)
	if msg.Description != "" {
		w.line(0, "///")
	}
	w.line(0, "/// Builds message `%s`.", msg.Name)
	w.line(0, "#[must_use]")
	w.line(0, "pub fn %s(%s) -> crate::CapabilityMessage<%s> {", fn, strings.Join(args, ", "), payload)
	w.line(1, "crate::CapabilityMessage::new(NAMESPACE, %s, VERSION, %s)", rustString(msg.Name), ctor)
	w.line(0, "}")
}
