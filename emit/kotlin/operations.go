package kotlin

import (
	"fmt"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

type group struct {
	name  string // IR group, e.g. "endpointGroups"
	class string // EndpointGroupsApi
	tag   string
	ops   []*opInfo
}

type paramInfo struct {
	p    ir.Param
	in   string // "path" | "query" | "header"
	prop string
}

type opInfo struct {
	op         *ir.Operation
	params     []paramInfo
	paramsType string // "" when the operation has no parameters
	paramsReq  bool
	result     string // Kotlin result type
	response   string // JSON | TEXT | BYTES | NONE
	allMethod  string
	pageMode   string // "query" | "body"
	pageProp   string
	itemType   string
}

func (g *gen) buildGroups() {
	byGroup := map[string]*group{}
	var order []string
	classes := newUniquer("PortosApi")
	params := newUniquer()
	for i := range g.doc.Operations {
		op := &g.doc.Operations[i]
		gr, ok := byGroup[op.Group]
		if !ok {
			gr = &group{name: op.Group, tag: op.Tag}
			byGroup[op.Group] = gr
			order = append(order, op.Group)
		}
		gr.ops = append(gr.ops, g.opInfo(op, params))
	}
	sort.Strings(order)
	for _, name := range order {
		gr := byGroup[name]
		gr.class = classes.name(pascal(name) + "Api")
		methods := map[string]bool{}
		for _, o := range gr.ops {
			methods[o.op.OperationID] = true
			methods[o.op.OperationID+"Request"] = true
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
		g.groups = append(g.groups, gr)
	}
}

func isIdempotencyKey(name string) bool { return strings.EqualFold(name, "Idempotency-Key") }

func (g *gen) opInfo(op *ir.Operation, paramTypes *uniquer) *opInfo {
	o := &opInfo{op: op}
	props := newUniquer("options", "body")
	add := func(ps []ir.Param, in string) {
		for _, p := range ps {
			if in == "header" && isIdempotencyKey(p.Name) && p.Required {
				p.Required = false
				p.Description = strings.TrimSpace(p.Description + "\n\nOptional in this SDK: when unset, the client sends a random UUID, reused across this call's retries.")
			}
			base := camel(p.Name)
			if props.used[base] {
				base += pascal(in)
			}
			o.params = append(o.params, paramInfo{p: p, in: in, prop: props.name(base)})
			if p.Required {
				o.paramsReq = true
			}
		}
	}
	add(op.PathParams, "path")
	add(op.QueryParams, "query")
	add(op.HeaderParams, "header")
	if len(o.params) > 0 {
		base := pascal(op.OperationID) + "Params"
		if reservedTypeNames[base] {
			base += "Model"
		}
		for _, t := range g.doc.Types {
			if g.ktName[t.Name] == base {
				base += "Params"
				break
			}
		}
		o.paramsType = paramTypes.name(base)
	}
	switch {
	case op.Success != nil:
		o.result, o.response = g.kt(*op.Success, false), "JSON"
	default:
		o.result, o.response = "Unit", "NONE"
		for _, r := range op.Responses {
			if !strings.HasPrefix(r.Status, "2") || r.ContentType == "" {
				continue
			}
			if strings.HasPrefix(r.ContentType, "text/") {
				o.result, o.response = "String", "TEXT"
			} else if !strings.Contains(r.ContentType, "json") {
				o.result, o.response = "ByteArray", "BYTES"
			}
			break
		}
	}
	if pg := op.Pagination; pg != nil && op.Success != nil {
		for _, p := range o.params {
			if p.in == "query" && p.p.Name == pg.RequestParam && primitive(p.p.Type) == "String" && p.p.Type.Kind == ir.RefPrimitive {
				o.pageMode, o.pageProp = "query", p.prop
			}
		}
		if o.pageMode == "" && op.RequestBody != nil && strings.Contains(op.RequestBody.ContentType, "json") {
			o.pageMode = "body"
		}
		if o.pageMode != "" {
			if it := g.itemType(*op.Success, pg.ItemsField); it != "" {
				o.allMethod = op.OperationID + "All"
				o.itemType = it
			}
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
			return ""
		}
		found := false
		for _, f := range t.Fields {
			if f.Name == seg {
				cur, found = f.Type, true
				break
			}
		}
		if !found {
			return ""
		}
	}
	cur = g.resolve(cur)
	if cur.Kind != ir.RefArray || cur.Items == nil {
		return ""
	}
	return g.kt(*cur.Items, false)
}

func tokenPath(pg *ir.Pagination) string {
	if pg.ResponseContainer != "" {
		return pg.ResponseContainer + "." + pg.ResponseField
	}
	return pg.ResponseField
}

func (g *gen) operations() map[string]string {
	out := map[string]string{}
	for _, gr := range g.groups {
		body := g.groupFile(gr)
		out[gr.class+".kt"] = fileHeader(g.pkg+".api", g.apiImports(body)) + body
	}
	var b strings.Builder
	b.WriteString("/** Every operation group of the Port OS API, one property per group. */\n")
	b.WriteString("public class PortosApi(client: RequestExecutor) {\n")
	for i, gr := range g.groups {
		if i > 0 {
			b.WriteString("\n")
		}
		tag := gr.tag
		if tag == "" {
			tag = gr.name
		}
		fmt.Fprintf(&b, "    /** %s operations. */\n", tag)
		fmt.Fprintf(&b, "    public val %s: %s = %s(client)\n", ident(gr.name), gr.class, gr.class)
	}
	b.WriteString("}\n")
	out["PortosApi.kt"] = fileHeader(g.pkg+".api", []string{g.pkg + ".RequestExecutor"}) + b.String()
	return out
}

func (g *gen) apiImports(body string) []string {
	imports := importsFor(body,
		"kotlinx.coroutines.flow.Flow",
		"kotlinx.serialization.json.JsonElement",
		"kotlinx.serialization.serializer",
		g.pkg+".BodyType",
		g.pkg+".QueryParam",
		g.pkg+".RequestExecutor",
		g.pkg+".RequestOptions",
		g.pkg+".RequestSpec",
		g.pkg+".ResponseKind",
		g.pkg+".encodeParam",
		g.pkg+".paginate",
		g.pkg+".withPath",
	)
	for _, t := range g.doc.Types {
		if containsWord(body, g.ktName[t.Name]) {
			imports = append(imports, g.qualified(t.Name))
		}
	}
	return imports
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

// argOrder is the positional order of a method's arguments before options: a params object with
// a required member first, then the body, then a params object whose members are all optional.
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

func (g *gen) signature(o *opInfo) string {
	var args []string
	for _, a := range argOrder(o) {
		switch a {
		case "params":
			if o.paramsReq {
				args = append(args, "params: "+o.paramsType)
			} else {
				args = append(args, "params: "+o.paramsType+" = "+o.paramsType+"()")
			}
		case "body":
			rb := o.op.RequestBody
			r := rb.Type
			r.Nullable = false
			t := g.kt(r, false)
			if rb.Required {
				args = append(args, "body: "+t)
			} else {
				args = append(args, "body: "+t+"? = null")
			}
		}
	}
	args = append(args, "options: RequestOptions = RequestOptions()")
	return strings.Join(args, ", ")
}

func (g *gen) groupFile(gr *group) string {
	var b strings.Builder
	for _, o := range gr.ops {
		g.paramsClass(&b, o)
	}
	tag := gr.tag
	if tag == "" {
		tag = gr.name
	}
	fmt.Fprintf(&b, "/** %s operations (`portos.api.%s`). */\n", tag, gr.name)
	fmt.Fprintf(&b, "public class %s(private val client: RequestExecutor) {\n", gr.class)
	for i, o := range gr.ops {
		if i > 0 {
			b.WriteString("\n")
		}
		g.method(&b, o)
	}
	b.WriteString("}\n")
	return b.String()
}

func (g *gen) paramsClass(b *strings.Builder, o *opInfo) {
	if o.paramsType == "" {
		return
	}
	fmt.Fprintf(b, "/** Parameters of `%s` (`%s %s`). */\n", o.op.OperationID, o.op.HTTPMethod, o.op.Path)
	fmt.Fprintf(b, "public data class %s(\n", o.paramsType)
	for _, p := range o.params {
		b.WriteString(docBlock("    ", paragraphs(p.p.Description, upperFirst(fmt.Sprintf("%s parameter `%s`.", p.in, p.p.Name)))))
		b.WriteString(deprecation("    ", p.p.Deprecated))
		r := p.p.Type
		r.Nullable = false
		t := g.kt(r, false)
		if p.p.Required {
			fmt.Fprintf(b, "    public val %s: %s,\n", ident(p.prop), t)
		} else {
			fmt.Fprintf(b, "    public val %s: %s? = null,\n", ident(p.prop), t)
		}
	}
	b.WriteString(")\n\n")
}

// callArgs renders a call's arguments in argOrder.
func callArgs(o *opInfo, params, body string) string {
	var args []string
	for _, a := range argOrder(o) {
		if a == "params" {
			args = append(args, params)
		} else {
			args = append(args, body)
		}
	}
	return strings.Join(args, ", ")
}

func (g *gen) method(b *strings.Builder, o *opInfo) {
	op := o.op
	b.WriteString(opDoc(o, "    "))
	b.WriteString(deprecation("    ", op.Deprecated))
	reqArgs := callArgs(o, "params", "encodeParam(body)")
	call := fmt.Sprintf("client.execute(%sRequest(%s), options)", op.OperationID, reqArgs)
	switch o.response {
	case "JSON":
		fmt.Fprintf(b, "    public suspend fun %s(%s): %s =\n        %s.decode(serializer<%s>())\n", op.OperationID, g.signature(o), o.result, call, o.result)
	case "TEXT":
		fmt.Fprintf(b, "    public suspend fun %s(%s): String =\n        %s.text()\n", op.OperationID, g.signature(o), call)
	case "BYTES":
		fmt.Fprintf(b, "    public suspend fun %s(%s): ByteArray =\n        %s.body\n", op.OperationID, g.signature(o), call)
	default:
		fmt.Fprintf(b, "    public suspend fun %s(%s) {\n        %s\n    }\n", op.OperationID, g.signature(o), call)
	}
	if o.allMethod != "" {
		pg := op.Pagination
		b.WriteString("\n")
		fmt.Fprintf(b, "    /**\n     * Every item of `%s` across pages, as a cold [Flow]: emits `%s` of each page and follows\n     * `%s` until it is absent.\n     */\n",
			op.OperationID, pg.ItemsField, tokenPath(pg))
		b.WriteString(deprecation("    ", op.Deprecated))
		fmt.Fprintf(b, "    public fun %s(%s): Flow<%s> {\n", o.allMethod, g.signature(o), o.itemType)
		var page string
		switch o.pageMode {
		case "query":
			page = fmt.Sprintf("%sRequest(%s)", op.OperationID,
				callArgs(o, fmt.Sprintf("if (token == null) params else params.copy(%s = token)", ident(o.pageProp)), "json"))
			if op.RequestBody != nil {
				b.WriteString("        val json = encodeParam(body)\n")
			}
		case "body":
			b.WriteString("        val json = encodeParam(body)\n")
			page = fmt.Sprintf("%sRequest(%s)", op.OperationID,
				callArgs(o, "params", fmt.Sprintf("if (token == null) json else withPath(json, %s, token)", str(pg.RequestParam))))
		}
		fmt.Fprintf(b, "        return paginate(%s, %s, serializer<%s>()) { token ->\n", str(tokenPath(pg)), str(pg.ItemsField), o.itemType)
		fmt.Fprintf(b, "            client.execute(%s, options).json()\n", page)
		b.WriteString("        }\n    }\n")
	}
	// The request builder.
	b.WriteString("\n")
	var args []string
	for _, a := range argOrder(o) {
		if a == "params" {
			args = append(args, "params: "+o.paramsType)
		} else {
			args = append(args, "body: JsonElement?")
		}
	}
	fmt.Fprintf(b, "    private fun %sRequest(%s): RequestSpec = RequestSpec(\n", op.OperationID, strings.Join(args, ", "))
	fmt.Fprintf(b, "        operationId = %s,\n", str(op.OperationID))
	fmt.Fprintf(b, "        method = %s,\n", str(op.HTTPMethod))
	fmt.Fprintf(b, "        path = %s,\n", str(op.Path))
	var pathParts, queryParts, headerParts []string
	for _, p := range o.params {
		v := "encodeParam(params." + ident(p.prop) + ")"
		switch p.in {
		case "path":
			pathParts = append(pathParts, fmt.Sprintf("%s to %s", str(p.p.Name), v))
		case "query":
			if p.p.Explode {
				queryParts = append(queryParts, fmt.Sprintf("QueryParam(%s, %s, explode = true)", str(p.p.Name), v))
			} else {
				queryParts = append(queryParts, fmt.Sprintf("QueryParam(%s, %s)", str(p.p.Name), v))
			}
		case "header":
			headerParts = append(headerParts, fmt.Sprintf("%s to %s", str(p.p.Name), v))
		}
	}
	if len(pathParts) > 0 {
		fmt.Fprintf(b, "        pathParams = mapOf(%s),\n", strings.Join(pathParts, ", "))
	}
	if len(queryParts) > 0 {
		fmt.Fprintf(b, "        query = listOf(%s),\n", strings.Join(queryParts, ", "))
	}
	if len(headerParts) > 0 {
		fmt.Fprintf(b, "        headers = mapOf(%s),\n", strings.Join(headerParts, ", "))
	}
	if rb := op.RequestBody; rb != nil {
		b.WriteString("        body = body,\n")
		if strings.Contains(rb.ContentType, "x-www-form-urlencoded") {
			b.WriteString("        bodyType = BodyType.FORM,\n")
		}
	}
	fmt.Fprintf(b, "        auth = %t,\n", op.Auth != "none")
	fmt.Fprintf(b, "        idempotent = %t,\n", op.Idempotent)
	fmt.Fprintf(b, "        response = ResponseKind.%s,\n", o.response)
	b.WriteString("    )\n")
}
