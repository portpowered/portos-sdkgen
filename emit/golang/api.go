package golang

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

type group struct {
	name    string // IR group slug
	field   string // Services field
	service string // service type name
	ops     []*ir.Operation
}

func (g *gen) groups() []*group {
	byName := map[string]*group{}
	var order []string
	for i := range g.doc.Operations {
		op := &g.doc.Operations[i]
		gr := byName[op.Group]
		if gr == nil {
			field := pascal(op.Group)
			if field == "" {
				field = "Default"
			}
			gr = &group{name: op.Group, field: field, service: field + "Service"}
			byName[op.Group] = gr
			order = append(order, op.Group)
		}
		gr.ops = append(gr.ops, op)
	}
	sort.Strings(order)
	out := make([]*group, 0, len(order))
	for _, n := range order {
		out = append(out, byName[n])
	}
	return out
}

func (g *gen) emitAPI(files map[string]*goFile) {
	rt := newFile("api")
	rt.pkgDoc = "Package api holds one service per Port OS API tag and one method per operation.\n\n" +
		"The hand-written portos.Client implements Doer (auth, retries, errors) and exposes these services as\n" +
		"client.Endpoints, client.Messages and so on."
	for _, p := range []string{"context", "encoding/json", "errors", "fmt", "iter", "net/http", "net/url", "reflect", "strconv", "strings"} {
		rt.use(p)
	}
	rt.WriteString(apiRuntimeSource)
	files["api/runtime.go"] = rt

	groups := g.groups()
	svc := newFile("api")
	svc.WriteString("// Services holds every API service.\ntype Services struct {\n")
	for _, gr := range groups {
		fmt.Fprintf(svc, "\t// %s holds the %q operations.\n\t%s *%s\n", gr.field, gr.ops[0].Tag, gr.field, gr.service)
	}
	svc.WriteString("}\n\n// NewServices returns the services, all sending through d.\nfunc NewServices(d Doer) Services {\n\treturn Services{\n")
	for _, gr := range groups {
		fmt.Fprintf(svc, "\t\t%s: &%s{doer: d},\n", gr.field, gr.service)
	}
	svc.WriteString("\t}\n}\n")
	files["api/services.go"] = svc

	for _, gr := range groups {
		f := newFile("api")
		f.use("context")
		fmt.Fprintf(f, "// %s calls the %q operations.\ntype %s struct {\n\tdoer Doer\n}\n\n", gr.service, gr.ops[0].Tag, gr.service)
		ids := make([]string, len(gr.ops))
		for i, op := range gr.ops {
			ids[i] = op.OperationID
		}
		names := methodNames(gr.name, ids)
		used := idents{}
		for _, n := range names {
			used[n] = true
		}
		for _, op := range gr.ops {
			g.writeOperation(f, gr, op, names[op.OperationID], used)
		}
		files["api/"+fileSlug(gr.name)+".go"] = f
	}
}

func fileSlug(group string) string {
	words := splitWords(group)
	for i := range words {
		words[i] = strings.ToLower(words[i])
	}
	s := strings.Join(words, "_")
	if s == "" {
		s = "default"
	}
	// Go ignores files ending in _test or a GOOS/GOARCH suffix; keep it simple and safe.
	return s + "_api"
}

type paramField struct {
	p     ir.Param
	in    string // path, query, header
	field string
	typ   string
	ptr   bool // optional scalar/struct held by pointer
}

func (g *gen) paramFields(op *ir.Operation) []paramField {
	var out []paramField
	used := idents{}
	add := func(ps []ir.Param, in string) {
		for _, p := range ps {
			n := pascal(p.Name)
			if n == "" {
				n = "Param"
			}
			if in == "header" && strings.EqualFold(p.Name, "Idempotency-Key") {
				// The Doer fills in a fresh key per call when this is unset, so callers never
				// have to; a caller-supplied key wins.
				p.Required = false
				p.Description = strings.TrimSpace(p.Description + "\n\nOptional here: when unset the client sends a fresh key per call, reused across that call's retries.")
			}
			pf := paramField{p: p, in: in, field: used.unique(n), typ: goType(p.Type, "models.")}
			if !p.Required && in != "path" {
				switch g.shapeOf(p.Type) {
				case shapeScalar, shapeStruct:
					pf.ptr = true
				}
			}
			out = append(out, pf)
		}
	}
	add(op.PathParams, "path")
	add(op.QueryParams, "query")
	add(op.HeaderParams, "header")
	return out
}

