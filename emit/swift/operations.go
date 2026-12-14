package swift

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

type paramInfo struct {
	p        ir.Param
	in       string // "path" | "query" | "header"
	prop     string // declared Swift property name of the params struct
	typ      string // Swift type without Optional
	optional bool
}

type opInfo struct {
	op         *ir.Operation
	params     []paramInfo
	paramsType string // params struct name, "" when the operation has no parameters
	paramsReq  bool   // at least one parameter is required
	result     string // Swift result type
	response   string // json | text | data | none
	allMethod  string // pagination sequence method, "" when none
	pageMode   string // "query" | "body"
	pageProp   string // query mode: Swift property of the token param
	itemType   string
	itemsExpr  string // expression over `page` giving the items array
	tokenExpr  string // expression over `page` giving the next token (String?)
}

func (g *gen) buildGroups() {
	byGroup := map[string]*group{}
	var order []string
	for i := range g.doc.Operations {
		op := &g.doc.Operations[i]
		gr, ok := byGroup[op.Group]
		if !ok {
			gr = &group{name: op.Group, tag: op.Tag}
			byGroup[op.Group] = gr
			order = append(order, op.Group)
		}
		gr.ops = append(gr.ops, g.opInfo(op))
	}
	sort.Strings(order)
	for _, name := range order {
		gr := byGroup[name]
		gr.strct = g.alloc(pascal(name) + "API")
		gr.prop = member(camel(name))
		gr.fileID = pascal(name)
		methods := map[string]bool{}
		for _, o := range gr.ops {
			methods[o.op.OperationID] = true
		}
		for _, o := range gr.ops {
			if o.allMethod == "" {
				continue
			}
			m := o.op.OperationID + "All"
			for i := 2; methods[m]; i++ {
				m = fmt.Sprintf("%sAll%d", o.op.OperationID, i)
			}
			methods[m] = true
			o.allMethod = m
		}
		g.groups = append(g.groups, *gr)
	}
}

func (g *gen) opInfo(op *ir.Operation) *opInfo {
	o := &opInfo{op: op}
	props := map[string]bool{}
	add := func(ps []ir.Param, in string) {
		for _, p := range ps {
			if in == "header" && isIdempotencyKey(p.Name) && p.Required {
				// The transport sends a fresh key (kept across retries) when the caller gives none.
				p.Required = false
				p.Description = strings.TrimSpace(p.Description + "\n\nOptional in this SDK: when unset, the client sends a random UUID, reused across this call's retries.")
			}
			base := camel(p.Name)
			prop := base
			if props[prop] {
				prop = base + pascal(in)
			}
			for i := 2; props[prop]; i++ {
				prop = fmt.Sprintf("%s%d", base, i)
			}
			props[prop] = true
			typ := g.ref(p.Type)
			o.params = append(o.params, paramInfo{p: p, in: in, prop: member(prop), typ: typ, optional: !p.Required})
			if p.Required {
				o.paramsReq = true
			}
		}
	}
	add(op.PathParams, "path")
	add(op.QueryParams, "query")
	add(op.HeaderParams, "header")
	if len(o.params) > 0 {
		o.paramsType = g.alloc(pascal(op.OperationID) + "Params")
	}

	switch {
	case op.Success != nil:
		o.result = g.ref(*op.Success)
		if op.Success.Nullable && o.result != "JSONValue" {
			o.result += "?"
		}
		o.response = "json"
	default:
		o.result, o.response = "Void", "none"
		for _, r := range op.Responses {
			if !strings.HasPrefix(r.Status, "2") || r.ContentType == "" {
				continue
			}
			if strings.HasPrefix(r.ContentType, "text/") {
				o.result, o.response = "String", "text"
			} else if !strings.Contains(r.ContentType, "json") {
				o.result, o.response = "Data", "data"
			}
			break
		}
	}

	if pg := op.Pagination; pg != nil && op.Success != nil {
		for _, p := range o.params {
			if p.in == "query" && p.p.Name == pg.RequestParam {
				o.pageMode, o.pageProp = "query", p.prop
			}
		}
		if o.pageMode == "" && op.RequestBody != nil && strings.Contains(op.RequestBody.ContentType, "json") {
			o.pageMode = "body"
		}
		if o.pageMode != "" {
			ok := g.pageAccessors(o, *op.Success, pg)
			if ok {
				o.allMethod = op.OperationID + "All"
			} else {
				o.pageMode = ""
			}
		}
	}
	return o
}

