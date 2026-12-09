package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/mijnhost"
)

var (
	_ resource.Resource                   = (*domainResource)(nil)
	_ resource.ResourceWithConfigure      = (*domainResource)(nil)
	_ resource.ResourceWithImportState    = (*domainResource)(nil)
	_ resource.ResourceWithValidateConfig = (*domainResource)(nil)
)

// NewDomainResource manages the settings of a domain that is already in the
// account. It never registers, transfers or cancels a domain.
func NewDomainResource() resource.Resource {
	return &domainResource{}
}

type domainResource struct {
	client *mijnhost.Client
}

type domainResourceModel struct {
	ID                types.String `tfsdk:"id"`
	Domain            types.String `tfsdk:"domain"`
	Nameservers       types.Set    `tfsdk:"nameservers"`
	NameserverProfile types.String `tfsdk:"nameserver_profile"`
	IsLocked          types.Bool   `tfsdk:"is_locked"`
	DNSSEC            types.Object `tfsdk:"dnssec"`
	Status            types.String `tfsdk:"status"`
	RenewalDate       types.String `tfsdk:"renewal_date"`
	ManagedDNS        types.Bool   `tfsdk:"managed_dns"`
	DSRecords         types.List   `tfsdk:"dnssec_ds_records"`
}

type dnssecModel struct {
	Enabled   types.Bool   `tfsdk:"enabled"`
	PublicKey types.String `tfsdk:"public_key"`
	Flags     types.Int64  `tfsdk:"flags"`
	Algorithm types.Int64  `tfsdk:"algorithm"`
}

var dnssecAttrTypes = map[string]attr.Type{
	"enabled":    types.BoolType,
	"public_key": types.StringType,
	"flags":      types.Int64Type,
	"algorithm":  types.Int64Type,
}

var dsAttrTypes = map[string]attr.Type{
	"key_tag":     types.Int64Type,
	"algorithm":   types.Int64Type,
	"digest_type": types.Int64Type,
	"digest":      types.StringType,
}

func (r *domainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (r *domainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The registrar settings of a domain that is already in your account: its nameservers, transfer lock and DNSSEC. " +
			"Settings you leave out are not changed. Destroying the resource only stops managing the domain; it never cancels it or changes its settings.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The domain name, the same as the import ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"domain": schema.StringAttribute{
				MarkdownDescription: "Domain name in your account, such as `example.nl`.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"nameservers": schema.SetAttribute{
				MarkdownDescription: "Hostnames of the nameservers, such as the two a Cloudflare zone gets. Case and a trailing dot make no difference. " +
					"For the nameservers of mijn.host itself, use `nameserver_profile = \"default-mijnhost\"` instead; the API refuses them here. " +
					"Left out, the nameservers are not changed; they are still shown.",
				Optional:      true,
				Computed:      true,
				ElementType:   types.StringType,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown(), sameNameserversAsState()},
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ConflictsWith(path.MatchRoot("nameserver_profile")),
				},
			},
			"nameserver_profile": schema.StringAttribute{
				MarkdownDescription: "Alias of a saved nameserver profile, such as `default-mijnhost` for the nameservers of mijn.host. " +
					"The API does not say which profile a domain uses, so a change made elsewhere shows up in `nameservers`, not here. " +
					"Needs the `domains-nameservers:read` scope for your own profiles.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"is_locked": schema.BoolAttribute{
				MarkdownDescription: "Whether the domain is locked against transfers, where the registry supports it. Left out, it is not changed.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"dnssec": schema.SingleNestedAttribute{
				MarkdownDescription: "DNSSEC at the registry. Left out, DNSSEC is not changed. " +
					"For a zone at another DNS host, give the DNSKEY of the zone: for Cloudflare, the `public_key`, `flags` and `algorithm` of `cloudflare_zone_dnssec`.",
				Optional: true,
				Attributes: map[string]schema.Attribute{
					"enabled": schema.BoolAttribute{
						MarkdownDescription: "`true` sets the key below; `false` removes all DNSSEC keys at the registry.",
						Required:            true,
					},
					"public_key": schema.StringAttribute{
						MarkdownDescription: "The public key (DNSKEY), base64. Needed when `enabled` is `true`.",
						Optional:            true,
					},
					"flags": schema.Int64Attribute{
						MarkdownDescription: "`257` for a key-signing key, `256` for a zone-signing key. Needed when `enabled` is `true`.",
						Optional:            true,
						Validators:          []validator.Int64{int64validator.OneOf(256, 257)},
					},
					"algorithm": schema.Int64Attribute{
						MarkdownDescription: "The algorithm number, such as `13` for ECDSA P-256. Needed when `enabled` is `true`. A string such as `\"13\"` works too.",
						Optional:            true,
						Validators:          []validator.Int64{int64validator.OneOf(6, 8, 10, 12, 13, 15, 16)},
					},
				},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Status, such as `Active`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"renewal_date": schema.StringAttribute{
				MarkdownDescription: "Renewal date, `YYYY-MM-DD`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"managed_dns": schema.BoolAttribute{
				MarkdownDescription: "Whether mijn.host runs the DNS of the domain.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"dnssec_ds_records": schema.ListNestedAttribute{
				MarkdownDescription: "DS records, for registries that work with them, such as those of `.se` and `.nu`. Empty for others.",
				Computed:            true,
				PlanModifiers:       []planmodifier.List{listplanmodifier.UseStateForUnknown()},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"key_tag":     schema.Int64Attribute{Computed: true, MarkdownDescription: "Key tag."},
						"algorithm":   schema.Int64Attribute{Computed: true, MarkdownDescription: "Algorithm number."},
						"digest_type": schema.Int64Attribute{Computed: true, MarkdownDescription: "Digest type."},
						"digest":      schema.StringAttribute{Computed: true, MarkdownDescription: "Digest."},
					},
				},
			},
		},
	}
}

