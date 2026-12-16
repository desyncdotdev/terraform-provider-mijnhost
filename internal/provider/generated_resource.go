package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/catalog"
	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/mijnhost"
)

// generatedResources returns a resource for every entry of the catalog.
func generatedResources() []func() resource.Resource {
	out := make([]func() resource.Resource, 0, len(generated.Resources))
	for i := range generated.Resources {
		def := &generated.Resources[i]
		out = append(out, func() resource.Resource { return &generatedResource{def: def} })
	}
	return out
}

var (
	_ resource.Resource                   = (*generatedResource)(nil)
	_ resource.ResourceWithConfigure      = (*generatedResource)(nil)
	_ resource.ResourceWithImportState    = (*generatedResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*generatedResource)(nil)
	_ resource.ResourceWithValidateConfig = (*generatedResource)(nil)
)

// generatedResource manages one thing through the operations of the API.
// Everything it knows about them comes from its catalog entry. The kind of
// the entry says how the thing is found:
//
//   - settings are read and written at one path;
//   - an item has a path of its own in a collection;
//   - an entry is looked up in the list of its collection.
type generatedResource struct {
	def    *catalog.Resource
	client *mijnhost.Client
}

func (r *generatedResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.def.Name
}

const replaces = " Changing this replaces the resource."

func (r *generatedResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{}
	for _, in := range r.def.Params {
		attrs[in.Name] = resourceAttribute(&catalog.Node{Type: in.Type, Description: in.Description + replaces}, true, false, false)
	}
	if id := r.def.ID; id != nil && id.Answer != nil {
		attrs[id.Name] = resourceAttribute(&catalog.Node{Type: id.Type, Description: "Which one this is, as the API names it."}, false, false, true)
	}
	for _, a := range r.def.Attributes {
		n := a.Node
		n.Description = strings.TrimSpace(n.Description + " " + explain(parseRules(a.Rules)))
		if a.Immutable(r.def) {
			n.Description = strings.TrimSpace(n.Description + replaces)
		}
		// What is required is never filled in by the API.
		writes := a.Create || a.Update
		required := writes && a.Required
		attrs[a.Name] = resourceAttribute(&n, required, writes && !required, (a.Read || a.Created) && !required)
	}
	resp.Schema = schema.Schema{MarkdownDescription: r.def.Description, Attributes: attrs}
}

// resourceAttribute describes a value of type n. Inside an object, a field
// can be set when the object can, and is read when the object is.
func resourceAttribute(n *catalog.Node, required, optional, computed bool) schema.Attribute {
	nested := func(n *catalog.Node) map[string]schema.Attribute {
		attrs := map[string]schema.Attribute{}
		for _, f := range n.Fields {
			if f.Const != nil {
				continue
			}
			writes := required || optional
			needed := writes && f.Required
			attrs[f.Name] = resourceAttribute(&f.Node, needed, writes && !needed, computed && !needed)
		}
		return attrs
	}
	switch n.Type {
	case catalog.Integer:
		return schema.Int64Attribute{Required: required, Optional: optional, Computed: computed, Sensitive: n.Sensitive, MarkdownDescription: n.Description}
	case catalog.Number:
		return schema.Float64Attribute{Required: required, Optional: optional, Computed: computed, Sensitive: n.Sensitive, MarkdownDescription: n.Description}
	case catalog.Boolean:
		return schema.BoolAttribute{Required: required, Optional: optional, Computed: computed, Sensitive: n.Sensitive, MarkdownDescription: n.Description}
	case catalog.Object:
		return schema.SingleNestedAttribute{Required: required, Optional: optional, Computed: computed, Sensitive: n.Sensitive, MarkdownDescription: n.Description, Attributes: nested(n)}
	case catalog.List:
		if n.Elem.Type == catalog.Object {
			return schema.ListNestedAttribute{Required: required, Optional: optional, Computed: computed, Sensitive: n.Sensitive, MarkdownDescription: n.Description,
				NestedObject: schema.NestedAttributeObject{Attributes: nested(n.Elem)}}
		}
		return schema.ListAttribute{Required: required, Optional: optional, Computed: computed, Sensitive: n.Sensitive, MarkdownDescription: n.Description, ElementType: nodeType(n.Elem)}
	case catalog.Map:
		if n.Elem.Type == catalog.Object {
			return schema.MapNestedAttribute{Required: required, Optional: optional, Computed: computed, Sensitive: n.Sensitive, MarkdownDescription: n.Description,
				NestedObject: schema.NestedAttributeObject{Attributes: nested(n.Elem)}}
		}
		return schema.MapAttribute{Required: required, Optional: optional, Computed: computed, Sensitive: n.Sensitive, MarkdownDescription: n.Description, ElementType: nodeType(n.Elem)}
	}
	return schema.StringAttribute{Required: required, Optional: optional, Computed: computed, Sensitive: n.Sensitive, MarkdownDescription: n.Description}
}

