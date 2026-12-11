package rust

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// opParam is one path, query or header parameter as Rust sees it.
type opParam struct {
	p     ir.Param
	in    string // "path", "query" or "header"
	ident string
}

func opParams(op *ir.Operation) []opParam {
	u := newUniquer("_")
	var out []opParam
	add := func(in string, ps []ir.Param) {
		for _, p := range ps {
			out = append(out, opParam{p: p, in: in, ident: ident(u.name(snake(p.Name)))})
		}
	}
	add("path", op.PathParams)
	add("query", op.QueryParams)
	add("header", op.HeaderParams)
	return out
}

// isIdempotencyKey reports the Idempotency-Key header, which the runtime fills when the caller leaves it empty.
func isIdempotencyKey(p opParam) bool {
	return p.in == "header" && strings.EqualFold(p.p.Name, "Idempotency-Key")
}

// hasETagRead reports single-resource reads (GET with path parameters and a body), which also
// get a `<method>_with_etag` that returns the response ETag and maps 304 Not Modified to None.
func hasETagRead(op *ir.Operation) bool {
	return op.HTTPMethod == "GET" && len(op.PathParams) > 0 && op.Success != nil
}

func paramsName(op *ir.Operation) string { return pascal(op.OperationID) + "Params" }

func groupType(group string) string { return pascal(group) }

func groupAccessor(group string) string { return ident(snake(group)) }

func methodName(op *ir.Operation) string { return ident(snake(op.OperationID)) }

func (g *gen) paramsFile() string {
	var w writer
	w.raw(header)
	w.line(0, "//! Path, query and header parameters, one struct per operation that takes any.")
	w.line(0, "")
	w.line(0, "#[allow(unused_imports)]")
	w.line(0, "use super::models as m;")
	for i := range g.doc.Operations {
		op := &g.doc.Operations[i]
		ps := opParams(op)
		if len(ps) == 0 {
			continue
		}
		w.line(0, "")
		w.line(0, "/// Parameters of `%s` (`%s %s`).", op.OperationID, op.HTTPMethod, op.Path)
		w.line(0, "#[derive(Clone, Debug, Default, PartialEq)]")
		w.line(0, "pub struct %s {", paramsName(op))
		for _, p := range ps {
			w.docs(1, "///", p.p.Description)
			if p.p.Description != "" {
				w.line(1, "///")
			}
			w.line(1, "/// %s parameter `%s`.", strings.ToUpper(p.in[:1])+p.in[1:], p.p.Name)
			if isIdempotencyKey(p) {
				w.line(1, "/// Left `None`, the client sends a random UUID and reuses it across retries.")
			}
			if p.p.Deprecated {
				w.line(1, "#[deprecated]")
			}
			ty := g.paramType(p.p)
			if isIdempotencyKey(p) {
				ty = "Option<String>"
			}
			w.line(1, "pub %s: %s,", p.ident, ty)
		}
		w.line(0, "}")
	}
	return w.String()
}

func (g *gen) paramType(p ir.Param) string {
	t := g.rtype(p.Type, "m::")
	if p.Required && !p.Type.Nullable {
		return t
	}
	if p.Type.Nullable {
		return t // already Option<..>
	}
	return "Option<" + t + ">"
}

var pathVar = regexp.MustCompile(`\{([^}]+)\}`)

func (g *gen) operationsFile() string {
	var w writer
	w.raw(header)
	w.line(0, "//! One struct per operation group, one async method per operation.")
	w.line(0, "//!")
	w.line(0, "//! Method names are the snake_case operationId (`enumerateEndpoints` -> `enumerate_endpoints`).")
	w.line(0, "//! Paginated operations also get `<method>_pages`, which follows the continuation token.")
	w.line(0, "")
	w.line(0, "#[allow(unused_imports)]")
	w.line(0, "use super::models as m;")
	w.line(0, "#[allow(unused_imports)]")
	w.line(0, "use super::params as p;")
	var groups []string
	byGroup := map[string][]*ir.Operation{}
	for i := range g.doc.Operations {
		op := &g.doc.Operations[i]
		if _, ok := byGroup[op.Group]; !ok {
			groups = append(groups, op.Group)
		}
		byGroup[op.Group] = append(byGroup[op.Group], op)
	}
	for _, grp := range groups {
		g.group(&w, grp, byGroup[grp])
	}
	g.pageImpls(&w)
	return w.String()
}

func (g *gen) group(w *writer, grp string, ops []*ir.Operation) {
	name := groupType(grp)
	tag := ops[0].Tag
	w.line(0, "")
	w.line(0, "/// Operations tagged `%s`.", tag)
	w.line(0, "#[derive(Clone, Copy, Debug)]")
	w.line(0, "pub struct %s<'a> {", name)
	w.line(1, "client: &'a crate::Client,")
	w.line(0, "}")
	w.line(0, "")
	w.line(0, "impl crate::Client {")
	w.line(1, "/// Operations tagged `%s`.", tag)
	w.line(1, "#[must_use]")
	w.line(1, "pub fn %s(&self) -> %s<'_> {", groupAccessor(grp), name)
	w.line(2, "%s { client: self }", name)
	w.line(1, "}")
	w.line(0, "}")
	w.line(0, "")
	w.line(0, "impl<'a> %s<'a> {", name)
	u := newUniquer("_")
	for i, op := range ops {
		if i > 0 {
			w.line(0, "")
		}
		method := u.name(methodName(op))
		g.method(w, op, method, false)
		if hasETagRead(op) {
			w.line(0, "")
			g.method(w, op, u.name(method+"_with_etag"), true)
		}
		if pg := g.pagination(op); pg != nil {
			w.line(0, "")
			g.pagesMethod(w, op, method, pg)
		}
	}
	w.line(0, "}")
}

