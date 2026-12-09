package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/mijnhost"
)

// recordTypes are the types the API takes, from the enum in the spec.
var recordTypes = []string{"A", "AAAA", "ALIAS", "CAA", "CNAME", "DS", "HTTPS", "MX", "NS", "SRV", "SSHFP", "SVCB", "TLSA", "TXT"}

var (
	_ resource.Resource                   = (*dnsRecordSetResource)(nil)
	_ resource.ResourceWithConfigure      = (*dnsRecordSetResource)(nil)
	_ resource.ResourceWithImportState    = (*dnsRecordSetResource)(nil)
	_ resource.ResourceWithValidateConfig = (*dnsRecordSetResource)(nil)
)

// NewDNSRecordSetResource manages one record set: all values with the same
// name and type, which share a TTL.
func NewDNSRecordSetResource() resource.Resource {
	return &dnsRecordSetResource{}
}

type dnsRecordSetResource struct {
	client *mijnhost.Client
}

type dnsRecordSetModel struct {
	ID     types.String `tfsdk:"id"`
	Domain types.String `tfsdk:"domain"`
	Name   types.String `tfsdk:"name"`
	Type   types.String `tfsdk:"type"`
	TTL    types.Int64  `tfsdk:"ttl"`
	Values types.Set    `tfsdk:"values"`
	FQDN   types.String `tfsdk:"fqdn"`
}

func (r *dnsRecordSetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dns_record_set"
}

func (r *dnsRecordSetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A DNS record set: all records of a domain with the same name and type, such as the MX records of the domain itself. " +
			"Other record sets of the domain are never touched.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`domain/type/name`, the same as the import ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"domain": schema.StringAttribute{
				MarkdownDescription: "Domain name in your account, such as `example.nl`.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{replaceIfOtherRecordSet()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(3)},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name of the records: `@` for the domain itself, a label such as `www`, or the full name such as `www.example.nl.` " +
					"Writing the same name another way, such as `@` instead of `example.nl.`, does not replace the records.",
				Required:      true,
				PlanModifiers: []planmodifier.String{replaceIfOtherRecordSet()},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "Record type: one of " + "`" + strings.Join(recordTypes, "`, `") + "`.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.OneOf(recordTypes...)},
			},
			"ttl": schema.Int64Attribute{
				MarkdownDescription: "Time to live in seconds. Defaults to `3600`.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(3600),
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"values": schema.SetAttribute{
				MarkdownDescription: "The values, such as IP addresses for `A`, or `10 mail.example.nl.` for `MX`. " +
					"A hostname in a `CNAME`, `ALIAS`, `NS`, `MX` or `SRV` value must end in a dot, such as `mail.example.nl.`; without it, the name would be read as part of the domain.",
				Required:    true,
				ElementType: types.StringType,
				Validators:  []validator.Set{setvalidator.SizeAtLeast(1)},
			},
			"fqdn": schema.StringAttribute{
				MarkdownDescription: "Full name of the records, with a trailing dot.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *dnsRecordSetResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m dnsRecordSetModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.Type.IsUnknown() || m.Values.IsUnknown() {
		return
	}
	if m.Type.ValueString() == "CNAME" && len(m.Values.Elements()) > 1 {
		resp.Diagnostics.AddAttributeError(path.Root("values"), "Too many values", "A CNAME record set can have only one value.")
	}
	for _, e := range m.Values.Elements() {
		v, ok := e.(types.String)
		if !ok || v.IsUnknown() || v.IsNull() {
			continue
		}
		if host, ok := hostnameIn(m.Type.ValueString(), v.ValueString()); ok && !strings.HasSuffix(host, ".") {
			resp.Diagnostics.AddAttributeError(path.Root("values"), "Hostname without a trailing dot",
				fmt.Sprintf("In %q, add a dot at the end of %q, such as %q. Without it, the name would be read as part of the domain.", v.ValueString(), host, host+"."))
		}
	}
}

