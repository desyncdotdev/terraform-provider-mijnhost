package provider

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/catalog"
	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/mijnhost"
)

// catalog.gen.json is written by tools/providergen from spec/mijnhost.json.
//
//go:embed catalog.gen.json
var catalogJSON []byte

// generated is the catalog of data sources built from the API description.
var generated = func() *catalog.Catalog {
	c, err := catalog.Parse(catalogJSON)
	if err != nil {
		panic("internal/provider/catalog.gen.json: " + err.Error() + "; run `mise run generate`")
	}
	return c
}()

// generatedDataSources returns a data source for every entry of the catalog.
func generatedDataSources() []func() datasource.DataSource {
	out := make([]func() datasource.DataSource, 0, len(generated.DataSources))
	for _, def := range generated.DataSources {
		out = append(out, func() datasource.DataSource { return &generatedDataSource{def: def} })
	}
	return out
}

var (
	_ datasource.DataSource              = (*generatedDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*generatedDataSource)(nil)
)

// generatedDataSource reads one GET operation of the API. Everything it
// knows about the operation comes from its catalog entry.
type generatedDataSource struct {
	def    catalog.DataSource
	client *mijnhost.Client
}

func (d *generatedDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.def.Name
}

func (d *generatedDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := map[string]schema.Attribute{}
	for _, in := range d.def.Inputs {
		attrs[in.Name] = inputAttribute(in)
	}
	for _, f := range d.def.Attributes {
		attrs[f.Name] = nodeAttribute(&f.Node)
	}
	resp.Schema = schema.Schema{MarkdownDescription: d.def.Description, Attributes: attrs}
}

func inputAttribute(in catalog.Input) schema.Attribute {
	// An input with an echo takes the value the API used when it is not set.
	optional, computed := !in.Required, in.Echo != ""
	switch in.Type {
	case catalog.Integer:
		return schema.Int64Attribute{Required: in.Required, Optional: optional, Computed: computed, MarkdownDescription: in.Description}
	case catalog.Number:
		return schema.Float64Attribute{Required: in.Required, Optional: optional, Computed: computed, MarkdownDescription: in.Description}
	case catalog.Boolean:
		return schema.BoolAttribute{Required: in.Required, Optional: optional, Computed: computed, MarkdownDescription: in.Description}
	}
	return schema.StringAttribute{Required: in.Required, Optional: optional, Computed: computed, MarkdownDescription: in.Description}
}

func nodeAttribute(n *catalog.Node) schema.Attribute {
	switch n.Type {
	case catalog.Integer:
		return schema.Int64Attribute{Computed: true, Sensitive: n.Sensitive, MarkdownDescription: n.Description}
	case catalog.Number:
		return schema.Float64Attribute{Computed: true, Sensitive: n.Sensitive, MarkdownDescription: n.Description}
	case catalog.Boolean:
		return schema.BoolAttribute{Computed: true, Sensitive: n.Sensitive, MarkdownDescription: n.Description}
	case catalog.Object:
		return schema.SingleNestedAttribute{Computed: true, Sensitive: n.Sensitive, MarkdownDescription: n.Description, Attributes: nestedAttributes(n)}
	case catalog.List:
		if n.Elem.Type == catalog.Object {
			return schema.ListNestedAttribute{Computed: true, Sensitive: n.Sensitive, MarkdownDescription: n.Description,
				NestedObject: schema.NestedAttributeObject{Attributes: nestedAttributes(n.Elem)}}
		}
		return schema.ListAttribute{Computed: true, Sensitive: n.Sensitive, MarkdownDescription: n.Description, ElementType: nodeType(n.Elem)}
	case catalog.Map:
		if n.Elem.Type == catalog.Object {
			return schema.MapNestedAttribute{Computed: true, Sensitive: n.Sensitive, MarkdownDescription: n.Description,
				NestedObject: schema.NestedAttributeObject{Attributes: nestedAttributes(n.Elem)}}
		}
		return schema.MapAttribute{Computed: true, Sensitive: n.Sensitive, MarkdownDescription: n.Description, ElementType: nodeType(n.Elem)}
	}
	return schema.StringAttribute{Computed: true, Sensitive: n.Sensitive, MarkdownDescription: n.Description}
}

func nestedAttributes(n *catalog.Node) map[string]schema.Attribute {
	attrs := map[string]schema.Attribute{}
	for _, f := range n.Fields {
		attrs[f.Name] = nodeAttribute(&f.Node)
	}
	return attrs
}