func (g *gen) successType(op *ir.Operation) string {
	if op.Success == nil {
		return "()"
	}
	return g.rtype(*op.Success, "m::")
}

func (g *gen) bodyArg(op *ir.Operation) string {
	if op.RequestBody == nil {
		return ""
	}
	t := g.rtype(op.RequestBody.Type, "m::")
	if op.RequestBody.Required {
		return "body: &" + t
	}
	return "body: Option<&" + t + ">"
}

func (g *gen) methodDocs(w *writer, op *ir.Operation) {
	if op.Summary != "" {
		w.docs(1, "///", op.Summary)
		w.line(1, "///")
	}
	if op.Description != "" {
		w.docs(1, "///", op.Description)
		w.line(1, "///")
	}
	w.line(1, "/// `%s %s` (operationId `%s`).", op.HTTPMethod, op.Path, op.OperationID)
	if len(op.Scopes) > 0 {
		w.line(1, "/// Scopes: `%s`.", strings.Join(op.Scopes, "`, `"))
	}
	w.line(1, "///")
	w.line(1, "/// # Errors")
	w.line(1, "///")
	w.line(1, "/// [`crate::Error::Api`] when Port OS refuses the request; transport, auth or decode errors otherwise.")
	if op.Deprecated {
		w.line(1, "#[deprecated]")
	}
}

func (g *gen) method(w *writer, op *ir.Operation, method string, etag bool) {
	if etag {
		w.line(1, "/// [`Self::%s`] with the response `ETag`, for `If-Match` and `If-None-Match`.", strings.TrimSuffix(method, "_with_etag"))
		w.line(1, "/// `None` when the server answers 304 Not Modified.")
		w.line(1, "///")
		w.line(1, "/// # Errors")
		w.line(1, "///")
		w.line(1, "/// [`crate::Error::Api`] for any other non-2xx status, and transport, auth or decode errors.")
	} else {
		g.methodDocs(w, op)
	}
	args := []string{"&self"}
	ps := opParams(op)
	if len(ps) > 0 {
		args = append(args, "params: &p::"+paramsName(op))
	}
	if b := g.bodyArg(op); b != "" {
		args = append(args, b)
	}
	result := g.successType(op)
	if etag {
		result = "Option<crate::Tagged<" + result + ">>"
	}
	w.line(1, "pub async fn %s(%s) -> Result<%s, crate::Error> {", method, strings.Join(args, ", "), result)
	g.requestBuild(w, op, ps)
	switch {
	case etag:
		w.line(2, "self.client.send_tagged(request).await")
	case op.Success == nil:
		w.line(2, "self.client.send_unit(request).await")
	default:
		w.line(2, "self.client.send(request).await")
	}
	w.line(1, "}")
}

func (g *gen) requestBuild(w *writer, op *ir.Operation, ps []opParam) {
	var rest writer
	g.requestSetup(&rest, op, ps)
	mut := ""
	if rest.String() != "" {
		mut = "mut "
	}
	byName := map[string]opParam{}
	for _, p := range ps {
		if p.in == "path" {
			byName[p.p.Name] = p
		}
	}
	var fmtArgs []string
	tmpl := pathVar.ReplaceAllStringFunc(op.Path, func(m string) string {
		name := m[1 : len(m)-1]
		p, ok := byName[name]
		if !ok {
			return "{{" + name + "}}"
		}
		fmtArgs = append(fmtArgs, fmt.Sprintf("crate::runtime::path_segment(&params.%s)", p.ident))
		return "{}"
	})
	if len(fmtArgs) == 0 {
		w.line(2, "let %srequest = crate::runtime::Request::new(%s, %s);", mut, rustString(op.HTTPMethod), rustString(op.Path))
	} else {
		w.line(2, "let path = format!(%s, %s);", rustString(tmpl), strings.Join(fmtArgs, ", "))
		w.line(2, "let %srequest = crate::runtime::Request::new(%s, path);", mut, rustString(op.HTTPMethod))
	}
	w.raw(rest.String())
}

func (g *gen) requestSetup(w *writer, op *ir.Operation, ps []opParam) {
	for _, p := range ps {
		switch p.in {
		case "query":
			fn := "query"
			if r := g.resolve(p.p.Type); r.Kind == ir.RefArray && !p.p.Explode {
				fn = "query_joined"
			}
			w.line(2, "request.%s(%s, &params.%s);", fn, rustString(p.p.Name), p.ident)
		case "header":
			if isIdempotencyKey(p) {
				w.line(2, "request.idempotency_key(params.%s.as_deref())?;", p.ident)
				continue
			}
			w.line(2, "request.header(%s, &params.%s);", rustString(p.p.Name), p.ident)
		}
	}
	if op.RequestBody != nil {
		fn := "json"
		if op.RequestBody.ContentType == "application/x-www-form-urlencoded" {
			fn = "form"
		}
		if op.RequestBody.Required {
			w.line(2, "request.%s(body)?;", fn)
		} else {
			w.line(2, "if let Some(body) = body {")
			w.line(3, "request.%s(body)?;", fn)
			w.line(2, "}")
		}
	}
	if op.Idempotent {
		w.line(2, "request.idempotent = true;")
	}
	if op.Auth == "none" {
		w.line(2, "request.auth = false;")
	}
}
