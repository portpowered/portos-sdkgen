package typescript

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

type paramInfo struct {
	p    ir.Param
	in   string // "path" | "query" | "header"
	prop string // TS property name in the params object
}

type opInfo struct {
	op         *ir.Operation
	params     []paramInfo
	paramsType string // exported params interface name, "" when the operation has no parameters
	paramsReq  bool   // at least one parameter is required
	result     string // TS result type, qualified
	response   string // 'json' | 'text' | 'blob' | 'none'
	allMethod  string // pagination iterator method, "" when none
	pageMode   string // "query" | "body"
	pageProp   string // query mode: TS property of the token param
	itemType   string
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
		gr.class = g.alloc(pascal(name) + "Api")
		// Method names inside a class: operationIds are unique; guard the *All iterators.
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
			prop := p.Name
			if in == "header" || !isIdent(prop) {
				prop = camel(p.Name)
			}
			if props[prop] {
				prop += pascal(in)
			}
			for i := 2; props[prop]; i++ {
				prop = fmt.Sprintf("%s%d", prop, i)
			}
			props[prop] = true
			o.params = append(o.params, paramInfo{p: p, in: in, prop: prop})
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
		o.result = g.ref(*op.Success, "M.")
		o.response = "json"
	default:
		o.result, o.response = "void", "none"
		for _, r := range op.Responses {
			if !strings.HasPrefix(r.Status, "2") || r.ContentType == "" {
				continue
			}
			if strings.HasPrefix(r.ContentType, "text/") {
				o.result, o.response = "string", "text"
			} else if !strings.Contains(r.ContentType, "json") {
				o.result, o.response = "Blob", "blob"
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
			o.allMethod = op.OperationID + "All"
			o.itemType = g.itemType(*op.Success, pg.ItemsField)
		}
	}
	return o
}

// itemType walks a dotted items path through the success type to the array's item type.
func (g *gen) itemType(success ir.TypeRef, path string) string {
	cur := success
	for _, seg := range strings.Split(path, ".") {
		t := g.namedType(cur)
		if t == nil || t.Kind != ir.KindObject {
			return "unknown"
		}
		found := false
		for _, f := range t.Fields {
			if f.Name == seg {
				cur, found = f.Type, true
				break
			}
		}
		if !found {
			return "unknown"
		}
	}
	cur = g.resolve(cur)
	if cur.Kind != ir.RefArray || cur.Items == nil {
		return "unknown"
	}
	return g.ref(*cur.Items, "M.")
}

