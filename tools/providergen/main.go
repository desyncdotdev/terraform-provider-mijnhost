// Command providergen turns spec/mijnhost.json into the catalog of
// resources and data sources the provider serves, so the provider follows
// the API without hand-written code.
//
//	go run ./tools/providergen
//
// Every GET operation is a data source. Operations that together manage one
// thing are a resource; resources.go says which ones.
//
// It writes three files:
//
//   - internal/provider/catalog.gen.json: the resources and data sources
//     with their attributes.
//   - spec/coverage.md: what each operation of the API is in the provider.
//   - spec/feedback.md: where the API description is incomplete or wrong.
//
// config.json next to this file holds what cannot be read from the spec.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/catalog"
)

func main() {
	log.SetFlags(0)
	specPath := flag.String("spec", "spec/mijnhost.json", "the API description to read")
	configPath := flag.String("config", "tools/providergen/config.json", "what cannot be read from the spec")
	out := flag.String("out", "internal/provider/catalog.gen.json", "where to write the catalog")
	coverage := flag.String("coverage", "spec/coverage.md", "where to write the coverage list")
	feedback := flag.String("feedback", "spec/feedback.md", "where to write the feedback on the spec")
	prune := flag.Bool("prune", false, "drop entries from config.json that no longer match the spec")
	flag.Parse()

	if err := run(*specPath, *configPath, *out, *coverage, *feedback, *prune); err != nil {
		log.Fatal(err)
	}
}

func run(specPath, configPath, out, coverage, feedback string, prune bool) error {
	var spec map[string]any
	if err := readJSON(specPath, &spec); err != nil {
		return err
	}
	var cfg config
	if err := readJSON(configPath, &cfg); err != nil {
		return err
	}
	if prune {
		var changed bool
		var err error
		cfg, changed, err = pruneConfig(spec, cfg)
		if err != nil {
			return err
		}
		if changed {
			if err := writeJSON(configPath, cfg); err != nil {
				return err
			}
		}
	}
	res, err := generate(spec, cfg)
	if err != nil {
		return err
	}
	if err := writeJSON(out, res.catalog); err != nil {
		return err
	}
	if err := os.WriteFile(coverage, []byte(res.coverage()), 0o644); err != nil {
		return err
	}
	return os.WriteFile(feedback, []byte(res.feedback(cfg)), 0o644)
}