// successType returns the Go return type, whether it is returned by pointer, and the value type.
func (g *gen) successType(op *ir.Operation) (ret, val string, ptr bool) {
	if op.Success == nil {
		return "", "", false
	}
	val = goType(*op.Success, "models.")
	switch g.shapeOf(*op.Success) {
	case shapeStruct, shapeUnion:
		return "*" + val, val, true
	}
	return val, val, false
}

func (g *gen) writeOperation(f *goFile, gr *group, op *ir.Operation, method string, used idents) {
	params := g.paramFields(op)
	paramsType := pascal(op.OperationID) + "Params"
	hasRequired := false
	for _, p := range params {
		if p.p.Required {
			hasRequired = true
		}
	}
	usesModels := false
	if len(params) > 0 {
		fmt.Fprintf(f, "// %s holds the parameters of %s.\ntype %s struct {\n", paramsType, op.OperationID, paramsType)
		for _, p := range params {
			desc := p.p.Description
			loc := fmt.Sprintf("%s parameter %q", p.in, p.p.Name)
			if p.p.Required {
				loc += ", required"
			}
			f.WriteString(comment(strings.TrimSpace(desc+"\n\n"+strings.ToUpper(loc[:1])+loc[1:]+"."), "\t"))
			if p.p.Deprecated {
				f.WriteString("\t//\n\t// Deprecated: the Port OS contract marks this parameter as deprecated.\n")
			}
			t := p.typ
			if p.ptr {
				t = "*" + t
			}
			if strings.Contains(t, "models.") {
				usesModels = true
			}
			fmt.Fprintf(f, "\t%s %s\n", p.field, t)
		}
		f.WriteString("}\n\n")
	}

	ret, val, retPtr := g.successType(op)
	var bodyType string
	bodyPtr := false
	if op.RequestBody != nil {
		bodyType = goType(op.RequestBody.Type, "models.")
		switch g.shapeOf(op.RequestBody.Type) {
		case shapeStruct, shapeUnion, shapeScalar:
			bodyPtr = true
		}
	}
	if strings.Contains(ret, "models.") || strings.Contains(bodyType, "models.") {
		usesModels = true
	}
	if usesModels {
		f.use(g.importBase + "/models")
	}

	args := []string{"ctx context.Context"}
	callArgs := []string{"ctx"}
	if len(params) > 0 {
		args = append(args, "params *"+paramsType)
		callArgs = append(callArgs, "&p")
	}
	if bodyType != "" {
		bt := bodyType
		if bodyPtr {
			bt = "*" + bt
		}
		args = append(args, "body "+bt)
		callArgs = append(callArgs, "body")
	}
	results := "error"
	zero := "err"
	if ret != "" {
		results = "(" + ret + ", error)"
	}

	// Doc comment.
	summary := op.Summary
	if summary == "" {
		summary = firstParagraph(op.Description)
	}
	doc := fmt.Sprintf("%s calls %s: %s %s.", method, op.OperationID, op.HTTPMethod, op.Path)
	if summary != "" {
		doc += "\n\n" + summary
	}
	if len(op.Scopes) > 0 {
		doc += "\n\nOAuth scopes: " + strings.Join(op.Scopes, ", ") + "."
	}
	f.WriteString(comment(doc, ""))
	if op.Deprecated {
		f.WriteString("//\n// Deprecated: the Port OS contract marks this operation as deprecated.\n")
	}
	fmt.Fprintf(f, "func (s *%s) %s(%s) %s {\n", gr.service, method, strings.Join(args, ", "), results)
	retErr := func(e string) string {
		if ret == "" {
			return "return " + e
		}
		if retPtr {
			return "return nil, " + e
		}
		return "return out, " + e
	}
	if ret != "" {
		fmt.Fprintf(f, "\tvar out %s\n", val)
	}
	if len(params) > 0 {
		if hasRequired {
			fmt.Fprintf(f, "\tif params == nil {\n\t\t%s\n\t}\n", retErr(fmt.Sprintf("missing(%q, \"params\")", op.OperationID)))
		} else {
			fmt.Fprintf(f, "\tif params == nil {\n\t\tparams = &%s{}\n\t}\n", paramsType)
		}
	}
	if op.RequestBody != nil && op.RequestBody.Required && (bodyPtr || g.shapeOf(op.RequestBody.Type) == shapeNilable) {
		fmt.Fprintf(f, "\tif body == nil {\n\t\t%s\n\t}\n", retErr(fmt.Sprintf("missing(%q, \"body\")", op.OperationID)))
	}
	for _, p := range params {
		if p.in == "path" && p.typ == "string" {
			fmt.Fprintf(f, "\tif params.%s == \"\" {\n\t\t%s\n\t}\n", p.field, retErr(fmt.Sprintf("missing(%q, %q)", op.OperationID, p.p.Name)))
		}
	}
	fmt.Fprintf(f, "\treq := &Request{OperationID: %q, Method: %q, PathTemplate: %q, Auth: %t, Idempotent: %t}\n",
		op.OperationID, op.HTTPMethod, op.Path, op.Auth != "none", op.Idempotent)
	fmt.Fprintf(f, "\treq.Path = %s\n", g.pathExpr(op, params))
	var queries, headers []paramField
	for _, p := range params {
		switch p.in {
		case "query":
			queries = append(queries, p)
		case "header":
			headers = append(headers, p)
		}
	}
	if len(queries) > 0 {
		f.WriteString("\treq.Query = url.Values{}\n")
		f.use("net/url")
		for _, p := range queries {
			g.writeParamSet(f, p, fmt.Sprintf("addQuery(req.Query, %q, %%s, %t)", p.p.Name, p.p.Explode))
		}
	}
	if len(headers) > 0 {
		f.WriteString("\treq.Header = http.Header{}\n")
		f.use("net/http")
		for _, p := range headers {
			g.writeParamSet(f, p, fmt.Sprintf("setHeader(req.Header, %q, %%s)", p.p.Name))
		}
	}
	if op.RequestBody != nil {
		fmt.Fprintf(f, "\treq.Body = body\n\treq.ContentType = %q\n", op.RequestBody.ContentType)
	}
	if ret == "" {
		f.WriteString("\treturn s.doer.Do(ctx, req, nil)\n}\n\n")
	} else {
		f.WriteString("\tif err := s.doer.Do(ctx, req, &out); err != nil {\n\t\t" + retErr("err") + "\n\t}\n")
		if retPtr {
			f.WriteString("\treturn &out, nil\n}\n\n")
		} else {
			f.WriteString("\treturn out, nil\n}\n\n")
		}
	}
	_ = zero
	_ = callArgs

	if op.Pagination != nil && ret != "" {
		g.writePaginator(f, gr, op, method, paramsType, params, bodyType, bodyPtr, ret, used)
	}
}