// nodeType is the type of the values nodeAttribute describes.
func nodeType(n *catalog.Node) attr.Type {
	switch n.Type {
	case catalog.Integer:
		return types.Int64Type
	case catalog.Number:
		return types.Float64Type
	case catalog.Boolean:
		return types.BoolType
	case catalog.Object:
		return types.ObjectType{AttrTypes: fieldTypes(n.Fields)}
	case catalog.List:
		return types.ListType{ElemType: nodeType(n.Elem)}
	case catalog.Map:
		return types.MapType{ElemType: nodeType(n.Elem)}
	}
	return types.StringType
}

// fieldTypes leaves out the fields with one fixed value: they are sent, and
// are no attribute.
func fieldTypes(fields []catalog.Field) map[string]attr.Type {
	out := map[string]attr.Type{}
	for _, f := range fields {
		if f.Const == nil {
			out[f.Name] = nodeType(&f.Node)
		}
	}
	return out
}

func inputType(in catalog.Input) attr.Type {
	return nodeType(&catalog.Node{Type: in.Type})
}

func (d *generatedDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*mijnhost.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	d.client = c
}

func (d *generatedDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config types.Object
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state, diags := d.read(ctx, config.Attributes())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// read calls the API with the inputs in config and returns the state.
func (d *generatedDataSource) read(ctx context.Context, config map[string]attr.Value) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics
	attrTypes := fieldTypes(d.def.Attributes)
	for _, in := range d.def.Inputs {
		attrTypes[in.Name] = inputType(in)
	}
	fail := func(summary, detail string) (types.Object, diag.Diagnostics) {
		diags.AddError(summary, detail)
		return types.ObjectNull(attrTypes), diags
	}

	path, query := d.def.Path, url.Values{}
	values := map[string]attr.Value{}
	for _, in := range d.def.Inputs {
		v := config[in.Name]
		values[in.Name] = v
		s, set := inputString(v)
		switch {
		case in.In == "path":
			if s == "" {
				return fail("Empty "+in.Name, in.Name+" is part of the address of the request and cannot be empty.")
			}
			path = strings.ReplaceAll(path, "{"+in.Param+"}", url.PathEscape(s))
		case set:
			query.Set(in.Param, s)
		}
	}

	body, err := d.client.Get(ctx, path, query)
	if err != nil {
		return fail("Could not read "+d.def.Name, err.Error())
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var answer any
	if err := dec.Decode(&answer); err != nil {
		return fail("Could not read "+d.def.Name, err.Error())
	}

	c := &converter{}
	root := answer
	if d.def.Flatten != "" {
		m, _ := answer.(map[string]any)
		root = m[d.def.Flatten]
	}
	fields, ok := root.(map[string]any)
	if !ok && !empty(root) {
		c.problem(d.def.Flatten, "an object", root)
	}
	for _, f := range d.def.Attributes {
		if f.Type == catalog.Body {
			values[f.Name] = types.StringValue(string(bytes.TrimSpace(body)))
			continue
		}
		values[f.Name] = c.value(&f.Node, fields[f.Key], join(d.def.Flatten, f.Key))
	}
	// An input that is not set takes the value the API used.
	for _, in := range d.def.Inputs {
		if in.Echo == "" {
			continue
		}
		if v := values[in.Name]; v == nil || v.IsNull() || v.IsUnknown() {
			values[in.Name] = c.value(&catalog.Node{Type: in.Type}, fields[in.Echo], join(d.def.Flatten, in.Echo))
		}
	}
	for name, t := range attrTypes {
		if values[name] == nil {
			values[name] = nullOf(t)
		}
	}

	if len(c.problems) > 0 {
		diags.AddWarning("The API sent something else than its description says",
			"These values of "+d.def.Name+" are left empty, because they are not what the description of `GET "+d.def.Path+"` says:\n\n- "+
				strings.Join(c.problems, "\n- ")+
				"\n\nPlease report this at https://github.com/desyncdotdev/terraform-provider-mijnhost/issues.")
	}
	state, ds := types.ObjectValue(attrTypes, values)
	diags.Append(ds...)
	return state, diags
}

// inputString returns an input as it goes into the address of a request.
// set is false when the input has no value.
func inputString(v attr.Value) (s string, set bool) {
	if v == nil || v.IsNull() || v.IsUnknown() {
		return "", false
	}
	switch v := v.(type) {
	case types.String:
		return v.ValueString(), true
	case types.Int64:
		return strconv.FormatInt(v.ValueInt64(), 10), true
	case types.Float64:
		return strconv.FormatFloat(v.ValueFloat64(), 'f', -1, 64), true
	case types.Bool:
		return strconv.FormatBool(v.ValueBool()), true
	}
	return v.String(), true
}

// converter turns the JSON of an answer into values of the types the API
// description gives. The description is not always right, so it reads
// loosely: a number sent as "12", a boolean sent as 1, an empty list where an
// object belongs. What it cannot read becomes null and is listed in problems.
type converter struct {
	problems []string
}

// problem notes a value that could not be read. It names the kind of value
// that was sent and not the value, which may be a secret.
func (c *converter) problem(where, want string, got any) {
	kind := "null"
	switch got.(type) {
	case string:
		kind = "text"
	case json.Number:
		kind = "a number"
	case bool:
		kind = "true or false"
	case []any:
		kind = "a list"
	case map[string]any:
		kind = "an object"
	}
	c.problems = append(c.problems, fmt.Sprintf("%s: expected %s, got %s", where, want, kind))
}

func (c *converter) value(n *catalog.Node, v any, where string) attr.Value {
	t := nodeType(n)
	if v == nil {
		return nullOf(t)
	}
	switch n.Type {
	case catalog.String:
		switch v := v.(type) {
		case string:
			return types.StringValue(v)
		case json.Number:
			return types.StringValue(v.String())
		case bool:
			return types.StringValue(strconv.FormatBool(v))
		}
		c.problem(where, "text", v)

	case catalog.Integer:
		if f, ok := number(v); ok && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
			return types.Int64Value(int64(f))
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			return nullOf(t)
		}
		c.problem(where, "a whole number", v)

	case catalog.Number:
		if f, ok := number(v); ok {
			return types.Float64Value(f)
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			return nullOf(t)
		}
		c.problem(where, "a number", v)

	case catalog.Boolean:
		switch v := v.(type) {
		case bool:
			return types.BoolValue(v)
		case json.Number:
			if f, err := v.Float64(); err == nil {
				return types.BoolValue(f != 0)
			}
		case string:
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "true", "1", "yes", "on":
				return types.BoolValue(true)
			case "false", "0", "no", "off":
				return types.BoolValue(false)
			case "":
				return nullOf(t)
			}
		}
		c.problem(where, "true or false", v)

	case catalog.JSON:
		b, err := json.Marshal(v)
		if err != nil {
			c.problem(where, "JSON", v)
			break
		}
		return types.StringValue(string(b))

	case catalog.List:
		var items []any
		switch v := v.(type) {
		case []any:
			items = v
		case map[string]any:
			// A list with keys, as PHP sends one that has gaps: its values
			// in the order of the keys.
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				items = append(items, v[k])
			}
		default:
			c.problem(where, "a list", v)
			return nullOf(t)
		}
		elems := make([]attr.Value, 0, len(items))
		for i, item := range items {
			elems = append(elems, c.value(n.Elem, item, fmt.Sprintf("%s[%d]", where, i)))
		}
		return types.ListValueMust(nodeType(n.Elem), elems)

	case catalog.Map:
		m, ok := v.(map[string]any)
		if !ok {
			if !empty(v) {
				c.problem(where, "an object", v)
				return nullOf(t)
			}
			m = map[string]any{}
		}
		elems := map[string]attr.Value{}
		for k, item := range m {
			elems[k] = c.value(n.Elem, item, join(where, k))
		}
		return types.MapValueMust(nodeType(n.Elem), elems)

	case catalog.Object:
		m, ok := v.(map[string]any)
		if !ok {
			// PHP sends an object without fields as an empty list.
			if !empty(v) {
				c.problem(where, "an object", v)
			}
			return nullOf(t)
		}
		fields := map[string]attr.Value{}
		for _, f := range n.Fields {
			if f.Const == nil {
				fields[f.Name] = c.value(&f.Node, m[f.Key], join(where, f.Key))
			}
		}
		return types.ObjectValueMust(fieldTypes(n.Fields), fields)
	}
	return nullOf(t)
}

// number reads a JSON number, a number in a string such as "12", or a
// boolean as 1 or 0.
func number(v any) (float64, bool) {
	switch v := v.(type) {
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

// empty reports whether v is null or a list without items.
func empty(v any) bool {
	if v == nil {
		return true
	}
	l, ok := v.([]any)
	return ok && len(l) == 0
}

func join(where, key string) string {
	if where == "" {
		return key
	}
	return where + "." + key
}

func nullOf(t attr.Type) attr.Value {
	switch t := t.(type) {
	case types.ObjectType:
		return types.ObjectNull(t.AttrTypes)
	case types.ListType:
		return types.ListNull(t.ElemType)
	case types.MapType:
		return types.MapNull(t.ElemType)
	}
	switch t {
	case types.Int64Type:
		return types.Int64Null()
	case types.Float64Type:
		return types.Float64Null()
	case types.BoolType:
		return types.BoolNull()
	}
	return types.StringNull()
}
