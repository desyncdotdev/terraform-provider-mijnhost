package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/catalog"
)

// resources finds the groups of operations that together manage one thing
// and turns each into a resource. A group only becomes a resource when the
// spec says everything the provider needs: which item a create made, and
// what a read returns. A group that falls short gets the reason in the
// coverage list instead.
func (g *generator) resources(cfg config) ([]catalog.Resource, error) {
	g.quiet = true
	defer func() { g.quiet = false }()

	var out []catalog.Resource
	seen := map[string]string{}
	for _, p := range sortedKeys(g.paths) {
		isItem := strings.HasSuffix(p, "}")
		type attempt struct {
			build func(string) (*catalog.Resource, string)
			ops   []string // the operations that would be the resource
		}
		var attempts []attempt
		switch {
		case isItem && g.has(p, "delete") && g.has(parent(p), "post"):
			attempts = append(attempts, attempt{g.item, []string{"post " + parent(p), "put " + p, "patch " + p, "delete " + p}})
		case g.has(p, "get") && (g.has(p, "put") || g.has(p, "patch")) && (isItem || !g.has(p, "post")):
			attempts = append(attempts, attempt{g.settings, []string{"put " + p, "patch " + p}})
		}
		if !isItem && g.has(p, "get") && g.has(p, "post") && g.has(p, "delete") {
			attempts = append(attempts, attempt{g.entry, []string{"post " + p, "patch " + p, "delete " + p}})
		}
		for _, a := range attempts {
			why, skip := cfg.Skip[p]
			var r *catalog.Resource
			if !skip {
				r, why = a.build(p)
			}
			if r == nil {
				for _, key := range a.ops {
					if op := g.ops[key]; op != nil && op.resource == "" {
						op.skipped = why
					}
				}
				continue
			}
			if other, dup := seen[r.Name]; dup {
				return nil, fmt.Errorf("%s and %s would both be the resource %s", other, p, r.Name)
			}
			seen[r.Name] = p
			for attr, rules := range cfg.Rules[r.Name] {
				found := false
				for i := range r.Attributes {
					if r.Attributes[i].Name == attr {
						r.Attributes[i].Rules, found = rules, true
					}
				}
				if !found {
					return nil, fmt.Errorf("config.json: rules for %s.%s, which is not an attribute", r.Name, attr)
				}
			}
			for _, op := range []*catalog.Operation{r.Create, r.Read, r.Update, r.Delete} {
				if op != nil {
					o := g.ops[strings.ToLower(op.Method)+" "+op.Path]
					op.ID = o.id
					if op.Method != "GET" {
						o.resource, o.skipped = r.Name, ""
					}
				}
			}
			out = append(out, *r)
		}
	}
	for name := range cfg.Rules {
		if _, ok := seen[name]; !ok {
			return nil, fmt.Errorf("config.json: rules for %s, which is not a resource", name)
		}
	}
	for p := range cfg.Skip {
		if _, ok := g.paths[p]; !ok {
			return nil, fmt.Errorf("config.json: skip names %s, which is not in the spec", p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// settings is a thing that is read and written at one path.
func (g *generator) settings(p string) (*catalog.Resource, string) {
	method := "put"
	if !g.has(p, method) {
		method = "patch"
	}
	write := g.requestBody(p, method)
	if len(props(write)) == 0 {
		return nil, fmt.Sprintf("%s %s has no described fields to write", strings.ToUpper(method), p)
	}
	data := g.answerData(p, "get")
	if data == nil {
		return nil, fmt.Sprintf("GET %s has no description of the answer", p)
	}
	schema, where := g.unwrap(data)

	b := g.builder(p, "get", true)
	fill := b.write(write, true, true, true)
	b.read(schema, false)
	if !b.reads() {
		return nil, fmt.Sprintf("GET %s does not describe what it returns", p)
	}
	r := &catalog.Resource{
		Name:       dataSourceName(p),
		Kind:       catalog.Settings,
		Params:     b.params,
		Attributes: b.attributes(),
		Read:       &catalog.Operation{Method: "GET", Path: p, Answer: where},
		Update:     &catalog.Operation{Method: strings.ToUpper(method), Path: p, Params: fill},
	}
	// A DELETE on settings takes them away again, as the custom domain of a
	// project. A DELETE on an item cancels a product, which a destroy
	// never does.
	if !strings.HasSuffix(p, "}") && g.has(p, "delete") && g.requestBody(p, "delete") == nil && len(g.requiredQuery(p, "delete")) == 0 {
		r.Delete = &catalog.Operation{Method: "DELETE", Path: p}
	}
	r.Description = g.describe(r, "put "+p, "patch "+p)
	return r, ""
}

// item is a thing in a collection, with a path of its own.
func (g *generator) item(p string) (*catalog.Resource, string) {
	coll := parent(p)
	idParam := strings.Trim(p[strings.LastIndex(p, "/")+1:], "{}")
	keys := []string{idParam}
	if strings.HasSuffix(idParam, "_id") {
		keys = append(keys, "id")
	}

	b := g.builder(p, "delete", false)
	var id *catalog.ID
	for i, in := range b.params {
		if in.Param == idParam {
			id = &catalog.ID{Name: in.Name, Param: in.Param, Type: in.Type}
			b.params = append(b.params[:i], b.params[i+1:]...)
			break
		}
	}
	if id == nil {
		return nil, fmt.Sprintf("%s has no parameter %s", p, idParam)
	}

	// Which item did the create make? When the request names the item itself,
	// that field stays an attribute even when the answer repeats it. Otherwise
	// the answer says which item was made, in data or in a field of data named
	// after the item, such as app for /apps. A task in the answer is no item:
	// the item is then made later.
	create := g.requestBody(coll, "post")
	answer := g.answerData(coll, "post")
	var made map[string]any
	if _, named := props(create)[idParam]; named {
		// The field of the request that names the item is an attribute.
		delete(b.paramNames, id.Name)
		delete(b.paramKeys, id.Param)
	} else {
		if key := g.scalarKey(answer, keys); key != "" {
			id.Answer, made = []string{"data", key}, answer
		} else {
			named := []string{singularize(snake(coll[strings.LastIndex(coll, "/")+1:]))}
			if _, where := g.unwrap(g.answerData(p, "get")); len(where) == 2 {
				named = append(named, where[1])
			}
			for _, k := range named {
				inner := g.resolve(props(answer)[k])
				if key := g.scalarKey(inner, keys); key != "" && made == nil {
					id.Answer, made = []string{"data", k, key}, inner
				}
			}
		}
		if id.Answer == nil {
			return nil, fmt.Sprintf("the answer of POST %s does not say which item was made", coll)
		}
	}

	read := &catalog.Operation{Method: "GET"}
	var schema map[string]any
	switch {
	case g.has(p, "get"):
		data := g.answerData(p, "get")
		if data == nil {
			return nil, fmt.Sprintf("GET %s has no description of the answer", p)
		}
		schema, read.Answer = g.unwrap(data)
		read.Path = p
	case g.has(coll, "get"):
		var why string
		if schema, read.List, why = g.list(coll, keys); why != "" {
			return nil, why
		}
		id.Key = g.scalarKey(schema, keys)
		if id.Key == "" {
			return nil, fmt.Sprintf("the items of GET %s have no %s, so the item cannot be found", coll, idParam)
		}
		read.Path = coll
	default:
		return nil, "there is no operation that reads the item"
	}

	b.write(create, true, false, false)
	r := &catalog.Resource{
		Kind:   catalog.Item,
		Name:   dataSourceName(p),
		ID:     id,
		Create: &catalog.Operation{Method: "POST", Path: coll},
		Read:   read,
		Delete: &catalog.Operation{Method: "DELETE", Path: p},
	}
	for _, m := range []string{"put", "patch"} {
		if body := g.requestBody(p, m); len(props(body)) > 0 {
			b.write(body, false, true, false)
			r.Update = &catalog.Operation{Method: strings.ToUpper(m), Path: p}
			break
		}
	}
	b.read(schema, false)
	if made != nil {
		b.read(made, true)
	}
	// The attribute that names the item cannot change. An update that has
	// nothing else to send is no update.
	if a := b.attrs[id.Name]; a != nil && id.Answer == nil {
		a.Update = false
	}
	updates := false
	for _, a := range b.attrs {
		updates = updates || a.Update
	}
	if !updates {
		r.Update = nil
	}
	r.Params, r.Attributes = b.params, b.attributes()
	r.Description = g.describe(r, "post "+coll)
	return r, ""
}

// entry is a thing in a collection without a path of its own: the request
// says which entry is meant.
func (g *generator) entry(p string) (*catalog.Resource, string) {
	schema, list, why := g.list(p, nil)
	if why != "" {
		return nil, why
	}
	create, wrap := g.unwrapBody(g.requestBody(p, "post"))
	if len(props(create)) == 0 {
		return nil, fmt.Sprintf("POST %s has no described fields", p)
	}

	// The fields of the DELETE say which entry is meant.
	del := &catalog.Operation{Method: "DELETE", Path: p, Wrap: wrap}
	var identity []string
	if body, w := g.unwrapBody(g.requestBody(p, "delete")); body != nil {
		if w != wrap {
			return nil, fmt.Sprintf("DELETE %s names the entry in another way than POST does", p)
		}
		identity = sortedKeys(props(body))
	} else {
		identity, del.Query, del.Wrap = g.requiredQuery(p, "delete"), true, ""
	}
	if len(identity) == 0 {
		return nil, fmt.Sprintf("DELETE %s does not say which entry it deletes", p)
	}
	for _, k := range identity {
		if _, ok := props(create)[k]; !ok {
			return nil, fmt.Sprintf("DELETE %s names the entry by %s, which POST does not send", p, k)
		}
		if _, ok := props(schema)[k]; !ok {
			return nil, fmt.Sprintf("DELETE %s names the entry by %s, which the entries of GET do not have", p, k)
		}
	}

	b := g.builder(p, "get", false)
	b.write(create, true, false, false)
	name := dataSourceName(p) + "_" + snake(wrap)
	if wrap == "" {
		words := strings.Split(dataSourceName(p), "_")
		words[len(words)-1] = singularize(words[len(words)-1])
		name = strings.Join(words, "_")
	}
	r := &catalog.Resource{
		Kind:   catalog.Entry,
		Name:   name,
		Create: &catalog.Operation{Method: "POST", Path: p, Wrap: wrap},
		Read:   &catalog.Operation{Method: "GET", Path: p, List: list},
		Delete: del,
	}
	// An update is a PATCH or PUT that names the entry the same way. A PUT
	// that replaces the whole list is none.
	for _, m := range []string{"patch", "put"} {
		body, w := g.unwrapBody(g.requestBody(p, m))
		if body == nil || w != wrap {
			continue
		}
		names := true
		for _, k := range identity {
			if _, ok := props(body)[k]; !ok {
				names = false
			}
		}
		if names {
			b.write(body, false, true, false)
			r.Update = &catalog.Operation{Method: strings.ToUpper(m), Path: p, Wrap: wrap}
			break
		}
	}
	b.read(schema, false)
	for _, k := range identity {
		a := b.attrs[b.byKey[k]]
		if a == nil {
			return nil, fmt.Sprintf("DELETE %s names the entry by %s, which is also a parameter", p, k)
		}
		a.Identity = true
	}
	r.Params, r.Attributes = b.params, b.attributes()
	r.Description = g.describe(r, "post "+p)
	return r, ""
}

// builder collects the attributes of a resource from its requests and
// answers.
type builder struct {
	g          *generator
	params     []catalog.Input
	paramNames map[string]bool // attribute names of the parameters
	paramKeys  map[string]bool // names of the parameters in the API
	attrs      map[string]*catalog.Attribute
	byKey      map[string]string // name in the API -> attribute name
}

// builder starts with the parameters in path p, and for settings the
// required query parameters of the read. method names an operation of p
// that lists them.
func (g *generator) builder(p, method string, query bool) *builder {
	b := &builder{g: g, paramNames: map[string]bool{}, paramKeys: map[string]bool{}, attrs: map[string]*catalog.Attribute{}, byKey: map[string]string{}}
	item, _ := g.paths[p].(map[string]any)
	op, _ := item[method].(map[string]any)
	for _, in := range g.inputs(p, item, op) {
		if in.In == "path" || (query && in.Required) {
			in.Echo, in.Required = "", true
			b.params = append(b.params, in)
			b.paramNames[in.Name], b.paramKeys[in.Param] = true, true
		}
	}
	return b
}

// write adds the fields of a request. It returns the fields that take the
// value of a parameter with the same name. keepRequired says that a field
// the request needs is needed in the configuration too: that holds for a
// create, and for settings, which are written in full.
func (b *builder) write(schema map[string]any, create, update, settings bool) (fill []string) {
	b.g.request = true
	fields := b.g.fields(schema, "")
	b.g.request = false
	for _, f := range fields {
		f.Name, f.Const = rename(f.Name), nil
		switch {
		case b.paramKeys[f.Key]:
			fill = append(fill, f.Key)
			continue
		case b.paramNames[f.Name]:
			continue
		case update && !create && strings.HasPrefix(f.Key, "old_"):
			if name, ok := b.byKey[strings.TrimPrefix(f.Key, "old_")]; ok {
				b.attrs[name].Previous = f.Key
			}
			continue
		}
		a, have := b.attrs[f.Name]
		if !have {
			f.Required = f.Required && (create || settings)
			a = &catalog.Attribute{Field: f}
			b.attrs[f.Name], b.byKey[f.Key] = a, f.Name
		} else if !compatible(&a.Node, &f.Node) || !compatible(&f.Node, &a.Node) {
			// An update that takes some of the fields of an object, as the
			// update of a contact does not take the name: the others
			// cannot change.
			if a.Type != catalog.Object || !compatible(&f.Node, &a.Node) {
				continue
			}
			takes := map[string]bool{}
			for _, sub := range f.Fields {
				takes[sub.Key] = true
			}
			for _, sub := range a.Fields {
				if !takes[sub.Key] && sub.Const == nil {
					a.UpdateOmits = append(a.UpdateOmits, sub.Key)
				}
			}
		}
		a.Create = a.Create || create
		a.Update = a.Update || update
	}
	return fill
}

// read adds the fields of an answer. A field that is also written is read
// back when both have the same shape; otherwise the attribute is only
// written. created is set for the answer of a create.
func (b *builder) read(schema map[string]any, created bool) {
	for _, f := range b.g.fields(schema, "") {
		f.Name = rename(f.Name)
		if b.paramNames[f.Name] || b.paramKeys[f.Key] {
			continue
		}
		a, have := b.attrs[f.Name]
		switch {
		case !have:
			b.attrs[f.Name], b.byKey[f.Key] = &catalog.Attribute{Field: f, Read: !created, Created: created}, f.Name
		case created:
		case (a.Create || a.Update) && compatible(&a.Node, &f.Node):
			a.Read = true
		}
	}
}

// reads reports whether a read tells anything: an attribute of a described
// type that is read.
func (b *builder) reads() bool {
	for _, a := range b.attrs {
		if a.Read && a.Type != catalog.JSON {
			return true
		}
	}
	return false
}

func (b *builder) attributes() []catalog.Attribute {
	out := []catalog.Attribute{}
	for _, name := range sortedKeys(b.attrs) {
		out = append(out, *b.attrs[name])
	}
	return out
}

// compatible reports whether a value that is read as r can be compared
// with a value that is written as w: the same type, and for an object every
// field that is written.
func compatible(w, r *catalog.Node) bool {
	if w.Type != r.Type {
		return false
	}
	switch w.Type {
	case catalog.List, catalog.Map:
		return compatible(w.Elem, r.Elem)
	case catalog.Object:
		have := map[string]*catalog.Node{}
		for i := range r.Fields {
			have[r.Fields[i].Key] = &r.Fields[i].Node
		}
		for i := range w.Fields {
			if w.Fields[i].Const != nil {
				continue
			}
			other, ok := have[w.Fields[i].Key]
			if !ok || !compatible(&w.Fields[i].Node, other) {
				return false
			}
		}
	}
	return true
}

func (g *generator) describe(r *catalog.Resource, summaries ...string) string {
	summary := ""
	for _, key := range summaries {
		if op := g.ops[key]; op != nil && summary == "" {
			summary = strings.TrimSpace(op.summary)
		}
	}
	if summary == "" {
		summary = "Manages " + r.Read.Path
	}
	if !strings.HasSuffix(summary, ".") {
		summary += "."
	}
	var calls []string
	for _, op := range []*catalog.Operation{r.Create, r.Read, r.Update, r.Delete} {
		if op != nil {
			calls = append(calls, fmt.Sprintf("`%s %s`", op.Method, op.Path))
		}
	}
	text := summary + "\n\nBuilt from the API description: uses " + strings.Join(calls, ", ") + "."
	if r.Kind == catalog.Settings {
		text += " This exists already: creating the resource starts managing it."
		if r.Delete == nil {
			text += " Destroying the resource only stops managing it."
		}
	}
	var id []string
	for _, in := range r.Params {
		id = append(id, in.Name)
	}
	if r.ID != nil {
		id = append(id, r.ID.Name)
	}
	for _, a := range r.Attributes {
		if a.Identity {
			id = append(id, a.Name)
		}
	}
	return text + "\n\nImport it with `" + strings.Join(id, "/") + "`."
}

func parent(p string) string {
	return p[:strings.LastIndex(p, "/")]
}

func (g *generator) raw(p, method string) map[string]any {
	item, _ := g.paths[p].(map[string]any)
	op, _ := item[method].(map[string]any)
	return op
}

func (g *generator) has(p, method string) bool {
	return g.raw(p, method) != nil
}

// requestBody returns the JSON schema of the request of an operation, or
// nil when it has none.
func (g *generator) requestBody(p, method string) map[string]any {
	body := g.resolve(g.raw(p, method)["requestBody"])
	content, _ := body["content"].(map[string]any)
	media, _ := content["application/json"].(map[string]any)
	schema := g.resolve(media["schema"])
	if len(schema) == 0 {
		return nil
	}
	return schema
}

// answerData returns the schema of data in the answer of an operation, or
// nil when the spec does not describe it.
func (g *generator) answerData(p, method string) map[string]any {
	op := g.raw(p, method)
	if op == nil {
		return nil
	}
	schema, _ := g.answer(op)
	data := g.resolve(props(schema)["data"])
	if len(data) == 0 {
		return nil
	}
	return data
}

func (g *generator) requiredQuery(p, method string) []string {
	var out []string
	item, _ := g.paths[p].(map[string]any)
	for _, in := range g.inputs(p, item, g.raw(p, method)) {
		if in.In == "query" && in.Required {
			out = append(out, in.Param)
		}
	}
	sort.Strings(out)
	return out
}

func props(schema map[string]any) map[string]any {
	p, _ := schema["properties"].(map[string]any)
	return p
}

// unwrap looks into data. When data is {"app": {...}}, one object with
// described fields, the thing is in there.
func (g *generator) unwrap(data map[string]any) (schema map[string]any, where []string) {
	if keys := sortedKeys(props(data)); len(keys) == 1 {
		if inner := g.resolve(props(data)[keys[0]]); len(props(inner)) > 0 {
			return inner, []string{"data", keys[0]}
		}
	}
	return data, []string{"data"}
}

// unwrapBody does the same for a request such as {"record": {...}}.
func (g *generator) unwrapBody(body map[string]any) (schema map[string]any, wrap string) {
	if keys := sortedKeys(props(body)); len(keys) == 1 {
		if inner := g.resolve(props(body)[keys[0]]); len(props(inner)) > 0 {
			return inner, keys[0]
		}
	}
	return body, ""
}

// list finds the list of described things in the answer of GET p, and
// returns the schema of one of them. With keys, the things must have one of
// those fields.
func (g *generator) list(p string, keys []string) (item map[string]any, where []string, why string) {
	data := g.answerData(p, "get")
	if data == nil {
		return nil, nil, fmt.Sprintf("GET %s has no description of the answer", p)
	}
	fits := func(raw any) map[string]any {
		s := g.resolve(raw)
		if str(s["type"]) != "array" {
			return nil
		}
		it := g.resolve(s["items"])
		if len(props(it)) == 0 || (keys != nil && g.scalarKey(it, keys) == "") {
			return nil
		}
		return it
	}
	if it := fits(data); it != nil {
		return it, []string{"data"}, ""
	}
	var found []string
	for _, k := range sortedKeys(props(data)) {
		if fits(props(data)[k]) != nil {
			found = append(found, k)
		}
	}
	if len(found) > 1 {
		// Several lists: the one named after the path, as floating_ips for
		// /vps/floating-ips.
		last := snake(p[strings.LastIndex(p, "/")+1:])
		for _, k := range found {
			if snake(k) == last {
				found = []string{k}
			}
		}
	}
	if len(found) != 1 {
		return nil, nil, fmt.Sprintf("GET %s does not describe its items, so one cannot be found in it", p)
	}
	return fits(props(data)[found[0]]), []string{"data", found[0]}, ""
}

// scalarKey returns the first of keys that is a field of schema with a
// simple value, as an id is.
func (g *generator) scalarKey(schema map[string]any, keys []string) string {
	for _, k := range keys {
		switch str(g.resolve(props(schema)[k])["type"]) {
		case "string", "integer":
			return k
		}
	}
	return ""
}
