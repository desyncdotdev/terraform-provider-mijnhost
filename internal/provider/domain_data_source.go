package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/mijnhost"
)

var (
	_ datasource.DataSource              = (*domainDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*domainDataSource)(nil)
)

// NewDomainDataSource reads the details of one domain in the account.
func NewDomainDataSource() datasource.DataSource {
	return &domainDataSource{}
}

type domainDataSource struct {
	client *mijnhost.Client
}

type domainModel struct {
	Domain        types.String `tfsdk:"domain"`
	Status        types.String `tfsdk:"status"`
	RenewalDate   types.String `tfsdk:"renewal_date"`
	Nameservers   types.List   `tfsdk:"nameservers"`
	ManagedDNS    types.Bool   `tfsdk:"managed_dns"`
	DNSSECEnabled types.Bool   `tfsdk:"dnssec_enabled"`
	IsLocked      types.Bool   `tfsdk:"is_locked"`
	Tags          types.List   `tfsdk:"tags"`
}

func (d *domainDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (d *domainDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Details of a domain in your account.",
		Attributes: map[string]schema.Attribute{
			"domain":         schema.StringAttribute{Required: true, MarkdownDescription: "Domain name, such as `example.nl`."},
			"status":         schema.StringAttribute{Computed: true, MarkdownDescription: "Status, such as `Active` or `Cancelled`."},
			"renewal_date":   schema.StringAttribute{Computed: true, MarkdownDescription: "Renewal date, `YYYY-MM-DD`."},
			"nameservers":    schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Nameservers of the domain."},
			"managed_dns":    schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether my.host runs the DNS of the domain."},
			"dnssec_enabled": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether DNSSEC is on."},
			"is_locked":      schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the domain is locked against transfers."},
			"tags":           schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Tags of the domain."},
		},
	}
}

func (d *domainDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *domainDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m domainModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	data, err := d.client.GetDomain(ctx, m.Domain.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not read the domain", err.Error())
		return
	}
	m.Status = types.StringValue(data.Status)
	m.RenewalDate = types.StringValue(data.RenewalDate)
	m.ManagedDNS = types.BoolValue(data.ManagedDNS)
	m.DNSSECEnabled = types.BoolValue(data.DNSSECEnabled)
	m.IsLocked = types.BoolValue(data.IsLocked)
	ns, diags := types.ListValueFrom(ctx, types.StringType, nonNil(data.Nameservers))
	resp.Diagnostics.Append(diags...)
	m.Nameservers = ns
	tags, diags := types.ListValueFrom(ctx, types.StringType, nonNil(data.Tags))
	resp.Diagnostics.Append(diags...)
	m.Tags = tags
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
