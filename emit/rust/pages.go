package rust

import (
	"strings"

	"github.com/portpowered/portos-sdkgen/ir"
)

// segment is one step of a field path inside a model.
type segment struct {
	ident string
	depth int // Option layers: 0, 1 or 2
	boxed bool
}

type pageInfo struct {
	resp      string // IR name of the response object type
	tokenPath []segment
	itemsPath []segment
	itemType  string
	// The continuation token goes into a query parameter (param != nil) or the body (bodyPath).
	param    *opParam
	bodyPath []segment
}

// pagination resolves an operation's Pagination against the models. It returns nil
// when the paths do not resolve; such operations get no pages method.
func (g *gen) pagination(op *ir.Operation) *pageInfo {
	pg := op.Pagination
	if pg == nil || op.Success == nil {
		return nil
	}
	succ := g.resolve(*op.Success)
	if succ.Kind != ir.RefNamed || g.types[succ.Ref].Kind != ir.KindObject {
		return nil
	}
	info := &pageInfo{resp: succ.Ref}
	var ok bool
	tokenField := pg.ResponseField
	if pg.ResponseContainer != "" {
		tokenField = pg.ResponseContainer + "." + pg.ResponseField
	}
	if info.tokenPath, _, ok = g.fieldPath(succ.Ref, tokenField); !ok {
		return nil
	}
	var items ir.TypeRef
	if info.itemsPath, items, ok = g.fieldPath(succ.Ref, pg.ItemsField); !ok {
		return nil
	}
	items = g.resolve(items)
	if items.Kind != ir.RefArray || items.Items == nil {
		return nil
	}
	info.itemType = g.rtype(*items.Items, "m::")
	for _, p := range opParams(op) {
		if p.in == "query" && p.p.Name == pg.RequestParam {
			p := p
			info.param = &p
			return info
		}
	}
	if op.RequestBody == nil {
		return nil
	}
	body := g.resolve(op.RequestBody.Type)
	if body.Kind != ir.RefNamed || g.types[body.Ref].Kind != ir.KindObject || !op.RequestBody.Required {
		return nil
	}
	if info.bodyPath, _, ok = g.fieldPath(body.Ref, pg.RequestParam); !ok {
		return nil
	}
	return info
}

// fieldPath finds a dotted wire path in an object type. A single name that is not a
// direct field is also looked up one object level down (nextToken in paginationContext).
func (g *gen) fieldPath(typ, path string) ([]segment, ir.TypeRef, bool) {
	if segs, r, ok := g.walkPath(typ, strings.Split(path, ".")); ok {
		return segs, r, true
	}
	if strings.Contains(path, ".") {
		return nil, ir.TypeRef{}, false
	}
	for _, f := range g.types[typ].Fields {
		r := g.resolve(f.Type)
		if r.Kind == ir.RefNamed && g.types[r.Ref].Kind == ir.KindObject {
			if segs, r, ok := g.walkPath(typ, []string{f.Name, path}); ok {
				return segs, r, true
			}
		}
	}
	return nil, ir.TypeRef{}, false
}

func (g *gen) walkPath(typ string, names []string) ([]segment, ir.TypeRef, bool) {
	var segs []segment
	var last ir.TypeRef
	for i, name := range names {
		t := g.types[typ]
		if t == nil || t.Kind != ir.KindObject {
			return nil, last, false
		}
		found := false
		for _, fi := range g.fields(t, "m::") {
			if fi.f.Name != name {
				continue
			}
			found = true
			segs = append(segs, segment{ident: fi.ident, depth: fi.depth, boxed: fi.boxed})
			last = fi.f.Type
			if i < len(names)-1 {
				r := g.resolve(fi.f.Type)
				if r.Kind != ir.RefNamed {
					return nil, last, false
				}
				typ = r.Ref
			}
			break
		}
		if !found {
			return nil, last, false
		}
	}
	return segs, last, true
}