// pageAccessors finds the Swift expressions for a page's items and next token.
func (g *gen) pageAccessors(o *opInfo, success ir.TypeRef, pg *ir.Pagination) bool {
	st := g.namedType(success)
	if st == nil || st.Kind != ir.KindObject {
		return false
	}
	field := func(t *ir.Type, wire string) (fieldInfo, bool) {
		for _, fi := range g.fields(t) {
			if fi.f.Name == wire {
				return fi, true
			}
		}
		return fieldInfo{}, false
	}
	// Items: a top-level array field (possibly through an alias).
	items, ok := field(st, pg.ItemsField)
	if !ok {
		return false
	}
	rr := g.resolve(items.f.Type)
	if rr.Kind != ir.RefArray || rr.Items == nil {
		return false
	}
	o.itemType = g.inner(*rr.Items)
	o.itemsExpr = "page." + bare(items.name)
	if items.optional {
		o.itemsExpr += " ?? []"
	}
	// Token: top-level, or inside one object field.
	if pg.ResponseContainer == "" {
		tok, ok := field(st, pg.ResponseField)
		if !ok {
			return false
		}
		o.tokenExpr = "page." + bare(tok.name)
		return true
	}
	cont, ok := field(st, pg.ResponseContainer)
	if !ok {
		return false
	}
	ct := g.namedType(cont.f.Type)
	if ct == nil || ct.Kind != ir.KindObject {
		return false
	}
	tok, ok := field(ct, pg.ResponseField)
	if !ok {
		return false
	}
	sep := "."
	if cont.optional {
		sep = "?."
	}
	o.tokenExpr = "page." + bare(cont.name) + sep + bare(tok.name)
	return true
}

func (g *gen) rootAPI() string {
	var b strings.Builder
	b.WriteString(header)
	b.WriteString("/// Every operation group of the Port OS API, one property per group.\n")
	fmt.Fprintf(&b, "public struct %s: Sendable {\n", g.rootName)
	for _, gr := range g.groups {
		fmt.Fprintf(&b, "    /// %s operations.\n", groupTag(gr))
		fmt.Fprintf(&b, "    public let %s: %s\n", gr.prop, gr.strct)
	}
	b.WriteString("\n    public init(executor: any RequestExecutor) {\n")
	for _, gr := range g.groups {
		fmt.Fprintf(&b, "        self.%s = %s(executor: executor)\n", bare(gr.prop), gr.strct)
	}
	b.WriteString("    }\n}\n")
	return b.String()
}

func groupTag(gr group) string {
	if gr.tag != "" {
		return gr.tag
	}
	return gr.name
}

func (g *gen) operationFiles() map[string]string {
	out := map[string]string{}
	for _, gr := range g.groups {
		var b strings.Builder
		b.WriteString(header)
		b.WriteString("import Foundation\n\n")
		for _, o := range gr.ops {
			g.paramsStruct(&b, o)
		}
		g.groupStruct(&b, gr)
		out["API+"+gr.fileID+".swift"] = strings.TrimRight(b.String(), "\n") + "\n"
	}
	return out
}

func (g *gen) paramsStruct(b *strings.Builder, o *opInfo) {
	if o.paramsType == "" {
		return
	}
	fmt.Fprintf(b, "/// Parameters of `%s` (%s %s).\n", o.op.OperationID, o.op.HTTPMethod, o.op.Path)
	fmt.Fprintf(b, "public struct %s: Sendable {\n", o.paramsType)
	for _, p := range o.params {
		lines := paragraphs(p.p.Description, upperFirst(fmt.Sprintf("%s parameter `%s`.", p.in, p.p.Name)))
		if p.p.Deprecated {
			lines = append(lines, "", "- Note: Deprecated.")
		}
		b.WriteString(docBlock("    ", lines))
		opt := ""
		if p.optional {
			opt = "?"
		}
		fmt.Fprintf(b, "    public var %s: %s%s\n", p.prop, p.typ, opt)
	}
	var args []string
	for _, p := range o.params {
		a := bare(p.prop) + ": " + p.typ
		if p.optional {
			a += "? = nil"
		}
		args = append(args, a)
	}
	b.WriteString("\n")
	if len(args) <= 2 {
		fmt.Fprintf(b, "    public init(%s) {\n", strings.Join(args, ", "))
	} else {
		fmt.Fprintf(b, "    public init(\n        %s\n    ) {\n", strings.Join(args, ",\n        "))
	}
	for _, p := range o.params {
		fmt.Fprintf(b, "        self.%s = %s\n", bare(p.prop), p.prop)
	}
	b.WriteString("    }\n}\n\n")
}