func (g *gen) writeParamSet(f *goFile, p paramField, call string) {
	switch {
	case p.ptr:
		fmt.Fprintf(f, "\tif params.%s != nil {\n\t\t%s\n\t}\n", p.field, fmt.Sprintf(call, "*params."+p.field))
	case !p.p.Required && g.shapeOf(p.p.Type) == shapeNilable:
		fmt.Fprintf(f, "\tif params.%s != nil {\n\t\t%s\n\t}\n", p.field, fmt.Sprintf(call, "params."+p.field))
	default:
		fmt.Fprintf(f, "\t%s\n", fmt.Sprintf(call, "params."+p.field))
	}
}

// pathExpr returns a Go expression building the escaped request path.
func (g *gen) pathExpr(op *ir.Operation, params []paramField) string {
	byName := map[string]string{}
	for _, p := range params {
		if p.in == "path" {
			byName[p.p.Name] = p.field
		}
	}
	var parts []string
	rest := op.Path
	for rest != "" {
		i := strings.Index(rest, "{")
		if i < 0 {
			parts = append(parts, strconv.Quote(rest))
			break
		}
		j := strings.Index(rest[i:], "}")
		if j < 0 {
			parts = append(parts, strconv.Quote(rest))
			break
		}
		if i > 0 {
			parts = append(parts, strconv.Quote(rest[:i]))
		}
		name := rest[i+1 : i+j]
		if field, ok := byName[name]; ok {
			parts = append(parts, "pathParam(params."+field+")")
		} else {
			parts = append(parts, strconv.Quote(rest[i:i+j+1]))
		}
		rest = rest[i+j+1:]
	}
	if len(parts) == 0 {
		return `"/"`
	}
	return strings.Join(parts, " + ")
}