func (g *gen) operations() string {
	var b strings.Builder
	b.WriteString(header)
	usesModels, usesPaginate, usesWithPath := false, false, false
	for _, gr := range g.groups {
		for _, o := range gr.ops {
			if o.allMethod != "" {
				usesPaginate = true
				if o.pageMode == "body" {
					usesWithPath = true
				}
			}
		}
	}
	var body strings.Builder
	for _, gr := range g.groups {
		for _, o := range gr.ops {
			g.paramsInterface(&body, o)
		}
	}
	for _, gr := range g.groups {
		g.groupClass(&body, gr)
	}
	g.rootClass(&body)
	usesModels = strings.Contains(body.String(), "M.")

	if usesModels {
		b.WriteString("import type * as M from './models.ts';\n")
	}
	b.WriteString("import type { RequestExecutor, RequestOptions } from '../runtime/request.ts';\n")
	switch {
	case usesPaginate && usesWithPath:
		b.WriteString("import { paginate, withPath } from '../runtime/pagination.ts';\n")
	case usesPaginate:
		b.WriteString("import { paginate } from '../runtime/pagination.ts';\n")
	}
	b.WriteString("\n")
	b.WriteString(body.String())
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func (g *gen) paramsInterface(b *strings.Builder, o *opInfo) {
	if o.paramsType == "" {
		return
	}
	fmt.Fprintf(b, "/** Parameters of `%s` (%s %s). */\n", o.op.OperationID, o.op.HTTPMethod, o.op.Path)
	fmt.Fprintf(b, "export interface %s {\n", o.paramsType)
	for _, p := range o.params {
		lines := paragraphs(p.p.Description, upperFirst(fmt.Sprintf("%s parameter `%s`.", p.in, p.p.Name)))
		if p.p.Deprecated {
			lines = append(lines, "@deprecated")
		}
		b.WriteString(docBlock("  ", lines))
		opt := "?"
		if p.p.Required {
			opt = ""
		}
		fmt.Fprintf(b, "  %s%s: %s;\n", p.prop, opt, g.ref(p.p.Type, "M."))
	}
	b.WriteString("}\n\n")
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
	lines := paragraphs(op.Summary, op.Description, ref)
	if op.Deprecated {
		lines = append(lines, "@deprecated")
	}
	return docBlock(indent, lines)
}

// argOrder is the positional order of a method's arguments before options: a params object
// with a required member comes first, then the body, then a params object whose members are
// all optional (so sendMessage(body) needs no placeholder).
func argOrder(o *opInfo) []string {
	var out []string
	if o.paramsType != "" && o.paramsReq {
		out = append(out, "params")
	}
	if o.op.RequestBody != nil {
		out = append(out, "body")
	}
	if o.paramsType != "" && !o.paramsReq {
		out = append(out, "params")
	}
	return out
}

// signature returns the method's parameter list.
func (g *gen) signature(o *opInfo) string {
	var args []string
	for _, a := range argOrder(o) {
		switch a {
		case "params":
			if o.paramsReq {
				args = append(args, "params: "+o.paramsType)
			} else {
				args = append(args, "params: "+o.paramsType+" = {}")
			}
		case "body":
			rb := o.op.RequestBody
			t := g.ref(rb.Type, "M.")
			switch {
			case rb.Required:
				args = append(args, "body: "+t)
			case o.paramsType != "" && !o.paramsReq:
				args = append(args, "body: "+t+" | undefined = undefined")
			default:
				args = append(args, "body?: "+t)
			}
		}
	}
	args = append(args, "options?: RequestOptions")
	return strings.Join(args, ", ")
}

// callArgs renders a call's arguments in argOrder with the given expressions.
func callArgs(o *opInfo, params, body string) string {
	var args []string
	for _, a := range argOrder(o) {
		if a == "params" {
			args = append(args, params)
		} else {
			args = append(args, body)
		}
	}
	return strings.Join(append(args, "options"), ", ")
}

func (g *gen) groupClass(b *strings.Builder, gr group) {
	tag := gr.tag
	if tag == "" {
		tag = gr.name
	}
	fmt.Fprintf(b, "/** %s operations (`client.%s`). */\n", tag, gr.name)
	fmt.Fprintf(b, "export class %s {\n", gr.class)
	b.WriteString("  readonly #client: RequestExecutor;\n\n")
	b.WriteString("  constructor(client: RequestExecutor) {\n    this.#client = client;\n  }\n")
	for _, o := range gr.ops {
		op := o.op
		b.WriteString("\n")
		b.WriteString(opDoc(o, "  "))
		fmt.Fprintf(b, "  %s(%s): Promise<%s> {\n", op.OperationID, g.signature(o), o.result)
		fmt.Fprintf(b, "    return this.#client.request<%s>(\n      {\n", o.result)
		fmt.Fprintf(b, "        operationId: %s,\n", quote(op.OperationID))
		fmt.Fprintf(b, "        method: %s,\n", quote(op.HTTPMethod))
		fmt.Fprintf(b, "        path: %s,\n", quote(op.Path))
		var pathParts, queryParts, headerParts []string
		for _, p := range o.params {
			v := "params." + p.prop
			switch p.in {
			case "path":
				pathParts = append(pathParts, fmt.Sprintf("%s: %s", key(p.p.Name), v))
			case "query":
				if p.p.Explode {
					queryParts = append(queryParts, fmt.Sprintf("[%s, %s, true]", quote(p.p.Name), v))
				} else {
					queryParts = append(queryParts, fmt.Sprintf("[%s, %s]", quote(p.p.Name), v))
				}
			case "header":
				headerParts = append(headerParts, fmt.Sprintf("%s: %s", key(p.p.Name), v))
			}
		}
		if len(pathParts) > 0 {
			fmt.Fprintf(b, "        pathParams: { %s },\n", strings.Join(pathParts, ", "))
		}
		if len(queryParts) > 0 {
			fmt.Fprintf(b, "        query: [%s],\n", strings.Join(queryParts, ", "))
		}
		if len(headerParts) > 0 {
			fmt.Fprintf(b, "        headers: { %s },\n", strings.Join(headerParts, ", "))
		}
		if rb := op.RequestBody; rb != nil {
			b.WriteString("        body,\n")
			if strings.Contains(rb.ContentType, "x-www-form-urlencoded") {
				b.WriteString("        bodyType: 'form',\n")
			} else {
				b.WriteString("        bodyType: 'json',\n")
			}
		}
		auth := "bearer"
		if op.Auth == "none" {
			auth = "none"
		}
		fmt.Fprintf(b, "        auth: %s,\n", quote(auth))
		fmt.Fprintf(b, "        idempotent: %t,\n", op.Idempotent)
		fmt.Fprintf(b, "        response: %s,\n", quote(o.response))
		b.WriteString("      },\n      options,\n    );\n  }\n")

		if o.allMethod != "" {
			pg := op.Pagination
			b.WriteString("\n")
			fmt.Fprintf(b, "  /**\n   * Iterates every item of `%s` across pages: yields `%s` of each page and follows\n   * `%s` until it is absent.\n   */\n",
				op.OperationID, pg.ItemsField, tokenPath(pg))
			fmt.Fprintf(b, "  %s(%s): AsyncIterableIterator<%s> {\n", o.allMethod, g.signature(o), o.itemType)
			var call string
			switch o.pageMode {
			case "query":
				call = fmt.Sprintf("this.%s(%s)", op.OperationID,
					callArgs(o, fmt.Sprintf("token === undefined ? params : { ...params, %s: token }", o.pageProp), "body"))
			case "body":
				call = fmt.Sprintf("this.%s(%s)", op.OperationID,
					callArgs(o, "params", fmt.Sprintf("token === undefined ? body : withPath(body, %s, token)", quote(pg.RequestParam))))
			}
			fmt.Fprintf(b, "    return paginate<%s>((token) => %s, %s, %s);\n  }\n",
				o.itemType, call, quote(tokenPath(pg)), quote(pg.ItemsField))
		}
	}
	b.WriteString("}\n\n")
}

func (g *gen) rootClass(b *strings.Builder) {
	b.WriteString("/** Every operation group of the Port OS API, one property per group. */\n")
	b.WriteString("export class PortosApi {\n")
	for _, gr := range g.groups {
		tag := gr.tag
		if tag == "" {
			tag = gr.name
		}
		fmt.Fprintf(b, "  /** %s operations. */\n", tag)
		fmt.Fprintf(b, "  readonly %s: %s;\n", key(gr.name), gr.class)
	}
	b.WriteString("\n  constructor(client: RequestExecutor) {\n")
	for _, gr := range g.groups {
		fmt.Fprintf(b, "    %s = new %s(client);\n", access("this", gr.name), gr.class)
	}
	b.WriteString("  }\n}\n")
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