func opDoc(o *opInfo, indent string) string {
	op := o.op
	ref := fmt.Sprintf("`%s %s`", op.HTTPMethod, op.Path)
	if len(op.Scopes) > 0 {
		ref += " (scopes: " + strings.Join(op.Scopes, ", ") + ")"
	}
	if op.Auth == "none" {
		ref += " (no authentication)"
	}
	return docBlock(indent, paragraphs(op.Summary, op.Description, ref))
}

// signature returns the method's parameter list: a params struct with a required member comes
// first, then the body, then a params struct whose members are all optional.
func (g *gen) signature(o *opInfo) string {
	var args []string
	rb := o.op.RequestBody
	bodyType := ""
	if rb != nil {
		bodyType = g.ref(rb.Type)
	}
	switch {
	case o.paramsType != "" && o.paramsReq:
		args = append(args, "_ params: "+o.paramsType)
		if rb != nil {
			if rb.Required {
				args = append(args, "body: "+bodyType)
			} else {
				args = append(args, "body: "+bodyType+"? = nil")
			}
		}
	case rb != nil:
		if rb.Required {
			args = append(args, "_ body: "+bodyType)
		} else {
			args = append(args, "_ body: "+bodyType+"? = nil")
		}
		if o.paramsType != "" {
			args = append(args, "params: "+o.paramsType+" = .init()")
		}
	case o.paramsType != "":
		args = append(args, "_ params: "+o.paramsType+" = .init()")
	}
	args = append(args, "options: RequestOptions = .init()")
	return strings.Join(args, ", ")
}

// callArgs renders a call of the operation's method with the given argument expressions.
func callArgs(o *opInfo, params, body string) string {
	var args []string
	rb := o.op.RequestBody
	switch {
	case o.paramsType != "" && o.paramsReq:
		args = append(args, params)
		if rb != nil {
			args = append(args, "body: "+body)
		}
	case rb != nil:
		args = append(args, body)
		if o.paramsType != "" {
			args = append(args, "params: "+params)
		}
	case o.paramsType != "":
		args = append(args, params)
	}
	return strings.Join(append(args, "options: options"), ", ")
}

// stringExpr converts a parameter value expression to String (or String? when optional).
func (g *gen) stringExpr(p paramInfo, expr string) string {
	if g.isStringRef(p.p.Type) {
		return expr
	}
	if p.optional {
		return expr + `.map { "\($0)" }`
	}
	return `"\(` + expr + `)"`
}

// specExpr renders the RequestSpec of an operation; bodyExpr is the RequestBody payload expression.
func (g *gen) specExpr(o *opInfo, indent, bodyExpr string) string {
	op := o.op
	var b strings.Builder
	in := indent + "    "
	b.WriteString("RequestSpec(\n")
	fmt.Fprintf(&b, "%soperationId: %s,\n", in, quote(op.OperationID))
	fmt.Fprintf(&b, "%smethod: %s,\n", in, quote(op.HTTPMethod))
	fmt.Fprintf(&b, "%spath: %s,\n", in, quote(op.Path))
	var pathParts, queryParts, headerParts []string
	for _, p := range o.params {
		v := "params." + bare(p.prop)
		switch p.in {
		case "path":
			pathParts = append(pathParts, fmt.Sprintf("%s: %s", quote(p.p.Name), g.stringExpr(p, v)))
		case "query":
			if p.p.Explode {
				queryParts = append(queryParts, fmt.Sprintf("QueryParam(%s, %s, explode: true)", quote(p.p.Name), v))
			} else {
				queryParts = append(queryParts, fmt.Sprintf("QueryParam(%s, %s)", quote(p.p.Name), v))
			}
		case "header":
			headerParts = append(headerParts, fmt.Sprintf("%s: %s", quote(p.p.Name), g.stringExpr(p, v)))
		}
	}
	list := func(label string, parts []string) {
		if len(parts) == 0 {
			return
		}
		if len(parts) == 1 {
			fmt.Fprintf(&b, "%s%s: [%s],\n", in, label, parts[0])
			return
		}
		fmt.Fprintf(&b, "%s%s: [\n", in, label)
		for _, p := range parts {
			fmt.Fprintf(&b, "%s    %s,\n", in, p)
		}
		fmt.Fprintf(&b, "%s],\n", in)
	}
	list("pathParams", pathParts)
	list("query", queryParts)
	list("headers", headerParts)
	if rb := op.RequestBody; rb != nil {
		kind := "json"
		if strings.Contains(rb.ContentType, "x-www-form-urlencoded") {
			kind = "form"
		}
		if rb.Required || bodyExpr != "body" {
			fmt.Fprintf(&b, "%sbody: .%s(%s),\n", in, kind, bodyExpr)
		} else {
			fmt.Fprintf(&b, "%sbody: %s.map { .%s($0) },\n", in, bodyExpr, kind)
		}
	}
	auth := "bearer"
	if op.Auth == "none" {
		auth = "none"
	}
	fmt.Fprintf(&b, "%sauth: .%s,\n", in, auth)
	fmt.Fprintf(&b, "%sidempotent: %t\n", in, op.Idempotent)
	b.WriteString(indent + ")")
	return b.String()
}