func firstParagraph(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "\n\n"); i >= 0 {
		s = s[:i]
	}
	return s
}

// fieldInfo describes how a struct field is held.
type fieldInfo struct {
	name string
	ref  ir.TypeRef
	form string // "value", "ptr", "opt"
}

func (g *gen) lookupField(objRef ir.TypeRef, wire string) (fieldInfo, bool) {
	r := g.resolve(objRef)
	if r.Kind != ir.RefNamed {
		return fieldInfo{}, false
	}
	t := g.types[r.Ref]
	if t == nil || t.Kind != ir.KindObject {
		return fieldInfo{}, false
	}
	for _, fl := range t.Fields {
		if fl.Name != wire {
			continue
		}
		typ, _ := g.fieldGo(t, fl, "")
		form := "value"
		switch {
		case strings.HasPrefix(typ, "Opt["):
			form = "opt"
		case strings.HasPrefix(typ, "*"):
			form = "ptr"
		}
		return fieldInfo{name: g.fieldNames[t.Name+"."+fl.Name], ref: fl.Type, form: form}, true
	}
	return fieldInfo{}, false
}

// readPath generates statements that read a dotted wire path from cur into dst. It returns false
// when the path does not resolve.
func (g *gen) readPath(b *strings.Builder, cur string, ref ir.TypeRef, segs []string, assign func(expr string, ref ir.TypeRef) string, depth int, indent string) bool {
	fi, ok := g.lookupField(ref, segs[0])
	if !ok {
		return false
	}
	v := fmt.Sprintf("v%d", depth)
	last := len(segs) == 1
	switch fi.form {
	case "ptr":
		fmt.Fprintf(b, "%sif %s := %s.%s; %s != nil {\n", indent, v, cur, fi.name, v)
		if last {
			b.WriteString(indent + "\t" + assign("*"+v, fi.ref) + "\n")
		} else if !g.readPath(b, v, fi.ref, segs[1:], assign, depth+1, indent+"\t") {
			return false
		}
		b.WriteString(indent + "}\n")
	case "opt":
		fmt.Fprintf(b, "%sif %s, ok := %s.%s.Get(); ok {\n", indent, v, cur, fi.name)
		if last {
			b.WriteString(indent + "\t" + assign(v, fi.ref) + "\n")
		} else if !g.readPath(b, v, fi.ref, segs[1:], assign, depth+1, indent+"\t") {
			return false
		}
		b.WriteString(indent + "}\n")
	default:
		if last {
			b.WriteString(indent + assign(cur+"."+fi.name, fi.ref) + "\n")
		} else if !g.readPath(b, cur+"."+fi.name, fi.ref, segs[1:], assign, depth+1, indent) {
			return false
		}
	}
	return true
}

// writePath generates statements that set a dotted wire path under cur (an addressable struct
// variable) to the string variable token, creating intermediate structs as needed.
func (g *gen) writePath(b *strings.Builder, cur string, ref ir.TypeRef, segs []string, depth int, indent string) bool {
	fi, ok := g.lookupField(ref, segs[0])
	if !ok {
		return false
	}
	target := cur + "." + fi.name
	if len(segs) == 1 {
		r := g.resolve(fi.ref)
		if r.Kind != ir.RefPrimitive || r.Primitive != "string" {
			if !(r.Kind == ir.RefNamed && g.types[r.Ref] != nil && g.types[r.Ref].Kind == ir.KindEnum) {
				return false
			}
		}
		conv := "token"
		if gt := goType(fi.ref, "models."); gt != "string" {
			conv = gt + "(token)"
		}
		switch fi.form {
		case "ptr":
			fmt.Fprintf(b, "%st := %s\n%s%s = &t\n", indent, conv, indent, target)
		case "opt":
			fmt.Fprintf(b, "%s%s = models.Some(%s)\n", indent, target, conv)
		default:
			fmt.Fprintf(b, "%s%s = %s\n", indent, target, conv)
		}
		return true
	}
	if g.valueObject(fi.ref) == "" {
		return false
	}
	gt := goType(fi.ref, "models.")
	v := fmt.Sprintf("v%d", depth)
	switch fi.form {
	case "ptr":
		fmt.Fprintf(b, "%svar %s %s\n%sif %s != nil {\n%s\t%s = *%s\n%s}\n", indent, v, gt, indent, target, indent, v, target, indent)
		if !g.writePath(b, v, fi.ref, segs[1:], depth+1, indent) {
			return false
		}
		fmt.Fprintf(b, "%s%s = &%s\n", indent, target, v)
	case "opt":
		fmt.Fprintf(b, "%s%s, _ := %s.Get()\n", indent, v, target)
		if !g.writePath(b, v, fi.ref, segs[1:], depth+1, indent) {
			return false
		}
		fmt.Fprintf(b, "%s%s = models.Some(%s)\n", indent, target, v)
	default:
		return g.writePath(b, target, fi.ref, segs[1:], depth+1, indent)
	}
	return true
}

