package python

import (
	"fmt"
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

type pyParam struct {
	py, wire, where string // where: path | query | header | body
	required        bool
	annot           string
	doc             string
	explode         bool
}

type pyOp struct {
	op        *ir.Operation
	constName string
	method    string
	iterName  string
	params    []pyParam
	returns   string // return annotation (with _m. prefix)
	itemType  string // iterator item annotation
	tokenIn   string // "query" or "body" when paginated
}

type pyGroup struct {
	slug, attr, class, asyncClass, tag string
	ops                                []*pyOp
}

func (g *gen) groups() []*pyGroup {
	var groups []*pyGroup
	byslug := map[string]*pyGroup{}
	consts := uniquer{"OPERATIONS": true}
	attrs := uniquer{}
	methods := map[string]uniquer{}
	for i := range g.doc.Operations {
		op := &g.doc.Operations[i]
		grp := byslug[op.Group]
		if grp == nil {
			slug := op.Group
			if slug == "" {
				slug = "default"
			}
			p := pascal(slug)
			grp = &pyGroup{
				slug:       slug,
				attr:       attrs.take(safeIdent(snake(slug), nil)),
				class:      p + "Api",
				asyncClass: "Async" + p + "Api",
				tag:        op.Tag,
			}
			byslug[op.Group] = grp
			groups = append(groups, grp)
			methods[op.Group] = uniquer{"iter": true}
		}
		po := &pyOp{
			op:        op,
			constName: consts.take(upperSnake(op.OperationID)),
			method:    methods[op.Group].take(safeIdent(strings.TrimLeft(snake(op.OperationID), "_"), nil)),
		}
		if op.Pagination != nil {
			po.iterName = methods[op.Group].take("iter_" + po.method)
		}
		g.buildParams(po)
		grp.ops = append(grp.ops, po)
	}
	return groups
}

func (g *gen) buildParams(po *pyOp) {
	op := po.op
	u := uniquer{"self": true, "options": true}
	add := func(p ir.Param, where string) {
		annot := g.typeExpr(p.Type, "_m.", false)
		if where == "header" {
			annot = "str"
		}
		if where == "header" && strings.EqualFold(p.Name, "Idempotency-Key") {
			// The client sends a fresh key (reused across retries) when the caller gives none.
			p.Required = false
			p.Description = strings.TrimSpace("Optional: when omitted the client sends a fresh UUID, reused across retries of this call. " + p.Description)
		}
		if !p.Required && !strings.HasPrefix(annot, "_t.Optional[") && annot != "_t.Any" {
			annot = "_t.Optional[" + annot + "]"
		}
		po.params = append(po.params, pyParam{
			py:       u.take(safeIdent(strings.TrimLeft(snake(p.Name), "_"), nil)),
			wire:     p.Name,
			where:    where,
			required: p.Required,
			annot:    annot,
			doc:      p.Description,
			explode:  p.Explode,
		})
	}
	for _, p := range op.PathParams {
		add(p, "path")
	}
	if op.RequestBody != nil {
		annot := "_t.Union[" + g.typeExpr(op.RequestBody.Type, "_m.", false) + ", _t.Mapping[str, _t.Any]]"
		if !op.RequestBody.Required {
			annot = "_t.Optional[" + annot + "]"
		}
		po.params = append(po.params, pyParam{
			py: u.take("body"), wire: "", where: "body", required: op.RequestBody.Required, annot: annot,
			doc: "Request body (" + op.RequestBody.ContentType + "): a model or a mapping of wire names.",
		})
	}
	for _, p := range op.QueryParams {
		add(p, "query")
	}
	for _, p := range op.HeaderParams {
		add(p, "header")
	}
	po.returns = "None"
	if op.Success != nil {
		po.returns = g.typeExpr(*op.Success, "_m.", false)
	} else if ct := successContentType(op); ct != "" {
		po.returns = "str"
	}
	for _, r := range op.Responses {
		if r.Status == "304" && po.returns != "None" {
			// 304 Not Modified (a conditional GET) returns None.
			po.returns = "_t.Optional[" + po.returns + "]"
		}
	}
	if pg := op.Pagination; pg != nil {
		po.tokenIn = "body"
		for _, p := range op.QueryParams {
			if p.Name == pg.RequestParam {
				po.tokenIn = "query"
			}
		}
		po.itemType = "_t.Any"
		if op.Success != nil {
			if r, ok := g.fieldPath(*op.Success, pg.ItemsField); ok {
				r = g.resolve(r)
				if r.Kind == ir.RefArray && r.Items != nil {
					po.itemType = g.typeExpr(*r.Items, "_m.", false)
				}
			}
		}
	}
}

// successContentType returns the content type of the first 2xx response when it has a
// body that is not JSON (the operation then returns the body as text).
func successContentType(op *ir.Operation) string {
	for _, r := range op.Responses {
		if strings.HasPrefix(r.Status, "2") {
			if r.ContentType != "" && !strings.Contains(r.ContentType, "json") {
				return r.ContentType
			}
			return ""
		}
	}
	return ""
}

func (g *gen) operationsModule() []byte {
	groups := g.groups()
	var b strings.Builder
	b.WriteString(g.header("Port OS REST operations: one Operation spec per operationId, and sync and async group classes."))
	b.WriteString("\nimport functools as _functools\nimport typing as _t\n\n")
	fmt.Fprintf(&b, "from %s._generated import models as _m\n", g.pkg)
	fmt.Fprintf(&b, "from %s._operation import AsyncGroup as _AsyncGroup\n", g.pkg)
	fmt.Fprintf(&b, "from %s._operation import Operation as _Op\n", g.pkg)
	fmt.Fprintf(&b, "from %s._operation import Pagination as _Pg\n", g.pkg)
	fmt.Fprintf(&b, "from %s._operation import RequestOptions as _Options\n", g.pkg)
	fmt.Fprintf(&b, "from %s._operation import SyncGroup as _SyncGroup\n", g.pkg)

	// Specs.
	for _, grp := range groups {
		for _, po := range grp.ops {
			g.writeSpec(&b, grp, po)
		}
	}
	b.WriteString("\n\nOPERATIONS: _t.Final[_t.Mapping[str, _Op]] = {\n")
	for _, grp := range groups {
		for _, po := range grp.ops {
			fmt.Fprintf(&b, "    %s: %s,\n", pyStr(po.op.OperationID), po.constName)
		}
	}
	b.WriteString("}\n")

	for _, async := range []bool{false, true} {
		for _, grp := range groups {
			g.writeGroup(&b, grp, async)
		}
	}
	for _, async := range []bool{false, true} {
		cls, doc := "SyncGroups", "Mixin giving a sync client one attribute per operation group."
		if async {
			cls, doc = "AsyncGroups", "Mixin giving an async client one attribute per operation group."
		}
		fmt.Fprintf(&b, "\n\nclass %s:\n", cls)
		b.WriteString(docstring("    ", doc))
		for _, grp := range groups {
			c := grp.class
			if async {
				c = grp.asyncClass
			}
			fmt.Fprintf(&b, "\n    @_functools.cached_property\n    def %s(self) -> %s:\n", grp.attr, c)
			b.WriteString(docstring("        ", fmt.Sprintf("Operations tagged %q.", grp.tag)))
			fmt.Fprintf(&b, "        return %s(_t.cast(_t.Any, self))\n", c)
		}
	}
	return []byte(b.String())
}

func (g *gen) writeSpec(b *strings.Builder, grp *pyGroup, po *pyOp) {
	op := po.op
	fmt.Fprintf(b, "\n%s: _t.Final = _Op(\n", po.constName)
	fmt.Fprintf(b, "    operation_id=%s,\n", pyStr(op.OperationID))
	fmt.Fprintf(b, "    group=%s,\n", pyStr(grp.attr))
	fmt.Fprintf(b, "    method=%s,\n", pyStr(strings.ToUpper(op.HTTPMethod)))
	fmt.Fprintf(b, "    path=%s,\n", pyStr(op.Path))
	tuple := func(items []string) string {
		if len(items) == 0 {
			return "()"
		}
		return "(" + strings.Join(items, ", ") + ",)"
	}
	var path, query, header []string
	for _, p := range po.params {
		switch p.where {
		case "path":
			path = append(path, pyStr(p.wire))
		case "query":
			if p.explode {
				query = append(query, pyStr(p.wire))
			}
		case "header":
			header = append(header, pyStr(p.wire))
		}
	}
	fmt.Fprintf(b, "    path_params=%s,\n", tuple(path))
	fmt.Fprintf(b, "    exploded_query_params=%s,\n", tuple(query))
	fmt.Fprintf(b, "    header_params=%s,\n", tuple(header))
	if op.RequestBody != nil {
		fmt.Fprintf(b, "    body_content_type=%s,\n", pyStr(op.RequestBody.ContentType))
	}
	if op.Success != nil {
		fmt.Fprintf(b, "    success=%s,\n", pyStr(g.typeExpr(*op.Success, "", false)))
	} else if ct := successContentType(op); ct != "" {
		fmt.Fprintf(b, "    text_content_type=%s,\n", pyStr(ct))
	}
	fmt.Fprintf(b, "    idempotent=%s,\n", pyBool(op.Idempotent))
	fmt.Fprintf(b, "    auth=%s,\n", pyBool(op.Auth != "none"))
	if op.Deprecated {
		b.WriteString("    deprecated=True,\n")
	}
	if pg := op.Pagination; pg != nil {
		respField := pg.ResponseField
		if pg.ResponseContainer != "" {
			respField = pg.ResponseContainer + "." + pg.ResponseField
		}
		fmt.Fprintf(b, "    pagination=_Pg(\n        request_param=%s,\n        request_in=%s,\n        response_field=%s,\n        items_field=%s,\n",
			pyStr(pg.RequestParam), pyStr(po.tokenIn), pyStr(respField), pyStr(pg.ItemsField))
		if pg.PageSizeParam != "" {
			fmt.Fprintf(b, "        page_size_param=%s,\n", pyStr(pg.PageSizeParam))
		}
		b.WriteString("    ),\n")
	}
	b.WriteString(")\n")
}

func pyBool(v bool) string {
	if v {
		return "True"
	}
	return "False"
}

func (g *gen) opDoc(po *pyOp, iter bool) string {
	op := po.op
	var parts []string
	summary := strings.TrimSpace(op.Summary)
	desc := strings.TrimSpace(op.Description)
	if iter {
		parts = append(parts, fmt.Sprintf("Iterate over every item of every page of ``%s`` (follows %s).", po.method, op.Pagination.RequestParam))
	} else if summary != "" {
		parts = append(parts, summary)
	}
	if !iter && desc != "" && desc != summary {
		parts = append(parts, desc)
	}
	if !iter && summary == "" && desc == "" {
		parts = append(parts, fmt.Sprintf("Call %s %s.", op.HTTPMethod, op.Path))
	}
	if op.Deprecated {
		parts = append(parts, ".. deprecated:: This operation is deprecated in the API.")
	}
	parts = append(parts, fmt.Sprintf("Operation ``%s``: ``%s %s``.", op.OperationID, strings.ToUpper(op.HTTPMethod), op.Path))
	var args []string
	for _, p := range po.params {
		if iter && p.where == "query" && p.wire == op.Pagination.RequestParam {
			continue
		}
		d := strings.Join(strings.Fields(p.doc), " ")
		if d == "" {
			d = fmt.Sprintf("%s parameter ``%s``.", p.where, p.wire)
		}
		args = append(args, "    "+p.py+": "+d)
	}
	args = append(args, "    options: Per-request overrides (timeout, headers, retries).")
	parts = append(parts, "Args:\n"+strings.Join(args, "\n"))
	return strings.Join(parts, "\n\n")
}

func (g *gen) writeGroup(b *strings.Builder, grp *pyGroup, async bool) {
	cls, base := grp.class, "_SyncGroup"
	if async {
		cls, base = grp.asyncClass, "_AsyncGroup"
	}
	fmt.Fprintf(b, "\n\nclass %s(%s):\n", cls, base)
	kind := "Sync"
	if async {
		kind = "Async"
	}
	b.WriteString(docstring("    ", fmt.Sprintf("%s operations tagged %q.", kind, grp.tag)))
	var paginated []*pyOp
	for _, po := range grp.ops {
		g.writeMethod(b, po, async, false)
		if po.op.Pagination != nil {
			g.writeMethod(b, po, async, true)
			if strings.EqualFold(po.op.HTTPMethod, "GET") {
				paginated = append(paginated, po)
			}
		}
	}
	if len(paginated) == 1 {
		fmt.Fprintf(b, "\n    iter = %s\n", paginated[0].iterName)
		b.WriteString(docstring("    ", fmt.Sprintf("Alias of %s: this group's only paginated GET operation.", paginated[0].iterName)))
	}
}

func (g *gen) writeMethod(b *strings.Builder, po *pyOp, async, iter bool) {
	op := po.op
	name, ret := po.method, po.returns
	def := "def"
	if iter {
		name = po.iterName
		if async {
			ret = "_t.AsyncIterator[" + po.itemType + "]"
		} else {
			ret = "_t.Iterator[" + po.itemType + "]"
		}
	} else if async {
		def = "async def"
	}
	fmt.Fprintf(b, "\n    %s %s(\n        self,\n        *,\n", def, name)
	var params []pyParam
	for _, p := range po.params {
		if iter && p.where == "query" && p.wire == op.Pagination.RequestParam {
			continue
		}
		params = append(params, p)
	}
	// Required parameters first, for readability; all are keyword-only.
	for _, req := range []bool{true, false} {
		for _, p := range params {
			if p.required != req {
				continue
			}
			if req {
				fmt.Fprintf(b, "        %s: %s,\n", p.py, p.annot)
			} else {
				fmt.Fprintf(b, "        %s: %s = None,\n", p.py, p.annot)
			}
		}
	}
	b.WriteString("        options: _t.Optional[_Options] = None,\n")
	fmt.Fprintf(b, "    ) -> %s:\n", ret)
	b.WriteString(docstring("        ", g.opDoc(po, iter)))
	call := "self._call"
	switch {
	case iter:
		call = "self._paginate"
	case async:
		call = "await self._call"
	}
	fmt.Fprintf(b, "        return %s(\n            %s,\n", call, po.constName)
	for _, where := range []string{"path", "query", "header"} {
		var kv []string
		for _, p := range params {
			if p.where == where {
				kv = append(kv, fmt.Sprintf("%s: %s", pyStr(p.wire), p.py))
			}
		}
		if len(kv) == 0 {
			continue
		}
		kw := where
		if where == "header" {
			kw = "headers"
		}
		fmt.Fprintf(b, "            %s={\n", kw)
		for _, x := range kv {
			fmt.Fprintf(b, "                %s,\n", x)
		}
		b.WriteString("            },\n")
	}
	for _, p := range params {
		if p.where == "body" {
			fmt.Fprintf(b, "            body=%s,\n", p.py)
		}
	}
	b.WriteString("            options=options,\n        )\n")
}