// hostnameIn gives the hostname in a value of a type that points to one.
func hostnameIn(typ, value string) (string, bool) {
	f := strings.Fields(value)
	switch {
	case (typ == "CNAME" || typ == "ALIAS" || typ == "NS") && len(f) == 1:
		return f[0], true
	case typ == "MX" && len(f) == 2:
		return f[1], true
	case typ == "SRV" && len(f) == 4:
		return f[3], true
	}
	return "", false
}

func (r *dnsRecordSetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *dnsRecordSetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dnsRecordSetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	domain, typ, name := plan.Domain.ValueString(), plan.Type.ValueString(), plan.Name.ValueString()
	ttl := int(plan.TTL.ValueInt64())
	var values []string
	resp.Diagnostics.Append(plan.Values.ElementsAs(ctx, &values, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	unlock := r.client.LockDomain(domain)
	defer unlock()
	r.client.Forget(domain)

	existing, _, err := r.client.RecordSet(ctx, domain, typ, name)
	if err != nil {
		resp.Diagnostics.AddError("Could not read DNS records", err.Error())
		return
	}
	if len(existing) > 0 {
		resp.Diagnostics.AddError("Record set already exists",
			fmt.Sprintf("%s has %s records already. Import them with: tofu import <address> %s", mijnhost.FQDN(name, domain), typ, importID(domain, typ, name)))
		return
	}
	var added []string
	for _, v := range sorted(values) {
		if err := r.client.AddRecord(ctx, domain, typ, name, v, ttl); err != nil {
			// Take back what was added, so the next apply can start again
			// instead of finding a record set that already exists.
			for _, a := range added {
				if derr := r.client.DeleteRecord(ctx, domain, typ, name, a); derr != nil {
					resp.Diagnostics.AddWarning("Could not remove a DNS record again", fmt.Sprintf("%s %s %q: %v. Remove it in the control panel or import the record set.", mijnhost.FQDN(name, domain), typ, a, derr))
				}
			}
			resp.Diagnostics.AddError("Could not add DNS record", err.Error())
			return
		}
		added = append(added, v)
	}

	plan.ID = types.StringValue(importID(domain, typ, name))
	plan.FQDN = types.StringValue(mijnhost.FQDN(name, domain))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dnsRecordSetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dnsRecordSetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	values, ttl, err := r.client.RecordSet(ctx, state.Domain.ValueString(), state.Type.ValueString(), state.Name.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not read DNS records", err.Error())
		return
	}
	if len(values) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	set, diags := types.SetValueFrom(ctx, types.StringType, values)
	resp.Diagnostics.Append(diags...)
	state.Values = set
	state.TTL = types.Int64Value(int64(ttl))
	state.FQDN = types.StringValue(mijnhost.FQDN(state.Name.ValueString(), state.Domain.ValueString()))
	if state.ID.IsNull() || state.ID.ValueString() == "" {
		state.ID = types.StringValue(importID(state.Domain.ValueString(), state.Type.ValueString(), state.Name.ValueString()))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *dnsRecordSetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state dnsRecordSetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	domain, typ, name := plan.Domain.ValueString(), plan.Type.ValueString(), plan.Name.ValueString()
	ttl := int(plan.TTL.ValueInt64())

	var want []string
	resp.Diagnostics.Append(plan.Values.ElementsAs(ctx, &want, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	unlock := r.client.LockDomain(domain)
	defer unlock()
	r.client.Forget(domain)

	// Compare with what is there now, not with the state, so that a value
	// changed outside Terraform is handled too.
	have, haveTTL, err := r.client.RecordSet(ctx, domain, typ, name)
	if err != nil {
		resp.Diagnostics.AddError("Could not read DNS records", err.Error())
		return
	}
	add, remove := diff(have, want)
	ttlDone := haveTTL == ttl

	// Replace values in place where possible. For a CNAME that is the only
	// way, as it cannot have two values at once.
	for len(add) > 0 && len(remove) > 0 {
		if err := r.client.ReplaceRecord(ctx, domain, typ, name, remove[0], add[0], ttl); err != nil {
			resp.Diagnostics.AddError("Could not change DNS record", err.Error())
			return
		}
		add, remove = add[1:], remove[1:]
		ttlDone = true
	}
	// Add before removing, so the set is never empty in between.
	for _, v := range add {
		if err := r.client.AddRecord(ctx, domain, typ, name, v, ttl); err != nil {
			resp.Diagnostics.AddError("Could not add DNS record", err.Error())
			return
		}
		ttlDone = true
	}
	for _, v := range remove {
		if err := r.client.DeleteRecord(ctx, domain, typ, name, v); err != nil {
			resp.Diagnostics.AddError("Could not delete DNS record", err.Error())
			return
		}
	}
	if !ttlDone && len(want) > 0 {
		// The TTL belongs to the set; replacing a value by itself sets it.
		v := sorted(want)[0]
		if err := r.client.ReplaceRecord(ctx, domain, typ, name, v, v, ttl); err != nil {
			resp.Diagnostics.AddError("Could not change the TTL", err.Error())
			return
		}
	}

	plan.ID = state.ID
	plan.FQDN = types.StringValue(mijnhost.FQDN(name, domain))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dnsRecordSetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dnsRecordSetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	domain, typ, name := state.Domain.ValueString(), state.Type.ValueString(), state.Name.ValueString()

	unlock := r.client.LockDomain(domain)
	defer unlock()
	r.client.Forget(domain)

	have, _, err := r.client.RecordSet(ctx, domain, typ, name)
	if err != nil {
		resp.Diagnostics.AddError("Could not read DNS records", err.Error())
		return
	}
	for _, v := range have {
		if err := r.client.DeleteRecord(ctx, domain, typ, name, v); err != nil {
			resp.Diagnostics.AddError("Could not delete DNS record", err.Error())
			return
		}
	}
}

// ImportState takes domain/type/name, such as example.nl/TXT/_dmarc or
// example.nl/MX/@.
func (r *dnsRecordSetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		resp.Diagnostics.AddError("Wrong import ID", "Use domain/type/name, such as example.nl/TXT/_dmarc or example.nl/MX/@.")
		return
	}
	typ := strings.ToUpper(parts[1])
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("domain"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("type"), typ)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), parts[2])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), importID(parts[0], typ, parts[2]))...)
}

