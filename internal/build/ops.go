package build

import (
	"sort"
	"strconv"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

type rawOp struct {
	path, method string
	node         obj
	pathParams   []any // path-item level parameters
	id, tag      string
	group        string
	excluded     string // reason, "" when kept
}

// collectOperations lists every operation sorted by (group, operationId).
func (b *builder) collectOperations() []rawOp {
	paths := asObj(b.spec["paths"])
	var out []rawOp
	seen := map[string]bool{}
	for _, p := range sortedKeys(paths) {
		item := asObj(paths[p])
		for _, m := range httpMethods {
			op := asObj(item[m])
			if op == nil {
				continue
			}
			ro := rawOp{path: p, method: m, node: op, pathParams: asList(item["parameters"]), id: str(op, "operationId")}
			if ro.id == "" {
				b.fail("%s %s: missing operationId", strings.ToUpper(m), p)
				continue
			}
			if seen[ro.id] {
				b.fail("duplicate operationId %s", ro.id)
			}
			seen[ro.id] = true
			if tags := asList(op["tags"]); len(tags) > 0 {
				ro.tag, _ = tags[0].(string)
			}
			ro.group = lowerCamel(ro.tag)
			if ro.group == "" {
				ro.group = "default"
			}
			ro.excluded = exclusionReason(ro.id, ro.tag)
			out = append(out, ro)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].group != out[j].group {
			return out[i].group < out[j].group
		}
		return out[i].id < out[j].id
	})
	return out
}

// droppedComponents returns the component schemas reachable only from excluded operations.
// Capability message components (x-type message) are always kept: capability payloads use them.
func (b *builder) droppedComponents(ops []rawOp) map[string]bool {
	var keep, drop []any
	for _, ro := range ops {
		if ro.excluded != "" {
			drop = append(drop, ro.node, ro.pathParams)
		} else {
			keep = append(keep, ro.node, ro.pathParams)
		}
	}
	for _, k := range sortedKeys(b.schemas) {
		if str(asObj(b.schemas[k]), "x-type") == "message" {
			keep = append(keep, b.schemas[k])
		}
	}
	kept := b.closure(keep)
	out := map[string]bool{}
	for c := range b.closure(drop) {
		if !kept[c] {
			out[c] = true
		}
	}
	return out
}

// closure returns every component schema transitively referenced from roots.
func (b *builder) closure(roots []any) map[string]bool {
	seen := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, x := range t {
				if k == "$ref" {
					if s, ok := x.(string); ok {
						b.followRef(s, seen, walk)
					}
					continue
				}
				walk(x)
			}
		case []any:
			for _, x := range t {
				walk(x)
			}
		}
	}
	for _, r := range roots {
		walk(r)
	}
	return seen
}

func (b *builder) followRef(ref string, seen map[string]bool, walk func(any)) {
	if !strings.HasPrefix(ref, "#/components/") {
		return
	}
	segs := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
	if len(segs) < 3 {
		return
	}
	if segs[1] == "schemas" {
		c := unescapePtr(segs[2])
		if seen[c] {
			return
		}
		seen[c] = true
		walk(b.schemas[c])
		return
	}
	walk(asObj(asObj(b.spec["components"])[segs[1]])[unescapePtr(segs[2])])
}

// derefComponent follows "#/components/<kind>/<name>" for parameters, request bodies and
// responses. It returns the node and its pointer segments.
func (b *builder) derefComponent(n obj, ptr []string) (obj, []string) {
	for i := 0; i < 8; i++ {
		ref, ok := n["$ref"].(string)
		if !ok {
			return n, ptr
		}
		segs := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
		if len(segs) != 3 || segs[0] != "components" {
			b.fail("unsupported $ref %s", ref)
			return n, ptr
		}
		for j := range segs {
			segs[j] = unescapePtr(segs[j])
		}
		next := asObj(asObj(asObj(b.spec["components"])[segs[1]])[segs[2]])
		if next == nil {
			b.fail("dangling $ref %s", ref)
			return n, ptr
		}
		n, ptr = next, segs
	}
	return n, ptr
}

