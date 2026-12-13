// Package provider exposes the UniFi Drive client to Terraform.
//
// Data sources (read-only): unifidrive_drives, unifidrive_nfs_clients.
// Resources: unifidrive_nfs_clients (the whole NFS client list) and
// unifidrive_shared_drive (create, import, rename; never delete).
package provider

import (
	"context"
	"os"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/KDTheory/terraform-provider-unifidrive/internal/client"
)

// Environment variables read when the matching provider attribute is unset.
const (
	envURL                = "UNIFIDRIVE_URL"
	envUsername           = "UNIFIDRIVE_USERNAME"
	envPassword           = "UNIFIDRIVE_PASSWORD" //nolint:gosec // G101: an environment variable name, not a credential.
	envCACertFile         = "UNIFIDRIVE_CA_CERT_FILE"
	envInsecureSkipVerify = "UNIFIDRIVE_INSECURE_SKIP_VERIFY"
)

var _ provider.Provider = (*unifiDriveProvider)(nil)

type unifiDriveProvider struct{ version string }

// New returns the constructor expected by providerserver.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &unifiDriveProvider{version: version} }
}

type providerModel struct {
	URL                types.String `tfsdk:"url"`
	Username           types.String `tfsdk:"username"`
	Password           types.String `tfsdk:"password"`
	CACertFile         types.String `tfsdk:"ca_cert_file"`
	InsecureSkipVerify types.Bool   `tfsdk:"insecure_skip_verify"`
}

func (p *unifiDriveProvider) Metadata(_ context.Context, _ provider.MetadataRequest, r *provider.MetadataResponse) {
	r.TypeName = "unifidrive"
	r.Version = p.version
}

func (p *unifiDriveProvider) Schema(_ context.Context, _ provider.SchemaRequest, r *provider.SchemaResponse) {
	const (
		descProvider = "Manages the shared drives and NFS permissions of a UniFi Drive NAS through the private, " +
			"undocumented API of the UniFi Drive web application, using the session of a local UniFi OS account. " +
			"The API may change with any firmware update."
		descURL      = "Base URL of the NAS, for example `https://192.0.2.10`. Must use HTTPS. Can also be set with the `UNIFIDRIVE_URL` environment variable."
		descUsername = "Local UniFi OS account used to log in. Use a dedicated account that is an administrator of the Drive application only, without MFA. Can also be set with the `UNIFIDRIVE_USERNAME` environment variable."
		descPassword = "Password of the account. Prefer the `UNIFIDRIVE_PASSWORD` environment variable over writing it in a `.tf` file."
		descCA       = "Path to a PEM file with the certificate authority that signs the NAS certificate. Defaults to the system trust store. Can also be set with the `UNIFIDRIVE_CA_CERT_FILE` environment variable."
		descInsecure = "Skip verification of the NAS TLS certificate. Not recommended: prefer `ca_cert_file`. Can also be set with the `UNIFIDRIVE_INSECURE_SKIP_VERIFY` environment variable (`true` or `1`). Defaults to `false`."
	)
	r.Schema = schema.Schema{
		Description:         descProvider,
		MarkdownDescription: descProvider,
		Attributes: map[string]schema.Attribute{
			"url":                  schema.StringAttribute{Optional: true, Description: descURL, MarkdownDescription: descURL},
			"username":             schema.StringAttribute{Optional: true, Description: descUsername, MarkdownDescription: descUsername},
			"password":             schema.StringAttribute{Optional: true, Sensitive: true, Description: descPassword, MarkdownDescription: descPassword},
			"ca_cert_file":         schema.StringAttribute{Optional: true, Description: descCA, MarkdownDescription: descCA},
			"insecure_skip_verify": schema.BoolAttribute{Optional: true, Description: descInsecure, MarkdownDescription: descInsecure},
		},
	}
}

func stringOrEnv(v types.String, env string) string {
	if !v.IsNull() && !v.IsUnknown() && v.ValueString() != "" {
		return v.ValueString()
	}
	return os.Getenv(env)
}

func (p *unifiDriveProvider) Configure(ctx context.Context, req provider.ConfigureRequest, r *provider.ConfigureResponse) {
	var m providerModel
	r.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if r.Diagnostics.HasError() {
		return
	}
	// A value still unknown (computed later) must not silently fall back to
	// the environment variable.
	for name, v := range map[string]types.String{"url": m.URL, "username": m.Username, "password": m.Password, "ca_cert_file": m.CACertFile} {
		if v.IsUnknown() {
			r.Diagnostics.AddAttributeError(path.Root(name), "Unknown value", "The value of "+name+" must be known at plan time.")
		}
	}
	if m.InsecureSkipVerify.IsUnknown() {
		r.Diagnostics.AddAttributeError(path.Root("insecure_skip_verify"), "Unknown value", "The value of insecure_skip_verify must be known at plan time.")
	}
	if r.Diagnostics.HasError() {
		return
	}
	insecure := m.InsecureSkipVerify.ValueBool()
	if m.InsecureSkipVerify.IsNull() {
		if v := os.Getenv(envInsecureSkipVerify); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				r.Diagnostics.AddAttributeError(path.Root("insecure_skip_verify"), "Invalid environment variable",
					envInsecureSkipVerify+" must be true, false, 1 or 0, got "+strconv.Quote(v)+".")
				return
			}
			insecure = b
		}
	}
	cfg := client.Config{
		URL:                stringOrEnv(m.URL, envURL),
		Username:           stringOrEnv(m.Username, envUsername),
		Password:           stringOrEnv(m.Password, envPassword),
		InsecureSkipVerify: insecure,
	}
	if f := stringOrEnv(m.CACertFile, envCACertFile); f != "" {
		pem, err := os.ReadFile(f) //nolint:gosec // path chosen by the user
		if err != nil {
			r.Diagnostics.AddAttributeError(path.Root("ca_cert_file"), "Unreadable CA certificate", err.Error())
			return
		}
		cfg.CAPEM = pem
	}
	c, err := client.New(cfg)
	if err != nil {
		r.Diagnostics.AddError("Incomplete UniFi Drive configuration", err.Error())
		return
	}
	r.DataSourceData = c
	r.ResourceData = c
}

func (p *unifiDriveProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{newDrivesDataSource, newNFSClientsDataSource}
}

func (p *unifiDriveProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{newNFSClientsResource, newSharedDriveResource}
}