func (g *gen) writePaginator(f *goFile, gr *group, op *ir.Operation, method, paramsType string, params []paramField, bodyType string, bodyPtr bool, ret string, used idents) {
	pg := op.Pagination
	name := used.unique(method + "All")
	skip := func(why string) {
		fmt.Fprintf(f, "// %s is not generated for %s: %s.\n\n", name, op.OperationID, why)
	}

	// Items: resolve the array element type.
	var itemsBuf strings.Builder
	var itemType string
	ok := g.readPath(&itemsBuf, "r", *op.Success, strings.Split(pg.ItemsField, "."), func(expr string, ref ir.TypeRef) string {
		r := g.resolve(ref)
		if r.Kind != ir.RefArray || r.Items == nil {
			return "INVALID"
		}
		itemType = goType(*r.Items, "models.")
		return "items = []" + itemType + "(" + expr + ")"
	}, 1, "\t\t")
	if !ok || itemType == "" {
		skip("items field " + strconv.Quote(pg.ItemsField) + " is not an array of the response")
		return
	}
	respPath := pg.ResponseField
	if pg.ResponseContainer != "" {
		respPath = pg.ResponseContainer + "." + respPath
	}
	var nextBuf strings.Builder
	ok = g.readPath(&nextBuf, "r", *op.Success, strings.Split(respPath, "."), func(expr string, ref ir.TypeRef) string {
		if goType(ref, "models.") == "string" {
			return "next = " + expr
		}
		return "next = string(" + expr + ")"
	}, 1, "\t\t")
	if !ok {
		skip("response field " + strconv.Quote(respPath) + " not found")
		return
	}

	// Request: a query/header parameter, or a path into the body.
	var setBuf strings.Builder
	var paramField *paramField
	for i := range params {
		if params[i].p.Name == pg.RequestParam && params[i].in != "path" {
			paramField = &params[i]
		}
	}
	switch {
	case paramField != nil:
		switch {
		case paramField.ptr && paramField.typ == "string":
			fmt.Fprintf(&setBuf, "\t\t\tp.%s = &token\n", paramField.field)
		case paramField.ptr:
			fmt.Fprintf(&setBuf, "\t\t\tt := %s(token)\n\t\t\tp.%s = &t\n", paramField.typ, paramField.field)
		case paramField.typ == "string":
			fmt.Fprintf(&setBuf, "\t\t\tp.%s = token\n", paramField.field)
		default:
			fmt.Fprintf(&setBuf, "\t\t\tp.%s = %s(token)\n", paramField.field, paramField.typ)
		}
	case bodyType != "" && bodyPtr:
		if !g.writePath(&setBuf, "b", op.RequestBody.Type, strings.Split(pg.RequestParam, "."), 1, "\t\t\t") {
			skip("request parameter " + strconv.Quote(pg.RequestParam) + " not found")
			return
		}
	default:
		skip("request parameter " + strconv.Quote(pg.RequestParam) + " not found")
		return
	}
	f.use("iter")
	f.use(g.importBase + "/models")

	args := []string{"ctx context.Context"}
	call := []string{"ctx"}
	if len(params) > 0 {
		args = append(args, "params *"+paramsType)
		call = append(call, "&p")
	}
	if bodyType != "" {
		bt := bodyType
		if bodyPtr {
			bt = "*" + bt
		}
		args = append(args, "body "+bt)
		if bodyPtr {
			call = append(call, "&b")
		} else {
			call = append(call, "body")
		}
	}
	f.WriteString(comment(fmt.Sprintf("%s iterates over the %s of every page of %s, following %s until the server stops returning one. A failed page yields its error and ends the iteration.", name, pg.ItemsField, method, respPath), ""))
	fmt.Fprintf(f, "func (s *%s) %s(%s) iter.Seq2[%s, error] {\n", gr.service, name, strings.Join(args, ", "), itemType)
	fmt.Fprintf(f, "\treturn paginate(ctx, func(ctx context.Context, token string) (%s, error) {\n", ret)
	if len(params) > 0 {
		fmt.Fprintf(f, "\t\tvar p %s\n\t\tif params != nil {\n\t\t\tp = *params\n\t\t}\n", paramsType)
	}
	if bodyType != "" && bodyPtr {
		fmt.Fprintf(f, "\t\tvar b %s\n\t\tif body != nil {\n\t\t\tb = *body\n\t\t}\n", bodyType)
	}
	fmt.Fprintf(f, "\t\tif token != \"\" {\n%s\t\t}\n", setBuf.String())
	fmt.Fprintf(f, "\t\treturn s.%s(%s)\n", method, strings.Join(call, ", "))
	fmt.Fprintf(f, "\t}, func(r %s) (items []%s, next string) {\n", ret, itemType)
	f.WriteString(itemsBuf.String())
	f.WriteString(nextBuf.String())
	f.WriteString("\t\treturn items, next\n\t})\n}\n\n")
}

