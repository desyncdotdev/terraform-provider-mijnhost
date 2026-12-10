// Package provider is the Terraform and OpenTofu provider for my.host.
package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/mijnhost"
)

var _ provider.Provider = (*mijnhostProvider)(nil)

type mijnhostProvider struct {
	version string
}

type providerModel struct {
	Token   types.String `tfsdk:"token"`
	BaseURL types.String `tfsdk:"base_url"`
}

// New returns a function that creates the provider, as providerserver needs.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &mijnhostProvider{version: version}
	}
}

func (p *mijnhostProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "mijnhost"
	resp.Version = p.version
}

func (p *mijnhostProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage your [my.host](https://my.host) (mijn.host) domains and DNS records.",
		Attributes: map[string]schema.Attribute{
			"token": schema.StringAttribute{
				MarkdownDescription: "Personal access token (`mh_pat_...`), created in the control panel under **My account → API access**. Can also be set with the `MIJNHOST_TOKEN` environment variable.",
				Optional:            true,
				Sensitive:           true,
			},
			"base_url": schema.StringAttribute{
				MarkdownDescription: "Address of the API. Defaults to `" + mijnhost.DefaultBaseURL + "`, or the `MIJNHOST_BASE_URL` environment variable.",
				Optional:            true,
			},
		},
	}
}

func (p *mijnhostProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	token := os.Getenv("MIJNHOST_TOKEN")
	if !cfg.Token.IsNull() && !cfg.Token.IsUnknown() {
		token = cfg.Token.ValueString()
	}
	baseURL := os.Getenv("MIJNHOST_BASE_URL")
	if !cfg.BaseURL.IsNull() && !cfg.BaseURL.IsUnknown() {
		baseURL = cfg.BaseURL.ValueString()
	}
	if token == "" {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "No token",
			"Set token in the provider block or the MIJNHOST_TOKEN environment variable. Create a token in the my.host control panel under My account → API access.")
		return
	}

	client, err := mijnhost.New(mijnhost.Config{
		Token:      token,
		BaseURL:    baseURL,
		UserAgent:  "terraform-provider-mijnhost/" + p.version + " (+https://github.com/desyncdotdev/terraform-provider-mijnhost)",
		MaxRetries: 5,
	})
	if err != nil {
		resp.Diagnostics.AddError("Could not set up the my.host client", err.Error())
		return
	}
	resp.DataSourceData = client
	resp.ResourceData = client
}

func (p *mijnhostProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewDNSRecordSetResource,
		NewDomainResource,
	}
}

func (p *mijnhostProvider) DataSources(context.Context) []func() datasource.DataSource {
	// The hand-written data sources, then one for every other GET operation
	// of the API, built from its description.
	return append([]func() datasource.DataSource{
		NewDomainDataSource,
	}, generatedDataSources()...)
}