func pickContent(content obj) (string, obj) {
	if c := asObj(content["application/json"]); c != nil {
		return "application/json", c
	}
	for _, k := range sortedKeys(content) {
		if strings.HasSuffix(k, "+json") {
			return k, asObj(content[k])
		}
	}
	ks := sortedKeys(content)
	if len(ks) == 0 {
		return "", nil
	}
	return ks[0], asObj(content[ks[0]])
}

func isJSON(ct string) bool {
	return ct == "application/json" || strings.HasSuffix(ct, "+json")
}

func (b *builder) operation(ro rawOp) ir.Operation {
	op := ro.node
	opPtr := []string{"paths", ro.path, ro.method}
	base := pascal(ro.id)
	o := ir.Operation{
		OperationID: ro.id,
		Group:       ro.group,
		Tag:         ro.tag,
		HTTPMethod:  strings.ToUpper(ro.method),
		Path:        ro.path,
		Summary:     str(op, "summary"),
		Description: str(op, "description"),
		Deprecated:  op["deprecated"] == true,
		Responses:   []ir.Response{},
	}

	// Parameters: path-item level first, overridden by operation level (same name+in).
	type pin struct {
		node obj
		ptr  []string
	}
	var params []pin
	index := map[string]int{}
	add := func(list []any, ptr []string) {
		for i, p := range list {
			pn, pp := b.derefComponent(asObj(p), append(append([]string{}, ptr...), "parameters", strconv.Itoa(i)))
			key := str(pn, "in") + ":" + str(pn, "name")
			if j, ok := index[key]; ok {
				params[j] = pin{pn, pp}
				continue
			}
			index[key] = len(params)
			params = append(params, pin{pn, pp})
		}
	}
	add(ro.pathParams, []string{"paths", ro.path})
	add(asList(op["parameters"]), opPtr)
	for _, p := range params {
		name := str(p.node, "name")
		hint := base + pascal(name)
		if p.ptr[0] == "components" {
			hint = pascal(p.ptr[2])
		}
		schema := asObj(p.node["schema"])
		t := b.convert(schema, loc{d: b.oas, ptr: append(append([]string{}, p.ptr...), "schema"), hint: hint})
		in := str(p.node, "in")
		param := ir.Param{
			Name:        name,
			Description: str(p.node, "description"),
			Type:        t,
			Required:    p.node["required"] == true || in == "path",
			Deprecated:  p.node["deprecated"] == true,
		}
		if in == "query" && t.Kind == ir.RefArray {
			style := str(p.node, "style")
			param.Explode = (style == "" || style == "form") && p.node["explode"] != false
		}
		switch in {
		case "path":
			o.PathParams = append(o.PathParams, param)
		case "query":
			o.QueryParams = append(o.QueryParams, param)
		case "header":
			o.HeaderParams = append(o.HeaderParams, param)
			if strings.EqualFold(name, "Idempotency-Key") {
				o.Idempotent = true
			}
		}
	}
	switch o.HTTPMethod {
	case "GET", "HEAD", "PUT", "DELETE":
		o.Idempotent = true
	}

	// Request body.
	if rbRaw := asObj(op["requestBody"]); rbRaw != nil {
		rb, rbPtr := b.derefComponent(rbRaw, append(append([]string{}, opPtr...), "requestBody"))
		ct, c := pickContent(asObj(rb["content"]))
		if c != nil {
			t := b.convert(asObj(c["schema"]), loc{d: b.oas, ptr: append(append([]string{}, rbPtr...), "content", ct, "schema"), hint: base + "Request"})
			o.RequestBody = &ir.Body{ContentType: ct, Type: t, Required: rb["required"] == true}
		}
	}

	// Responses, sorted by status.
	resps := asObj(op["responses"])
	statuses := sortedKeys(resps)
	firstOK := ""
	for _, st := range statuses {
		if strings.HasPrefix(st, "2") {
			firstOK = st
			break
		}
	}
	for _, st := range statuses {
		r, rPtr := b.derefComponent(asObj(resps[st]), append(append([]string{}, opPtr...), "responses", st))
		resp := ir.Response{Status: st, Description: str(r, "description")}
		ct, c := pickContent(asObj(r["content"]))
		if c != nil {
			resp.ContentType = ct
			hint := base + pascal(st) + "Response"
			if st == firstOK {
				hint = base + "Response"
			}
			if sch := asObj(c["schema"]); sch != nil {
				t := b.convert(sch, loc{d: b.oas, ptr: append(append([]string{}, rPtr...), "content", ct, "schema"), hint: hint})
				resp.Type = &t
			}
		}
		if st == firstOK && resp.Type != nil && isJSON(ct) {
			t := *resp.Type
			o.Success = &t
		}
		o.Responses = append(o.Responses, resp)
	}

	// Security: "none" when any requirement is empty (anonymous allowed).
	sec, hasSec := op["security"]
	if !hasSec {
		sec = b.spec["security"]
	}
	reqs := asList(sec)
	o.Auth = "bearer"
	if len(reqs) == 0 {
		o.Auth = "none"
	}
	scopes := map[string]bool{}
	for _, r := range reqs {
		ro := asObj(r)
		if len(ro) == 0 {
			o.Auth = "none"
		}
		for _, s := range asList(ro["oauth2"]) {
			if ss, ok := s.(string); ok {
				scopes[ss] = true
			}
		}
	}
	for s := range scopes {
		o.Scopes = append(o.Scopes, s)
	}
	sort.Strings(o.Scopes)
	return o
}