func writeJSON(path string, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

// pruneConfig drops entries from cfg that no longer match spec, returning the
// pruned config and whether anything changed.
func pruneConfig(spec map[string]any, cfg config) (config, bool, error) {
	paths, _ := spec["paths"].(map[string]any)
	changed := false

	skip := map[string]string{}
	for p, why := range cfg.Skip {
		if _, ok := paths[p]; ok {
			skip[p] = why
		} else {
			changed = true
		}
	}

	res, err := generate(spec, config{Skip: skip})
	if err != nil {
		return cfg, false, err
	}

	byID := map[string]*operation{}
	for _, op := range res.ops {
		byID[op.id] = op
	}
	g := &generator{spec: spec, paths: paths}
	wrong := []wrongType{}
	for _, w := range cfg.WrongTypes {
		op, ok := byID[w.Operation]
		if !ok {
			changed = true
			continue
		}
		raw, _ := paths[op.path].(map[string]any)
		schema, _ := g.answer(raw[op.method].(map[string]any))
		if g.fieldType(schema, w.Field) != w.Spec {
			changed = true
			continue
		}
		wrong = append(wrong, w)
	}

	resAttrs := map[string]map[string]bool{}
	for _, r := range res.catalog.Resources {
		m := map[string]bool{}
		for _, a := range r.Attributes {
			m[a.Name] = true
		}
		resAttrs[r.Name] = m
	}
	rules := map[string]map[string][]string{}
	for name, attrRules := range cfg.Rules {
		have, ok := resAttrs[name]
		if !ok {
			changed = true
			continue
		}
		kept := map[string][]string{}
		for attr, list := range attrRules {
			if have[attr] {
				kept[attr] = list
			} else {
				changed = true
			}
		}
		if len(kept) > 0 {
			rules[name] = kept
		} else {
			changed = true
		}
	}

	return config{Skip: skip, Rules: rules, WrongTypes: wrong}, changed, nil
}

// config is config.json.
type config struct {
	// Skip lists the paths that are no resource although their operations
	// look like one, each with the reason.
	Skip map[string]string `json:"skip"`
	// Rules gives attributes of resources the rules of
	// internal/provider/rules.go, by resource and attribute name.
	Rules map[string]map[string][]string `json:"rules"`
	// WrongTypes lists fields the API sends with another type than the spec
	// says. They go into the feedback; the provider reads either type.
	WrongTypes []wrongType `json:"wrong_types"`
}

type wrongType struct {
	Operation string `json:"operation"`
	Field     string `json:"field"`
	Spec      string `json:"spec"`
	API       string `json:"api"`
}

// operation is one method of one path.
type operation struct {
	method, path, id, summary string
	// dataSource is the name of the generated data source; skipped says why
	// there is none.
	dataSource, skipped string
	// resource is the name of the generated resource that calls it.
	resource string
}

// gap is a place where the spec does not say what the API sends.
type gap struct {
	op    *operation
	field string
	what  string
}

type result struct {
	catalog catalog.Catalog
	ops     []*operation
	gaps    []gap
}

var methods = []string{"get", "post", "put", "patch", "delete"}

func generate(spec map[string]any, cfg config) (*result, error) {
	paths, _ := spec["paths"].(map[string]any)
	g := &generator{spec: spec, paths: paths, ops: map[string]*operation{}}
	res := &result{catalog: catalog.Catalog{DataSources: []catalog.DataSource{}, Resources: []catalog.Resource{}}}
	byID := map[string]*operation{}

	type candidate struct {
		op *operation
		ds catalog.DataSource
	}
	var candidates []candidate
	for _, p := range sortedKeys(paths) {
		item, _ := paths[p].(map[string]any)
		for _, m := range methods {
			raw, ok := item[m].(map[string]any)
			if !ok {
				continue
			}
			op := &operation{method: m, path: p, id: str(raw["operationId"]), summary: str(raw["summary"])}
			if op.id == "" {
				return nil, fmt.Errorf("%s %s has no operationId", strings.ToUpper(m), p)
			}
			res.ops = append(res.ops, op)
			byID[op.id] = op
			g.ops[m+" "+p] = op

			g.op = op
			schema, notJSON := g.answer(raw)
			attrs, flatten := g.attributes(schema)
			if m != "get" {
				continue
			}
			if notJSON != "" {
				op.skipped = notJSON
				continue
			}
			ds := catalog.DataSource{
				Name:        dataSourceName(p),
				Description: describe(op),
				OperationID: op.id,
				Path:        p,
				Inputs:      g.inputs(p, item, raw),
				Flatten:     flatten,
				Attributes:  attrs,
			}
			candidates = append(candidates, candidate{op, ds})
		}
	}
	res.gaps = g.gaps

	// A list and one item of it can end up with the same name, as /vps and
	// /vps/{id} do. The list then gets the suffix _list.
	count := map[string]int{}
	for _, c := range candidates {
		count[c.ds.Name]++
	}
	seen := map[string]string{}
	for _, c := range candidates {
		if count[c.ds.Name] > 1 && !strings.HasSuffix(c.ds.Path, "}") {
			c.ds.Name += "_list"
		}
		if other, dup := seen[c.ds.Name]; dup {
			return nil, fmt.Errorf("%s and %s would both be the data source %s", other, c.ds.Path, c.ds.Name)
		}
		seen[c.ds.Name] = c.ds.Path

		settle(&c.ds)
		c.op.dataSource = c.ds.Name
		res.catalog.DataSources = append(res.catalog.DataSources, c.ds)
	}
	sort.Slice(res.catalog.DataSources, func(i, j int) bool {
		return res.catalog.DataSources[i].Name < res.catalog.DataSources[j].Name
	})

	resources, err := g.resources(cfg)
	if err != nil {
		return nil, err
	}
	res.catalog.Resources = resources

	for _, w := range cfg.WrongTypes {
		op, ok := byID[w.Operation]
		if !ok {
			return nil, fmt.Errorf("config.json: wrong_types names %s, which is not in the spec", w.Operation)
		}
		raw, _ := g.paths[op.path].(map[string]any)
		schema, _ := g.answer(raw[op.method].(map[string]any))
		if got := g.fieldType(schema, w.Field); got != w.Spec {
			return nil, fmt.Errorf("config.json: wrong_types says the spec has %s of %s as %s, but it has %q", w.Field, w.Operation, w.Spec, got)
		}
	}
	return res, nil
}

// fieldType returns the type the spec gives a field of an answer, such as
// data.keys[].alg, or "" when the spec does not have the field.
func (g *generator) fieldType(schema map[string]any, field string) string {
	for _, part := range strings.Split(field, ".") {
		name, list := strings.CutSuffix(part, "[]")
		props, _ := g.resolve(schema)["properties"].(map[string]any)
		next, ok := props[name]
		if !ok {
			return ""
		}
		schema = g.resolve(next)
		if list {
			schema = g.resolve(schema["items"])
		}
	}
	return str(schema["type"])
}

type generator struct {
	spec  map[string]any
	paths map[string]any
	ops   map[string]*operation // by method and path, as "get /domains"
	op    *operation
	gaps  []gap
	// request is set while a request is read instead of an answer: its
	// fields can be required, and what it leaves out is no gap.
	request bool
	// quiet is set while an answer is read a second time, for a resource.
	quiet bool
}

func (g *generator) gap(field, what string) {
	if g.request || g.quiet {
		return
	}
	g.gaps = append(g.gaps, gap{op: g.op, field: field, what: what})
}

// answer returns the JSON schema of the answer of an operation, or nil when
// the spec has none. notJSON is set when the answer is something else than
// JSON, such as a PDF.
func (g *generator) answer(op map[string]any) (schema map[string]any, notJSON string) {
	responses, _ := op["responses"].(map[string]any)
	var resp map[string]any
	for _, code := range sortedKeys(responses) {
		if strings.HasPrefix(code, "2") {
			resp = g.resolve(responses[code])
			break
		}
	}
	content, _ := resp["content"].(map[string]any)
	media, ok := content["application/json"].(map[string]any)
	if !ok {
		if len(content) > 0 {
			return nil, "the answer is " + strings.Join(sortedKeys(content), ", ") + ", not JSON"
		}
		g.gap("", "no description of the answer")
		return nil, ""
	}
	schema = g.resolve(media["schema"])
	if len(schema) == 0 {
		g.gap("", "no description of the answer")
		return nil, ""
	}
	return schema, ""
}

// envelope holds the fields every answer has; they say nothing about the
// thing that is read.
var envelope = map[string]bool{"status": true, "status_description": true}

// attributes returns the attributes for an answer with this schema. When
// the answer is {"data": {...}} with described fields, those fields are the
// attributes and flatten is "data".
func (g *generator) attributes(schema map[string]any) (attrs []catalog.Field, flatten string) {
	body := []catalog.Field{{Name: "json", Key: "", Node: catalog.Node{
		Type:        catalog.Body,
		Description: "The answer of the API as JSON text, for `jsondecode`. The API description does not say what is in it.",
	}}}
	if schema == nil {
		return body, ""
	}
	props, _ := schema["properties"].(map[string]any)
	var keys []string
	for _, k := range sortedKeys(props) {
		if !envelope[k] {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		// A write may answer with no more than its status; a read may not.
		if g.op.method == "get" {
			g.gap("", "no description of the answer")
		}
		return body, ""
	}
	if len(keys) == 1 {
		n := g.node(props[keys[0]], keys[0], keys[0])
		if n.Type == catalog.Object {
			return rootFields(n.Fields), keys[0]
		}
		return rootFields([]catalog.Field{{Name: snake(keys[0]), Key: keys[0], Node: n}}), ""
	}
	rest := map[string]any{}
	for _, k := range keys {
		rest[k] = props[k]
	}
	return rootFields(g.fields(map[string]any{"properties": rest}, "")), ""
}

// node turns a JSON schema into the type of a value. key is the name of the
// field, where is its place in the answer for the feedback.
func (g *generator) node(raw any, key, where string) catalog.Node {
	s := g.resolve(raw)
	n := catalog.Node{Description: text(str(s["description"])), Sensitive: sensitive(key)}

	if all, ok := s["allOf"].([]any); ok {
		merged := map[string]any{"type": "object", "properties": map[string]any{}}
		for _, part := range all {
			p := g.resolve(part)
			if props, ok := p["properties"].(map[string]any); ok {
				for k, v := range props {
					merged["properties"].(map[string]any)[k] = v
				}
			}
		}
		s = merged
	}
	for _, k := range []string{"oneOf", "anyOf"} {
		variants, ok := s[k].([]any)
		if !ok {
			continue
		}
		// Variants of one simple type are that type; anything else is kept
		// as JSON text.
		typ := ""
		for i, v := range variants {
			t := str(g.resolve(v)["type"])
			if i > 0 && t != typ {
				typ = ""
				break
			}
			typ = t
		}
		switch typ {
		case "string", "integer", "number", "boolean":
			n.Type = typ
		default:
			n.Type = catalog.JSON
		}
		return n
	}

	typ := str(s["type"])
	props, _ := s["properties"].(map[string]any)
	if typ == "" {
		switch {
		case len(props) > 0:
			typ = "object"
		case s["items"] != nil:
			typ = "array"
		}
	}
	switch typ {
	case "string", "integer", "number", "boolean":
		n.Type = typ
	case "array":
		if s["items"] == nil {
			g.gap(where, "a list without a description of its items")
			n.Type = catalog.JSON
			break
		}
		elem := g.node(s["items"], key, where+"[]")
		elem.Description = ""
		n.Type, n.Elem = catalog.List, &elem
	case "object":
		if len(props) > 0 {
			n.Type, n.Fields = catalog.Object, g.fields(s, where)
			break
		}
		if extra, ok := s["additionalProperties"].(map[string]any); ok && len(extra) > 0 {
			elem := g.node(extra, key, where+"{}")
			elem.Description = ""
			n.Type, n.Elem = catalog.Map, &elem
			break
		}
		g.gap(where, "an object without a description of its fields")
		n.Type = catalog.JSON
	default:
		g.gap(where, "a value without a type")
		n.Type = catalog.JSON
	}
	if n.Type == catalog.JSON {
		n.Description = strings.TrimSpace(n.Description + " JSON text, for `jsondecode`: the API description does not say what is in it.")
	}
	return n
}

// fields returns the fields of an object with this schema, sorted by name.
func (g *generator) fields(schema map[string]any, where string) []catalog.Field {
	props, _ := schema["properties"].(map[string]any)
	required := map[string]bool{}
	if list, ok := schema["required"].([]any); ok && g.request {
		for _, k := range list {
			required[str(k)] = true
		}
	}
	var out []catalog.Field
	used := map[string]bool{}
	for _, k := range sortedKeys(props) {
		name := snake(k)
		for i := 2; used[name]; i++ {
			name = fmt.Sprintf("%s_%d", snake(k), i)
		}
		used[name] = true
		w := k
		if where != "" {
			w = where + "." + k
		}
		f := catalog.Field{Name: name, Key: k, Required: required[k], Node: g.node(props[k], k, w)}
		// A field of a request that takes one value only is sent as that value.
		if enum, ok := g.resolve(props[k])["enum"].([]any); ok && len(enum) == 1 && g.request && where != "" {
			f.Const, f.Required = enum[0], false
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// reserved are the names OpenTofu and Terraform keep for themselves at the
// top of a data source.
var reserved = map[string]bool{
	"connection": true, "count": true, "depends_on": true, "for_each": true,
	"lifecycle": true, "provider": true, "provisioner": true,
}

// rename gives a reserved name the suffix _value.
func rename(name string) string {
	if reserved[name] {
		return name + "_value"
	}
	return name
}

func rootFields(fields []catalog.Field) []catalog.Field {
	for i := range fields {
		fields[i].Name = rename(fields[i].Name)
	}
	if fields == nil {
		fields = []catalog.Field{}
	}
	return fields
}

// inputs returns the path and query parameters of an operation.
func (g *generator) inputs(path string, item, op map[string]any) []catalog.Input {
	var out []catalog.Input
	have := map[string]bool{}
	for _, list := range []any{op["parameters"], item["parameters"]} {
		params, _ := list.([]any)
		for _, raw := range params {
			p := g.resolve(raw)
			in, name := str(p["in"]), str(p["name"])
			if (in != "path" && in != "query") || have[in+" "+name] {
				continue
			}
			have[in+" "+name] = true
			typ := str(g.resolve(p["schema"])["type"])
			switch typ {
			case "integer", "number", "boolean":
			default:
				typ = "string"
			}
			required, _ := p["required"].(bool)
			out = append(out, catalog.Input{
				Name:        rename(snake(name)),
				Param:       name,
				In:          in,
				Type:        typ,
				Required:    required || in == "path",
				Description: text(str(p["description"])),
			})
		}
	}
	// A parameter in the path that the spec does not list is still needed.
	for _, m := range regexp.MustCompile(`\{([^}]+)\}`).FindAllStringSubmatch(path, -1) {
		if !have["path "+m[1]] {
			out = append(out, catalog.Input{Name: rename(snake(m[1])), Param: m[1], In: "path", Type: "string", Required: true})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].In != out[j].In {
			return out[i].In == "path"
		}
		return out[i].Name < out[j].Name
	})
	// Two parameters with one attribute name: the path parameter keeps it.
	used := map[string]bool{}
	kept := out[:0]
	for _, in := range out {
		if used[in.Name] {
			continue
		}
		used[in.Name] = true
		// Every input gets a description: the docs show an id without one
		// as a value that is read instead of one that is set.
		if in.Description == "" {
			in.Description = fmt.Sprintf("The `%s` parameter of the request.", in.Param)
			if in.In == "path" {
				in.Description = fmt.Sprintf("The `%s` in `%s`.", in.Param, path)
			}
		}
		kept = append(kept, in)
	}
	return kept
}

// settle deals with the attributes that have the name of an input.
//
//   - An object or list is something else than the input, and gets the suffix
//     _details.
//   - For a required parameter, the answer repeats what was asked for, and
//     the attribute is left out.
//   - For an optional parameter, the answer holds the value the API used,
//     such as its default limit. The input then takes that value when it is
//     not set.
func settle(ds *catalog.DataSource) {
	inputs := map[string]*catalog.Input{}
	for i := range ds.Inputs {
		inputs[ds.Inputs[i].Name] = &ds.Inputs[i]
	}
	kept := []catalog.Field{}
	for _, f := range ds.Attributes {
		in, clash := inputs[f.Name]
		switch {
		case !clash:
		case f.Type != catalog.String && f.Type != catalog.Integer && f.Type != catalog.Number && f.Type != catalog.Boolean:
			f.Name += "_details"
		case in.Required:
			continue
		default:
			in.Echo = f.Key
			continue
		}
		kept = append(kept, f)
	}
	ds.Attributes = kept
}

// resolve follows a $ref inside the spec.
func (g *generator) resolve(raw any) map[string]any {
	for range 20 {
		m, ok := raw.(map[string]any)
		if !ok {
			return map[string]any{}
		}
		ref, ok := m["$ref"].(string)
		if !ok {
			return m
		}
		raw = g.spec
		for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
			next, _ := raw.(map[string]any)
			raw = next[part]
		}
	}
	return map[string]any{}
}

func describe(op *operation) string {
	s := strings.TrimSpace(op.summary)
	if s == "" {
		s = "Reads " + op.path
	}
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return fmt.Sprintf("%s\n\nBuilt from the API description: reads `GET %s`.", s, op.path)
}

// singular holds the words that the rules in singularize get wrong.
var singular = map[string]string{
	"dns": "dns", "vps": "vps", "https": "https", "redis": "redis", "stats": "stats",
}

// singularize turns domains into domain and mailboxes into mailbox.
func singularize(word string) string {
	if s, ok := singular[word]; ok {
		return s
	}
	switch {
	case strings.HasSuffix(word, "ies"):
		return strings.TrimSuffix(word, "ies") + "y"
	case strings.HasSuffix(word, "xes"), strings.HasSuffix(word, "ches"), strings.HasSuffix(word, "shes"), strings.HasSuffix(word, "sses"):
		return strings.TrimSuffix(word, "es")
	case strings.HasSuffix(word, "ss"), strings.HasSuffix(word, "us"):
		return word
	case strings.HasSuffix(word, "s"):
		return strings.TrimSuffix(word, "s")
	}
	return word
}

// dataSourceName builds the name from the fixed parts of a path. Every part
// is singular, except a last part that names a list:
//
//	/domains/contacts               domain_contacts
//	/domains/contacts/{id}          domain_contact
//	/hosting/{id}/domains/{domain}  hosting_domain
func dataSourceName(path string) string {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	last := -1
	for i, s := range segs {
		if !strings.HasPrefix(s, "{") {
			last = i
		}
	}
	var parts []string
	for i, s := range segs {
		if strings.HasPrefix(s, "{") {
			continue
		}
		s = snake(s)
		if i != last || i < len(segs)-1 {
			words := strings.Split(s, "_")
			words[len(words)-1] = singularize(words[len(words)-1])
			s = strings.Join(words, "_")
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "_")
}

var (
	camel    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	notIdent = regexp.MustCompile(`[^a-z0-9]+`)
)

// snake turns a name of the API, such as pubKey or ip-addresses, into an
// attribute name.
func snake(s string) string {
	s = camel.ReplaceAllString(s, "${1}_${2}")
	s = strings.Trim(notIdent.ReplaceAllString(strings.ToLower(s), "_"), "_")
	if s == "" || (s[0] >= '0' && s[0] <= '9') {
		s = "_" + s
	}
	return s
}

var (
	secretWords = map[string]bool{
		"password": true, "passwd": true, "passphrase": true, "secret": true, "secrets": true,
		"token": true, "tokens": true, "credential": true, "credentials": true,
	}
	// notSecret are endings of names that tell something about a secret
	// without being one, such as password_set.
	notSecret   = map[string]bool{"set": true, "required": true, "expiry": true, "allowed": true, "enabled": true, "count": true, "id": true}
	secretNames = map[string]bool{"auth_code": true, "private_key": true, "service_role_key": true}
)

// sensitive reports whether a field with this name holds a secret.
func sensitive(key string) bool {
	name := snake(key)
	if secretNames[name] {
		return true
	}
	words := strings.Split(name, "_")
	if notSecret[words[len(words)-1]] {
		return false
	}
	for _, w := range words {
		if secretWords[w] {
			return true
		}
	}
	return false
}

func (r *result) coverage() string {
	var b strings.Builder
	dataSources, resources, none := 0, 0, 0
	rows := make([]string, 0, len(r.ops))
	for _, op := range r.ops {
		var in []string
		if op.dataSource != "" {
			in = append(in, fmt.Sprintf("data source `mijnhost_%s`", op.dataSource))
			dataSources++
		}
		if op.resource != "" {
			in = append(in, fmt.Sprintf("resource `mijnhost_%s`", op.resource))
			resources++
		}
		cell := strings.Join(in, ", ")
		if cell == "" {
			none++
			cell = "—"
		}
		if op.skipped != "" {
			cell += " (no resource: " + op.skipped + ")"
			if op.method == "get" && op.dataSource == "" {
				cell = "— (" + op.skipped + ")"
			}
		}
		rows = append(rows, fmt.Sprintf("| %s | `%s` | %s |\n", strings.ToUpper(op.method), op.path, cell))
	}
	b.WriteString("# Coverage\n\n")
	b.WriteString("Generated by `tools/providergen` from `spec/mijnhost.json`. Do not edit.\n\n")
	fmt.Fprintf(&b, "The API has %d operations. %d are a data source, %d are used by a resource and %d are not in the provider.\n\n", len(r.ops), dataSources, resources, none)
	b.WriteString("An operation that looks like part of a resource but is not one says why. Most of those wait for the API description to say more; see `spec/feedback.md`.\n\n")
	b.WriteString("| Method | Path | In the provider |\n|---|---|---|\n")
	for _, row := range rows {
		b.WriteString(row)
	}
	return b.String()
}

func (r *result) feedback(cfg config) string {
	var b strings.Builder
	b.WriteString("# Feedback on the API description\n\n")
	b.WriteString("Generated by `tools/providergen` from `spec/mijnhost.json`. Do not edit.\n\n")
	b.WriteString("Where the API description of my.host leaves out what an answer holds, or says something else than the API sends. ")
	b.WriteString("The provider works around each of them; with a complete description it would not have to.\n")

	var none, fields []gap
	for _, g := range r.gaps {
		if g.field == "" {
			none = append(none, g)
		} else {
			fields = append(fields, g)
		}
	}
	title := func(op *operation) string {
		return fmt.Sprintf("`%s %s`", strings.ToUpper(op.method), op.path)
	}

	fmt.Fprintf(&b, "\n## Answers without a description (%d)\n\n", len(none))
	b.WriteString("The description of these operations does not say what a successful answer holds. A data source for one gives the answer as JSON text.\n\n")
	for _, g := range none {
		fmt.Fprintf(&b, "- %s\n", title(g.op))
	}

	fmt.Fprintf(&b, "\n## Fields without a description (%d)\n\n", len(fields))
	b.WriteString("These fields of an answer are an object without fields or a list without items. A data source gives such a field as JSON text.\n\n")
	b.WriteString("| Operation | Field | Problem |\n|---|---|---|\n")
	for _, g := range fields {
		fmt.Fprintf(&b, "| %s | `%s` | %s |\n", title(g.op), g.field, g.what)
	}

	fmt.Fprintf(&b, "\n## Fields with another type than the API sends (%d)\n\n", len(cfg.WrongTypes))
	b.WriteString("Found while using the API; listed in `tools/providergen/config.json`. The provider reads either type.\n\n")
	b.WriteString("| Operation | Field | Description says | API sends |\n|---|---|---|---|\n")
	for _, w := range cfg.WrongTypes {
		for _, op := range r.ops {
			if op.id == w.Operation {
				fmt.Fprintf(&b, "| %s | `%s` | %s | %s |\n", title(op), w.Field, w.Spec, w.API)
			}
		}
	}
	return b.String()
}

// text puts a description on one line.
func text(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