func (g *gen) groupStruct(b *strings.Builder, gr group) {
	fmt.Fprintf(b, "/// %s operations (`client.api.%s`).\n", groupTag(gr), bare(gr.prop))
	fmt.Fprintf(b, "public struct %s: Sendable {\n", gr.strct)
	b.WriteString("    let executor: any RequestExecutor\n\n")
	b.WriteString("    public init(executor: any RequestExecutor) {\n        self.executor = executor\n    }\n")
	for _, o := range gr.ops {
		op := o.op
		b.WriteString("\n")
		b.WriteString(opDoc(o, "    "))
		if op.Deprecated {
			b.WriteString("    @available(*, deprecated)\n")
		}
		ret := ""
		if o.result != "Void" {
			ret = " -> " + o.result
		}
		fmt.Fprintf(b, "    public func %s(%s) async throws%s {\n", op.OperationID, g.signature(o), ret)
		method := map[string]string{"json": "json", "text": "text", "data": "data", "none": "void"}[o.response]
		fmt.Fprintf(b, "        try await executor.%s(\n            %s,\n            options: options\n        )\n    }\n",
			method, g.specExpr(o, "            ", "body"))

		if o.allMethod == "" {
			continue
		}
		pg := op.Pagination
		b.WriteString("\n")
		fmt.Fprintf(b, "    /// Iterates every item of `%s` across pages: yields `%s` of each page and follows\n    /// `%s` until it is absent.\n",
			op.OperationID, pg.ItemsField, tokenPath(pg))
		if op.Deprecated {
			b.WriteString("    @available(*, deprecated)\n")
		}
		fmt.Fprintf(b, "    public func %s(%s) -> PageSequence<%s> {\n", o.allMethod, g.signature(o), o.itemType)
		b.WriteString("        PageSequence { token in\n")
		switch o.pageMode {
		case "query":
			b.WriteString("            var params = params\n")
			fmt.Fprintf(b, "            if let token { params.%s = token }\n", bare(o.pageProp))
			fmt.Fprintf(b, "            let page = try await self.%s(%s)\n", op.OperationID, callArgs(o, "params", "body"))
		case "body":
			// The token goes into the JSON body at the request parameter's dotted path.
			path := strings.Split(pg.RequestParam, ".")
			qs := make([]string, len(path))
			for i, p := range path {
				qs[i] = quote(p)
			}
			bodyExpr := fmt.Sprintf("try JSONValue.encoding(body, setting: [%s], to: token)", strings.Join(qs, ", "))
			method := "json"
			fmt.Fprintf(b, "            let page: %s = try await executor.%s(\n                %s,\n                options: options\n            )\n",
				o.result, method, g.specExpr(o, "                ", bodyExpr))
		}
		fmt.Fprintf(b, "            return (%s, %s)\n", o.itemsExpr, o.tokenExpr)
		b.WriteString("        }\n    }\n")
	}
	b.WriteString("}\n")
}

// tokenPath is the dotted path of the next-page token in the success body.
func tokenPath(pg *ir.Pagination) string {
	if pg.ResponseContainer != "" {
		return pg.ResponseContainer + "." + pg.ResponseField
	}
	return pg.ResponseField
}

// isIdempotencyKey reports whether a header parameter is the Idempotency-Key the runtime fills in.
func isIdempotencyKey(name string) bool { return strings.EqualFold(name, "Idempotency-Key") }