func importID(domain, typ, name string) string {
	return domain + "/" + typ + "/" + name
}

func diff(have, want []string) (add, remove []string) {
	h := map[string]bool{}
	for _, v := range have {
		h[v] = true
	}
	w := map[string]bool{}
	for _, v := range want {
		w[v] = true
		if !h[v] {
			add = append(add, v)
		}
	}
	for _, v := range have {
		if !w[v] {
			remove = append(remove, v)
		}
	}
	return sorted(add), sorted(remove)
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

// replaceIfOtherRecordSet replaces the resource when domain or name now point
// to another record set. Writing the same name another way, such as "@"
// instead of "example.nl.", or the domain in capitals, changes nothing.
func replaceIfOtherRecordSet() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
		var planDomain, planName, stateDomain, stateName types.String
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("domain"), &planDomain)...)
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("name"), &planName)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("domain"), &stateDomain)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("name"), &stateName)...)
		if planDomain.IsUnknown() || planName.IsUnknown() {
			resp.RequiresReplace = true
			return
		}
		resp.RequiresReplace = !strings.EqualFold(stateDomain.ValueString(), planDomain.ValueString()) ||
			mijnhost.FQDN(stateName.ValueString(), stateDomain.ValueString()) != mijnhost.FQDN(planName.ValueString(), planDomain.ValueString())
	}, "Replaces the records when they move to another name or domain.", "Replaces the records when they move to another name or domain.")
}