// attrTypes are the types of all attributes of the resource.
func (r *generatedResource) attrTypes() map[string]attr.Type {
	out := map[string]attr.Type{}
	for _, in := range r.def.Params {
		out[in.Name] = inputType(in)
	}
	if id := r.def.ID; id != nil {
		out[id.Name] = nodeType(&catalog.Node{Type: id.Type})
	}
	for _, a := range r.def.Attributes {
		out[a.Name] = nodeType(&a.Node)
	}
	return out
}

func (r *generatedResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*mijnhost.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	r.client = c
}

func (r *generatedResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config types.Object
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	values := config.Attributes()
	for _, a := range r.def.Attributes {
		if text, ok := values[a.Name].(types.String); ok && known(text) {
			if problem := invalid(parseRules(a.Rules), text.ValueString(), values); problem != "" {
				resp.Diagnostics.AddAttributeError(path.Root(a.Name), "Invalid "+a.Name, problem)
			}
		}
	}
}

// ModifyPlan decides what a change means: nothing, when the new value is
// another spelling of the old one; a new thing, when the API cannot change
// the value; and otherwise an update.
func (r *generatedResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return // a create or a destroy
	}
	var planObj, stateObj, configObj types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planObj)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &stateObj)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &configObj)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan, state, config := planObj.Attributes(), stateObj.Attributes(), configObj.Attributes()
	keep := func(name string) {
		plan[name] = state[name]
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(name), state[name])...)
	}
	replace := func(name string) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root(name))
	}

	for _, in := range r.def.Params {
		if !plan[in.Name].Equal(state[in.Name]) {
			replace(in.Name)
		}
	}
	if id := r.def.ID; id != nil && id.Answer != nil {
		keep(id.Name)
	}
	for _, a := range r.def.Attributes {
		p, s := plan[a.Name], state[a.Name]
		rules := parseRules(a.Rules)
		if !a.Create && !a.Update {
			// Only the API sets it. What only the create returns stays.
			if a.Created {
				keep(a.Name)
			}
			continue
		}
		if config[a.Name].IsNull() && a.Immutable(r.def) && (a.Read || a.Created) {
			// Not set here, and the API cannot change it: it stays.
			keep(a.Name)
			continue
		}
		if known(p) && !s.IsNull() && !p.Equal(s) && len(rules) > 0 &&
			equivalent(&a.Node, rules, p, s, plan) && equivalent(&a.Node, rules, s, p, plan) {
			// Another spelling of the same value.
			keep(a.Name)
			continue
		}
		if p.Equal(s) {
			continue
		}
		if a.Immutable(r.def) {
			replace(a.Name)
			continue
		}
		// Part of an object that the update does not take.
		po, pok := p.(types.Object)
		so, sok := s.(types.Object)
		if len(a.UpdateOmits) == 0 || !pok || !sok || !known(po) || so.IsNull() {
			continue
		}
		for _, f := range a.Fields {
			for _, key := range a.UpdateOmits {
				if f.Key == key && !po.Attributes()[f.Name].Equal(so.Attributes()[f.Name]) {
					replace(a.Name)
				}
			}
		}
	}
}