func (g *gen) pagesMethod(w *writer, op *ir.Operation, method string, pg *pageInfo) {
	succ := g.successType(op)
	w.line(1, "/// Every page of [`Self::%s`], following the continuation token.", method)
	w.line(1, "///")
	w.line(1, "/// Call [`crate::Pages::next_page`] until it returns `None`, or collect with [`crate::Pages::all_items`].")
	args := []string{"&self"}
	ps := opParams(op)
	if len(ps) > 0 {
		args = append(args, "params: p::"+paramsName(op))
	}
	if op.RequestBody != nil {
		args = append(args, "body: "+g.rtype(op.RequestBody.Type, "m::"))
	}
	w.line(1, "pub fn %s_pages(%s) -> crate::Pages<impl AsyncFnMut(Option<String>) -> Result<%s, crate::Error> + 'a> {",
		strings.TrimPrefix(method, "r#"), strings.Join(args, ", "), succ)
	w.line(2, "let group = *self;")
	w.line(2, "crate::Pages::new(async move |token: Option<String>| {")
	var call []string
	if len(ps) > 0 {
		if pg.param != nil {
			w.line(3, "let mut params = params.clone();")
		}
		call = append(call, "&params")
	}
	if op.RequestBody != nil {
		if pg.param == nil {
			w.line(3, "let mut body = body.clone();")
		}
		call = append(call, "&body")
	}
	if pg.param != nil {
		w.line(3, "params.%s = %s;", pg.param.ident, tokenValue(g.paramDepth(pg.param.p)))
	} else {
		w.line(3, "%s = %s;", setPath("body", pg.bodyPath), tokenValue(pg.bodyPath[len(pg.bodyPath)-1].depth))
	}
	w.line(3, "group.%s(%s).await", method, strings.Join(call, ", "))
	w.line(2, "})")
	w.line(1, "}")
}

func (g *gen) paramDepth(p ir.Param) int {
	if p.Required && !p.Type.Nullable {
		return 0
	}
	return 1
}

func tokenValue(depth int) string {
	switch depth {
	case 0:
		return "token.unwrap_or_default()"
	case 2:
		return "token.map(Some)"
	}
	return "token"
}

// setPath renders an assignable place for a body path, creating optional parents.
func setPath(root string, segs []segment) string {
	var b strings.Builder
	b.WriteString(root)
	for i, s := range segs {
		b.WriteString("." + s.ident)
		if i == len(segs)-1 {
			break
		}
		for d := 0; d < s.depth; d++ {
			b.WriteString(".get_or_insert_with(Default::default)")
		}
	}
	return b.String()
}

// pageImpls implements crate::Page for each paginated response type (first operation wins).
func (g *gen) pageImpls(w *writer) {
	done := map[string]bool{}
	for i := range g.doc.Operations {
		op := &g.doc.Operations[i]
		pg := g.pagination(op)
		if pg == nil || done[pg.resp] {
			continue
		}
		done[pg.resp] = true
		w.line(0, "")
		w.line(0, "impl crate::Page for m::%s {", g.names[pg.resp])
		w.line(1, "type Item = %s;", pg.itemType)
		w.line(0, "")
		w.line(1, "fn next_token(&self) -> Option<&str> {")
		w.line(2, "let v = self;")
		for i, s := range pg.tokenPath {
			last := i == len(pg.tokenPath)-1
			switch {
			case last && s.depth == 0:
				w.line(2, "Some(v.%s.as_str())", s.ident)
			case last && s.depth == 1:
				w.line(2, "v.%s.as_deref()", s.ident)
			case last:
				w.line(2, "v.%s.as_ref()?.as_deref()", s.ident)
			case s.depth == 0:
				w.line(2, "let v = &v.%s;", s.ident)
			default:
				w.line(2, "let v = v.%s%s;", s.ident, strings.Repeat(".as_ref()?", s.depth))
			}
		}
		w.line(1, "}")
		w.line(0, "")
		w.line(1, "fn into_items(self) -> Vec<Self::Item> {")
		w.line(2, "let v = self;")
		for i, s := range pg.itemsPath {
			last := i == len(pg.itemsPath)-1
			switch {
			case last && s.depth == 0:
				w.line(2, "v.%s", s.ident)
			case last && s.depth == 1:
				w.line(2, "v.%s.unwrap_or_default()", s.ident)
			case last:
				w.line(2, "v.%s.flatten().unwrap_or_default()", s.ident)
			case s.depth == 0:
				w.line(2, "let v = v.%s;", s.ident)
			case s.depth == 1:
				w.line(2, "let Some(v) = v.%s else { return Vec::new() };", s.ident)
			default:
				w.line(2, "let Some(Some(v)) = v.%s else { return Vec::new() };", s.ident)
			}
			if !last && s.boxed {
				w.line(2, "let v = *v;")
			}
		}
		w.line(1, "}")
		w.line(0, "}")
	}
}