func (r *domainResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m domainResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.DNSSEC.IsNull() || m.DNSSEC.IsUnknown() {
		return
	}
	var d dnssecModel
	resp.Diagnostics.Append(m.DNSSEC.As(ctx, &d, basetypes.ObjectAsOptions{})...)
	if resp.Diagnostics.HasError() || d.Enabled.IsUnknown() {
		return
	}
	if d.Enabled.ValueBool() {
		for name, v := range map[string]attr.Value{"public_key": d.PublicKey, "flags": d.Flags, "algorithm": d.Algorithm} {
			if v.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root("dnssec").AtName(name), "Missing DNSSEC setting",
					fmt.Sprintf("With enabled = true, set %s too.", name))
			}
		}
	} else if !d.PublicKey.IsNull() || !d.Flags.IsNull() || !d.Algorithm.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("dnssec"), "DNSSEC key with enabled = false",
			"With enabled = false all keys are removed; leave out public_key, flags and algorithm.")
	}
}

func (r *domainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *domainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan domainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The domain must already be in the account; this only adopts it.
	if _, err := r.client.GetDomain(ctx, plan.Domain.ValueString()); err != nil {
		resp.Diagnostics.AddError("Could not read the domain", err.Error()+". The domain must already be in your account; this resource does not register domains.")
		return
	}
	r.write(ctx, &plan, nil, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *domainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state domainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, &plan, &state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// write sends the settings in plan that differ from state (all of them when
// state is nil), then fills in the values the API decides.
func (r *domainResource) write(ctx context.Context, plan, state *domainResourceModel, diags diagAppender) {
	domain := plan.Domain.ValueString()
	var u mijnhost.DomainUpdate
	changed := false

	if !plan.NameserverProfile.IsNull() && (state == nil || !plan.NameserverProfile.Equal(state.NameserverProfile)) {
		v := plan.NameserverProfile.ValueString()
		u.NameserverProfile = &v
		changed = true
	} else if !plan.Nameservers.IsUnknown() && !plan.Nameservers.IsNull() {
		var want []string
		diags.Append(plan.Nameservers.ElementsAs(ctx, &want, false)...)
		var have []string
		if state != nil && !state.Nameservers.IsNull() {
			diags.Append(state.Nameservers.ElementsAs(ctx, &have, false)...)
		}
		if state == nil || !mijnhost.SameNameservers(want, have) {
			u.Nameservers = want
			changed = true
		}
	}

	if !plan.IsLocked.IsUnknown() && !plan.IsLocked.IsNull() && (state == nil || !plan.IsLocked.Equal(state.IsLocked)) {
		v := plan.IsLocked.ValueBool()
		u.IsLocked = &v
		changed = true
	}

	if !plan.DNSSEC.IsNull() && (state == nil || !plan.DNSSEC.Equal(state.DNSSEC)) {
		var d dnssecModel
		diags.Append(plan.DNSSEC.As(ctx, &d, basetypes.ObjectAsOptions{})...)
		if d.Enabled.ValueBool() {
			u.DNSSEC = &mijnhost.DNSKey{
				PublicKey: strings.Join(strings.Fields(d.PublicKey.ValueString()), ""),
				Flags:     int(d.Flags.ValueInt64()),
				Algorithm: int(d.Algorithm.ValueInt64()),
			}
		} else {
			u.DisableDNSSEC = true
		}
		changed = true
	}
	if diags.HasError() {
		return
	}

	if changed {
		if err := r.client.UpdateDomain(ctx, domain, u); err != nil {
			diags.AddError("Could not change the domain", err.Error())
			return
		}
	}

	// The settings in the plan are what was asked; a registry can take a
	// while to show them, so they are not read back here. The next refresh
	// shows any difference. Everything else comes from the API.
	got, err := r.client.GetDomain(ctx, domain)
	if err != nil {
		diags.AddError("Could not read the domain", err.Error())
		return
	}
	plan.ID = types.StringValue(domain)
	if plan.Nameservers.IsUnknown() {
		plan.Nameservers = stringSet(ctx, got.Nameservers, diags)
	}
	if plan.IsLocked.IsUnknown() {
		plan.IsLocked = types.BoolValue(got.IsLocked)
	}
	setComputed(ctx, plan, got, diags)
}

func (r *domainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state domainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := r.client.GetDomain(ctx, state.Domain.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not read the domain", err.Error())
		return
	}

	// Keep the spelling from the configuration when the API says the same.
	var have []string
	if !state.Nameservers.IsNull() && !state.Nameservers.IsUnknown() {
		resp.Diagnostics.Append(state.Nameservers.ElementsAs(ctx, &have, false)...)
	}
	if !mijnhost.SameNameservers(have, got.Nameservers) {
		state.Nameservers = stringSet(ctx, got.Nameservers, &resp.Diagnostics)
	}
	state.IsLocked = types.BoolValue(got.IsLocked)

	// DNSSEC is only read when it is managed here.
	if !state.DNSSEC.IsNull() {
		var d dnssecModel
		resp.Diagnostics.Append(state.DNSSEC.As(ctx, &d, basetypes.ObjectAsOptions{})...)
		now := dnssecModel{Enabled: types.BoolValue(got.DNSSECEnabled && len(got.DNSKeys) > 0), PublicKey: types.StringNull(), Flags: types.Int64Null(), Algorithm: types.Int64Null()}
		if now.Enabled.ValueBool() {
			k := got.DNSKeys[0]
			for _, key := range got.DNSKeys {
				if mijnhost.SamePublicKey(key.PublicKey, d.PublicKey.ValueString()) {
					k = key
				}
			}
			now.PublicKey = types.StringValue(k.PublicKey)
			if mijnhost.SamePublicKey(k.PublicKey, d.PublicKey.ValueString()) {
				now.PublicKey = d.PublicKey
			}
			now.Flags = types.Int64Value(int64(k.Flags))
			now.Algorithm = types.Int64Value(int64(k.Algorithm))
		}
		obj, diags := types.ObjectValueFrom(ctx, dnssecAttrTypes, now)
		resp.Diagnostics.Append(diags...)
		state.DNSSEC = obj
	}
	setComputed(ctx, &state, got, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Delete only stops managing the domain. Cancelling a domain is never done
// here, and the settings stay as they are.
func (r *domainResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (r *domainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(req.ID), "."))
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("domain"), domain)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), domain)...)
}