const apiRuntimeSource = `// Request is one call to the Port OS API, built by a generated method.
type Request struct {
	// OperationID is the contract's operationId, e.g. "enumerateEndpoints".
	OperationID string
	// Method is the HTTP method.
	Method string
	// PathTemplate is the contract path, e.g. "/endpoints".
	PathTemplate string
	// Path is the escaped path with its parameters filled in.
	Path string
	// Query holds the query parameters, nil when there are none.
	Query url.Values
	// Header holds the operation's header parameters, nil when there are none.
	Header http.Header
	// Body is the request body to encode, nil when there is none.
	Body any
	// ContentType is the body media type: "application/json" or "application/x-www-form-urlencoded".
	ContentType string
	// Auth is false for operations the contract marks as needing no credentials.
	Auth bool
	// Idempotent is true for requests that are safe to retry.
	Idempotent bool
	// ResponseHeader is set by the Doer to the headers of the final response (ETag, Location, ...).
	ResponseHeader http.Header
}

// Doer sends a Request. It decodes a successful JSON response into out (when out is not nil)
// and returns an error for every non-2xx response.
type Doer interface {
	Do(ctx context.Context, req *Request, out any) error
}

// ErrMissingParameter is wrapped by the error a method returns when a required argument is empty.
var ErrMissingParameter = errors.New("portos: missing required parameter")

func missing(op, name string) error {
	return fmt.Errorf("%s: %w %q", op, ErrMissingParameter, name)
}

func pathParam(v any) string { return url.PathEscape(formatParam(v)) }

// formatParam renders a scalar parameter value as text.
func formatParam(v any) string {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.String:
		return rv.String()
	case reflect.Bool:
		return strconv.FormatBool(rv.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(rv.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(rv.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(rv.Float(), 'f', -1, 64)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// paramValues renders a parameter as one or more text values (slices give one per element).
func paramValues(v any) []string {
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() != reflect.Uint8 {
		out := make([]string, rv.Len())
		for i := range out {
			out[i] = formatParam(rv.Index(i).Interface())
		}
		return out
	}
	return []string{formatParam(v)}
}

func addQuery(q url.Values, name string, v any, explode bool) {
	vals := paramValues(v)
	if explode {
		for _, s := range vals {
			q.Add(name, s)
		}
		return
	}
	q.Set(name, strings.Join(vals, ","))
}

func setHeader(h http.Header, name string, v any) {
	h.Set(name, strings.Join(paramValues(v), ","))
}

// paginate yields the items of each page, fetching the next one while the server returns a
// new continuation token.
func paginate[R, T any](ctx context.Context, fetch func(context.Context, string) (R, error), page func(R) ([]T, string)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		token := ""
		seen := map[string]bool{}
		for {
			if err := ctx.Err(); err != nil {
				var zero T
				yield(zero, err)
				return
			}
			r, err := fetch(ctx, token)
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}
			items, next := page(r)
			for _, it := range items {
				if !yield(it, nil) {
					return
				}
			}
			if next == "" || seen[next] {
				return
			}
			seen[next] = true
			token = next
		}
	}
}
`
