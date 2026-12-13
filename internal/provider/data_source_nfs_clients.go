package provider

import (
	"context"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/KDTheory/terraform-provider-unifidrive/internal/client"
)

const (
	errNotConfigured       = "Provider not configured"
	errNotConfiguredDetail = "The UniFi Drive client is missing."
)

var _ datasource.DataSourceWithConfigure = (*nfsClientsDataSource)(nil)

// nfsClientsDataSource: data "unifidrive_nfs_clients". Read-only NFS
// permissions. noRootSquash is not exposed: the NAS does not return it on
// read (the isolated state is read on the drive, data "unifidrive_drives").
type nfsClientsDataSource struct{ c *client.Client }

type nfsShareModel struct {
	ID         types.String `tfsdk:"id"`
	Name       types.String `tfsdk:"name"`
	Permission types.String `tfsdk:"permission"`
}

type nfsClientModel struct {
	Client types.String    `tfsdk:"client"`
	Async  types.Bool      `tfsdk:"async"`
	Shares []nfsShareModel `tfsdk:"shares"`
}

type nfsClientsModel struct {
	Clients []nfsClientModel `tfsdk:"clients"`
}

func newNFSClientsDataSource() datasource.DataSource { return &nfsClientsDataSource{} }

func (d *nfsClientsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, r *datasource.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_nfs_clients"
}

func (d *nfsClientsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, r *datasource.SchemaResponse) {
	const (
		descDS         = "Lists the NFS clients of the NAS and their permission on each shared drive. Read-only."
		descClients    = "NFS clients, sorted by client; the shared drives of each client are sorted by id."
		descClient     = "IP address or host name of the NFS client."
		descAsync      = "Whether the client uses asynchronous writes."
		descShares     = "Shared drives exported to this client."
		descShareID    = "Drive id."
		descShareName  = "Drive name."
		descPermission = "Permission of the client on the drive: `rw` (read-write) or `ro` (read-only)."
	)
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: desc, MarkdownDescription: desc}
	}
	r.Schema = schema.Schema{
		Description:         descDS,
		MarkdownDescription: descDS,
		Attributes: map[string]schema.Attribute{
			"clients": schema.ListNestedAttribute{
				Computed:            true,
				Description:         descClients,
				MarkdownDescription: descClients,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"client": str(descClient),
					"async":  schema.BoolAttribute{Computed: true, Description: descAsync, MarkdownDescription: descAsync},
					"shares": schema.ListNestedAttribute{
						Computed:            true,
						Description:         descShares,
						MarkdownDescription: descShares,
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"id":         str(descShareID),
							"name":       str(descShareName),
							"permission": str(descPermission),
						}},
					},
				}},
			},
		},
	}
}

func (d *nfsClientsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, r *datasource.ConfigureResponse) {
	d.c = clientFrom(req.ProviderData, &r.Diagnostics)
}

func (d *nfsClientsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, r *datasource.ReadResponse) {
	if d.c == nil {
		r.Diagnostics.AddError(errNotConfigured, errNotConfiguredDetail)
		return
	}
	n, err := d.c.ReadNFS(ctx)
	if err != nil {
		r.Diagnostics.AddError("Unable to read NFS permissions", err.Error())
		return
	}
	cs := append([]client.NFSConnection(nil), n.Connections...)
	sort.Slice(cs, func(i, j int) bool { return cs[i].Client < cs[j].Client })
	m := nfsClientsModel{Clients: make([]nfsClientModel, 0, len(cs))}
	for _, c := range cs {
		ps := append([]client.NFSSharedDrive(nil), c.SharedDrives...)
		sort.Slice(ps, func(i, j int) bool { return ps[i].ID < ps[j].ID })
		mc := nfsClientModel{Client: types.StringValue(c.Client), Async: types.BoolValue(c.Async), Shares: make([]nfsShareModel, 0, len(ps))}
		for _, p := range ps {
			mc.Shares = append(mc.Shares, nfsShareModel{ID: types.StringValue(p.ID), Name: types.StringValue(p.Name), Permission: types.StringValue(p.Permission)})
		}
		m.Clients = append(m.Clients, mc)
	}
	r.Diagnostics.Append(r.State.Set(ctx, &m)...)
}

// clientFrom returns the client set by the provider's Configure.
func clientFrom(data any, diags *diag.Diagnostics) *client.Client {
	if data == nil {
		return nil // Terraform may call Configure before the provider's.
	}
	c, ok := data.(*client.Client)
	if !ok {
		diags.AddError("Unexpected provider data", "Expected *client.Client.")
		return nil
	}
	return c
}

func sortDrives(ds []client.Drive) {
	sort.Slice(ds, func(i, j int) bool { return ds[i].Name < ds[j].Name })
}