func setComputed(ctx context.Context, m *domainResourceModel, got *mijnhost.Domain, diags diagAppender) {
	m.Status = types.StringValue(got.Status)
	m.RenewalDate = types.StringValue(got.RenewalDate)
	m.ManagedDNS = types.BoolValue(got.ManagedDNS)
	ds := make([]attr.Value, 0, len(got.DSRecords))
	for _, r := range got.DSRecords {
		o, d := types.ObjectValue(dsAttrTypes, map[string]attr.Value{
			"key_tag":     types.Int64Value(int64(r.KeyTag)),
			"algorithm":   types.Int64Value(int64(r.Algorithm)),
			"digest_type": types.Int64Value(int64(r.DigestType)),
			"digest":      types.StringValue(r.Digest),
		})
		diags.Append(d...)
		ds = append(ds, o)
	}
	l, d := types.ListValue(types.ObjectType{AttrTypes: dsAttrTypes}, ds)
	diags.Append(d...)
	m.DSRecords = l
}

func stringSet(ctx context.Context, s []string, diags diagAppender) types.Set {
	v, d := types.SetValueFrom(ctx, types.StringType, nonNil(s))
	diags.Append(d...)
	return v
}

// sameNameserversAsState keeps the nameservers of the state in the plan when
// the configuration names the same ones in another way, such as with capitals
// or trailing dots.
func sameNameserversAsState() planmodifier.Set {
	return sameNameserversModifier{}
}

type sameNameserversModifier struct{}

func (sameNameserversModifier) Description(context.Context) string {
	return "Nameservers that differ only in case or a trailing dot are the same."
}

func (m sameNameserversModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (sameNameserversModifier) PlanModifySet(ctx context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	if req.State.Raw.IsNull() {
		return
	}
	// A new nameserver profile changes the nameservers; they are read back
	// after the apply.
	if req.ConfigValue.IsNull() {
		var cfgProfile, stateProfile types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("nameserver_profile"), &cfgProfile)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("nameserver_profile"), &stateProfile)...)
		if !cfgProfile.IsNull() && !cfgProfile.Equal(stateProfile) {
			resp.PlanValue = types.SetUnknown(types.StringType)
		}
		return
	}
	if req.StateValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	var cfg, state []string
	resp.Diagnostics.Append(req.ConfigValue.ElementsAs(ctx, &cfg, false)...)
	resp.Diagnostics.Append(req.StateValue.ElementsAs(ctx, &state, false)...)
	if mijnhost.SameNameservers(cfg, state) {
		resp.PlanValue = req.StateValue
	}
}

// diagAppender is what *diag.Diagnostics offers, so helpers can add to the
// diagnostics of any response.
type diagAppender interface {
	Append(...diag.Diagnostic)
	AddError(summary, detail string)
	HasError() bool
}