// pagination detects nextToken paging: a nextToken query parameter, and a success object
// with a nextToken field (top-level, or inside exactly one object field such as
// paginationContext) plus exactly one items array other than "errors".
func pagination(o *ir.Operation, types map[string]*ir.Type) *ir.Pagination {
	hasNext, hasMax := false, false
	for _, p := range o.QueryParams {
		switch p.Name {
		case "nextToken":
			hasNext = true
		case "maxResults":
			hasMax = true
		}
	}
	if !hasNext || o.Success == nil || o.Success.Kind != ir.RefNamed {
		return nil
	}
	t := resolveAlias(types, o.Success.Ref)
	if t == nil || t.Kind != ir.KindObject {
		return nil
	}
	hasNextField := false
	var containers, arrays []string
	for _, f := range t.Fields {
		if f.Name == "nextToken" {
			hasNextField = true
		}
		if isArray(types, f.Type) && f.Name != "errors" {
			arrays = append(arrays, f.Name)
		}
		if f.Type.Kind == ir.RefNamed {
			if c := resolveAlias(types, f.Type.Ref); c != nil && c.Kind == ir.KindObject {
				for _, cf := range c.Fields {
					if cf.Name == "nextToken" {
						containers = append(containers, f.Name)
					}
				}
			}
		}
	}
	if len(arrays) != 1 {
		return nil
	}
	p := &ir.Pagination{RequestParam: "nextToken", ResponseField: "nextToken", ItemsField: arrays[0]}
	switch {
	case hasNextField:
	case len(containers) == 1:
		p.ResponseContainer = containers[0]
	default:
		return nil
	}
	if hasMax {
		p.PageSizeParam = "maxResults"
	}
	return p
}

func resolveAlias(types map[string]*ir.Type, name string) *ir.Type {
	for i := 0; i < 16; i++ {
		t := types[name]
		if t == nil || t.Kind != ir.KindAlias || t.Target == nil || t.Target.Kind != ir.RefNamed {
			return t
		}
		name = t.Target.Ref
	}
	return nil
}

func isArray(types map[string]*ir.Type, r ir.TypeRef) bool {
	if r.Kind == ir.RefArray {
		return true
	}
	if r.Kind != ir.RefNamed {
		return false
	}
	t := resolveAlias(types, r.Ref)
	return t != nil && t.Kind == ir.KindAlias && t.Target != nil && t.Target.Kind == ir.RefArray
}