func (r *generatedResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var planObj types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planObj)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan := planObj.Attributes()
	fail := func(what string, err error) {
		resp.Diagnostics.AddError("Could not "+what+" "+r.def.Name, err.Error())
	}

	var created map[string]any
	switch r.def.Kind {
	case catalog.Settings:
		// They exist already: write what is set here.
		if body := r.body(r.def.Update, plan, nil, &resp.Diagnostics); len(body) > 0 && !resp.Diagnostics.HasError() {
			if _, err := r.do(ctx, r.def.Update, plan, body); err != nil {
				fail("write", err)
				return
			}
		}
	default:
		unlock := r.client.Lock(r.path(r.def.Create.Path, plan))
		defer unlock()
		if r.def.Kind == catalog.Entry {
			// The API takes a create of something that is there already
			// without a word. Managing it twice would go wrong later.
			_, found, err := r.read(ctx, plan)
			if err != nil {
				fail("read", err)
				return
			}
			if found {
				resp.Diagnostics.AddError("Exists already", fmt.Sprintf("This %s is there already. Import it with the id %q, in an import block or with \"tofu import\" or \"terraform import\".", r.def.Name, r.importID(plan)))
				return
			}
		}
		body := r.body(r.def.Create, plan, nil, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		answer, err := r.do(ctx, r.def.Create, plan, body)
		if err != nil {
			fail("create", err)
			return
		}
		if id := r.def.ID; id != nil && id.Answer != nil {
			value := scalar(dig(answer, id.Answer))
			if value == "" {
				resp.Diagnostics.AddError("Could not create "+r.def.Name, "The API made it, but its answer does not say which one it is. Look it up in the control panel and import it.")
				return
			}
			c := &converter{}
			plan[id.Name] = c.value(&catalog.Node{Type: id.Type}, dig(answer, id.Answer), id.Name)
			created, _ = dig(answer, id.Answer[:len(id.Answer)-1]).(map[string]any)
			// From here on the thing exists: save which one it is, so a
			// failure below does not lose track of it.
			resp.Diagnostics.Append(resp.State.Set(ctx, r.state(plan, nil, nil, created, true, &resp.Diagnostics))...)
		}
		// Attributes that only an update takes.
		if r.def.Update != nil && r.updateOnly(plan) {
			body := r.body(r.def.Update, plan, plan, &resp.Diagnostics)
			if _, err := r.do(ctx, r.def.Update, plan, body); err != nil {
				fail("update", err)
				return
			}
		}
	}

	api, found, err := r.read(ctx, plan)
	if err != nil {
		fail("read", err)
		return
	}
	if !found {
		resp.Diagnostics.AddError("Could not read "+r.def.Name, "The API took the request, but it cannot be found afterwards.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, r.state(plan, nil, api, created, true, &resp.Diagnostics))...)
}

func (r *generatedResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var stateObj types.Object
	resp.Diagnostics.Append(req.State.Get(ctx, &stateObj)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state := stateObj.Attributes()
	api, found, err := r.read(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Could not read "+r.def.Name, err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, r.state(state, state, api, nil, false, &resp.Diagnostics))...)
}

func (r *generatedResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var planObj, stateObj types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planObj)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &stateObj)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan, state := planObj.Attributes(), stateObj.Attributes()
	if r.def.Update != nil {
		unlock := r.client.Lock(r.path(r.def.Update.Path, plan))
		defer unlock()
		body := r.body(r.def.Update, plan, state, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		if _, err := r.do(ctx, r.def.Update, plan, body); err != nil {
			resp.Diagnostics.AddError("Could not update "+r.def.Name, err.Error())
			return
		}
	}
	api, found, err := r.read(ctx, plan)
	if err != nil {
		resp.Diagnostics.AddError("Could not read "+r.def.Name, err.Error())
		return
	}
	if !found {
		resp.Diagnostics.AddError("Could not read "+r.def.Name, "The API took the request, but it cannot be found afterwards.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, r.state(plan, state, api, nil, true, &resp.Diagnostics))...)
}

func (r *generatedResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var stateObj types.Object
	resp.Diagnostics.Append(req.State.Get(ctx, &stateObj)...)
	if resp.Diagnostics.HasError() || r.def.Delete == nil {
		return // without a delete, the thing stays: the resource only stops managing it
	}
	state := stateObj.Attributes()
	op := r.def.Delete
	unlock := r.client.Lock(r.path(op.Path, state))
	defer unlock()

	var body map[string]any
	query := url.Values{}
	if r.def.Kind == catalog.Entry {
		// The request says which entry goes.
		fields := map[string]any{}
		for _, a := range r.def.Attributes {
			if a.Identity {
				fields[a.Key] = r.send(&a, state[a.Name], state, &resp.Diagnostics)
				query.Set(a.Key, scalar(fields[a.Key]))
			}
		}
		if op.Query {
			body = nil
		} else {
			query = nil
			body = wrap(op.Wrap, fields)
		}
	}
	var in any
	if body != nil {
		in = body
	}
	_, err := r.client.Do(ctx, op.Method, r.path(op.Path, state), query, in)
	r.client.Forget(r.path(r.def.Read.Path, state))
	if err != nil && !mijnhost.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete "+r.def.Name, err.Error())
	}
}

// ImportState takes the parameters, then the id or the attributes that say
// which entry it is, with slashes in between. The last one may hold slashes
// itself.
func (r *generatedResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	names, kinds := r.importParts()
	parts := strings.SplitN(req.ID, "/", len(names))
	if len(parts) != len(names) {
		resp.Diagnostics.AddError("Unexpected import ID", fmt.Sprintf("Expected %s, got %q.", strings.Join(names, "/"), req.ID))
		return
	}
	attrTypes := r.attrTypes()
	values := map[string]attr.Value{}
	for name, t := range attrTypes {
		values[name] = nullOf(t)
	}
	c := &converter{}
	for i, name := range names {
		values[name] = c.value(&catalog.Node{Type: kinds[i]}, parts[i], name)
	}
	if len(c.problems) > 0 {
		resp.Diagnostics.AddError("Unexpected import ID", strings.Join(c.problems, "\n"))
		return
	}
	state, diags := types.ObjectValue(attrTypes, values)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// importParts are the attributes an import ID is made of, with their types.
func (r *generatedResource) importParts() (names, kinds []string) {
	for _, in := range r.def.Params {
		names, kinds = append(names, in.Name), append(kinds, in.Type)
	}
	if id := r.def.ID; id != nil {
		names, kinds = append(names, id.Name), append(kinds, id.Type)
	}
	for _, a := range r.def.Attributes {
		if a.Identity {
			names, kinds = append(names, a.Name), append(kinds, a.Type)
		}
	}
	return names, kinds
}

func (r *generatedResource) importID(values map[string]attr.Value) string {
	names, _ := r.importParts()
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i], _ = inputString(values[name])
	}
	return strings.Join(parts, "/")
}

// path fills in the parameters of a path.
func (r *generatedResource) path(p string, values map[string]attr.Value) string {
	fill := func(param, name string) {
		s, _ := inputString(values[name])
		p = strings.ReplaceAll(p, "{"+param+"}", url.PathEscape(s))
	}
	for _, in := range r.def.Params {
		if in.In == "path" {
			fill(in.Param, in.Name)
		}
	}
	if id := r.def.ID; id != nil {
		fill(id.Param, id.Name)
	}
	return p
}

// do sends a request with a body and returns the decoded answer.
func (r *generatedResource) do(ctx context.Context, op *catalog.Operation, values map[string]attr.Value, body map[string]any) (any, error) {
	var in any
	if body != nil {
		in = body
	}
	out, err := r.client.Do(ctx, op.Method, r.path(op.Path, values), nil, in)
	// A list that was read before the write is out of date.
	r.client.Forget(r.path(r.def.Read.Path, values))
	if err != nil {
		return nil, err
	}
	return decodeJSON(out)
}

func decodeJSON(b []byte) (any, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	err := dec.Decode(&v)
	return v, err
}

// read finds the thing that values name. found is false when it is gone.
func (r *generatedResource) read(ctx context.Context, values map[string]attr.Value) (fields map[string]any, found bool, err error) {
	op := r.def.Read
	p := r.path(op.Path, values)
	var body []byte
	if op.List != nil {
		body, err = r.client.List(ctx, p)
	} else {
		query := url.Values{}
		for _, in := range r.def.Params {
			if s, set := inputString(values[in.Name]); in.In == "query" && set {
				query.Set(in.Param, s)
			}
		}
		body, err = r.client.Get(ctx, p, query)
	}
	if mijnhost.IsNotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	answer, err := decodeJSON(body)
	if err != nil {
		return nil, false, err
	}
	if op.List == nil {
		fields, _ = dig(answer, op.Answer).(map[string]any)
		if fields == nil {
			fields = map[string]any{}
		}
		return fields, true, nil
	}

	items, _ := dig(answer, op.List).([]any)
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if id := r.def.ID; id != nil {
			want, _ := inputString(values[id.Name])
			if scalar(item[id.Key]) == want {
				return item, true, nil
			}
			continue
		}
		same := true
		for _, a := range r.def.Attributes {
			if a.Identity {
				rules := parseRules(a.Rules)
				want, _ := inputString(values[a.Name])
				same = same && canonical(rules, want, values) == canonical(rules, scalar(item[a.Key]), values)
			}
		}
		if same {
			return item, true, nil
		}
	}
	return nil, false, nil
}

// updateOnly reports whether an attribute is set that only an update takes.
func (r *generatedResource) updateOnly(plan map[string]attr.Value) bool {
	for _, a := range r.def.Attributes {
		if a.Update && !a.Create && known(plan[a.Name]) && !plan[a.Name].IsNull() {
			return true
		}
	}
	return false
}

// body builds the request of op from the values that are set. prior holds
// the values from before an update.
func (r *generatedResource) body(op *catalog.Operation, values, prior map[string]attr.Value, diags *diag.Diagnostics) map[string]any {
	update := op == r.def.Update
	fields := map[string]any{}
	for _, a := range r.def.Attributes {
		if (update && !a.Update) || (!update && !a.Create) {
			continue
		}
		v := values[a.Name]
		if !known(v) || v.IsNull() {
			continue
		}
		out := r.send(&a, v, values, diags)
		if obj, ok := out.(map[string]any); ok && update {
			for _, key := range a.UpdateOmits {
				delete(obj, key)
			}
		}
		fields[a.Key] = out
		if update && a.Previous != "" && prior != nil && known(prior[a.Name]) && !prior[a.Name].IsNull() {
			fields[a.Previous] = r.send(&a, prior[a.Name], prior, diags)
		}
	}
	if len(fields) == 0 && r.def.Kind == catalog.Settings {
		return nil
	}
	for _, param := range op.Params {
		for _, in := range r.def.Params {
			if in.Param == param {
				fields[param] = toJSON(&catalog.Node{Type: in.Type}, values[in.Name], diags)
			}
		}
	}
	return wrap(op.Wrap, fields)
}

func wrap(key string, fields map[string]any) map[string]any {
	if key == "" {
		return fields
	}
	return map[string]any{key: fields}
}

// send gives the value of an attribute as it goes to the API.
func (r *generatedResource) send(a *catalog.Attribute, v attr.Value, values map[string]attr.Value, diags *diag.Diagnostics) any {
	if text, ok := v.(types.String); ok && a.Type == catalog.String {
		return sent(parseRules(a.Rules), text.ValueString(), values)
	}
	return toJSON(&a.Node, v, diags)
}

// toJSON turns a value into what encoding/json sends. What is not set is
// left out; a field with one fixed value is filled in.
func toJSON(n *catalog.Node, v attr.Value, diags *diag.Diagnostics) any {
	if !known(v) || v.IsNull() {
		return nil
	}
	switch v := v.(type) {
	case types.String:
		if n.Type != catalog.JSON {
			return v.ValueString()
		}
		raw := json.RawMessage(v.ValueString())
		if !json.Valid(raw) {
			diags.AddError("Invalid JSON", "A value that takes JSON text, as jsonencode gives, holds something else.")
			return nil
		}
		return raw
	case types.Int64:
		return v.ValueInt64()
	case types.Float64:
		return v.ValueFloat64()
	case types.Bool:
		return v.ValueBool()
	case types.List:
		out := make([]any, 0, len(v.Elements()))
		for _, e := range v.Elements() {
			out = append(out, toJSON(n.Elem, e, diags))
		}
		return out
	case types.Map:
		out := map[string]any{}
		for k, e := range v.Elements() {
			out[k] = toJSON(n.Elem, e, diags)
		}
		return out
	case types.Object:
		out := map[string]any{}
		for _, f := range n.Fields {
			if f.Const != nil {
				out[f.Key] = f.Const
				continue
			}
			if e := v.Attributes()[f.Name]; known(e) && !e.IsNull() {
				out[f.Key] = toJSON(&f.Node, e, diags)
			}
		}
		return out
	}
	return nil
}

// state puts the new state together. base is the plan after a write and the
// old state at a refresh; prior is the state before an update; api holds
// what the read returned and created what only the create returned.
//
// What is set in the configuration stays as it is written there, as long as
// the API has the same thing. After a write that is taken for granted: the
// API took the request. At a refresh it is compared, and only what was set
// counts: a value the API fills in by itself is no change.
func (r *generatedResource) state(base, prior map[string]attr.Value, api, created map[string]any, written bool, diags *diag.Diagnostics) types.Object {
	attrTypes := r.attrTypes()
	c := &converter{}
	values := map[string]attr.Value{}
	for name, t := range attrTypes {
		values[name] = base[name]
		if !known(values[name]) {
			values[name] = nullOf(t)
		}
	}
	for _, a := range r.def.Attributes {
		cur := base[a.Name]
		set := known(cur) && !cur.IsNull() && (a.Create || a.Update)
		switch {
		case a.Created:
			switch {
			case created != nil:
				values[a.Name] = c.value(&a.Node, created[a.Key], a.Name)
			case !known(cur) && prior != nil:
				values[a.Name] = prior[a.Name]
			}
		case !a.Read || api == nil:
		case set && written:
		default:
			got := c.value(&a.Node, api[a.Key], a.Name)
			if !set || !equivalent(&a.Node, parseRules(a.Rules), cur, got, base) {
				values[a.Name] = got
			}
		}
	}
	if len(c.problems) > 0 {
		diags.AddWarning("The API sent something else than its description says",
			"These values of "+r.def.Name+" are left empty, because they are not what the description of `"+r.def.Read.Method+" "+r.def.Read.Path+"` says:\n\n- "+
				strings.Join(c.problems, "\n- ")+
				"\n\nPlease report this at https://github.com/desyncdotdev/terraform-provider-mijnhost/issues.")
	}
	state, ds := types.ObjectValue(attrTypes, values)
	diags.Append(ds...)
	return state
}

// equivalent reports whether the API has what was set: every value in set
// is in got. Values that are not set are not compared, so what the API
// fills in by itself is no difference. rules apply to the value itself or,
// for a list, to its elements.
func equivalent(n *catalog.Node, rules []rule, set, got attr.Value, values map[string]attr.Value) bool {
	if !known(set) || set.IsNull() {
		return true
	}
	if !known(got) || got.IsNull() {
		return false
	}
	switch n.Type {
	case catalog.Object:
		s, g := set.(types.Object).Attributes(), got.(types.Object).Attributes()
		for _, f := range n.Fields {
			if f.Const == nil && !equivalent(&f.Node, nil, s[f.Name], g[f.Name], values) {
				return false
			}
		}
		return true
	case catalog.List:
		s, g := set.(types.List).Elements(), got.(types.List).Elements()
		if len(s) != len(g) {
			return false
		}
		if !isSet(rules) {
			for i := range s {
				if !equivalent(n.Elem, rules, s[i], g[i], values) {
					return false
				}
			}
			return true
		}
		used := make([]bool, len(g))
	next:
		for _, e := range s {
			for i := range g {
				if !used[i] && equivalent(n.Elem, rules, e, g[i], values) {
					used[i] = true
					continue next
				}
			}
			return false
		}
		return true
	case catalog.Map:
		s, g := set.(types.Map).Elements(), got.(types.Map).Elements()
		for k, e := range s {
			if other, ok := g[k]; !ok || !equivalent(n.Elem, rules, e, other, values) {
				return false
			}
		}
		return true
	case catalog.JSON:
		a, errA := decodeJSON([]byte(set.(types.String).ValueString()))
		b, errB := decodeJSON([]byte(got.(types.String).ValueString()))
		return errA == nil && errB == nil && reflect.DeepEqual(a, b)
	}
	a, _ := inputString(set)
	b, _ := inputString(got)
	return canonical(rules, a, values) == canonical(rules, b, values)
}

// known reports whether v has a value or is null, and is not unknown.
func known(v attr.Value) bool {
	return v != nil && !v.IsUnknown()
}

// dig follows keys into a decoded answer.
func dig(v any, keys []string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// scalar gives a simple value of an answer as text, and "" for anything
// else.
func scalar(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}
