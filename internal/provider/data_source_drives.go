package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/KDTheory/terraform-provider-unifidrive/internal/client"
)

var _ datasource.DataSourceWithConfigure = (*drivesDataSource)(nil)

// drivesDataSource: data "unifidrive_drives". Read-only list of all drives.
type drivesDataSource struct{ c *client.Client }

type driveModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Type             types.String `tfsdk:"type"`
	Status           types.String `tfsdk:"status"`
	NFSIsolated      types.Bool   `tfsdk:"nfs_isolated"`
	Quota            types.Int64  `tfsdk:"quota"`
	EncryptionStatus types.String `tfsdk:"encryption_status"`
}

type drivesModel struct {
	Drives []driveModel `tfsdk:"drives"`
}

func newDrivesDataSource() datasource.DataSource { return &drivesDataSource{} }

func (d *drivesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, r *datasource.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_drives"
}

func (d *drivesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, r *datasource.SchemaResponse) {
	const (
		descDS       = "Lists every UniFi Drive drive of the NAS, shared and personal, including drives in NFS isolated mode. Read-only."
		descDrives   = "Drives, sorted by name."
		descID       = "Drive id. Use it as a key in the `shares` map of `unifidrive_nfs_clients`, or to import a `unifidrive_shared_drive`."
		descName     = "Drive name."
		descType     = "Drive type: `shared` or `personal`."
		descStatus   = "Drive status as reported by the NAS, for example `active`."
		descIsolated = "Whether the drive is in NFS Isolated mode. This mode is permanent on the NAS and is never changed by this provider. Null for a personal drive."
		descQuota    = "Quota as reported by the NAS."
		descEnc      = "Encryption status as reported by the NAS."
	)
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: desc, MarkdownDescription: desc}
	}
	r.Schema = schema.Schema{
		Description:         descDS,
		MarkdownDescription: descDS,
		Attributes: map[string]schema.Attribute{
			"drives": schema.ListNestedAttribute{
				Computed:            true,
				Description:         descDrives,
				MarkdownDescription: descDrives,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":                str(descID),
					"name":              str(descName),
					"type":              str(descType),
					"status":            str(descStatus),
					"nfs_isolated":      schema.BoolAttribute{Computed: true, Description: descIsolated, MarkdownDescription: descIsolated},
					"quota":             schema.Int64Attribute{Computed: true, Description: descQuota, MarkdownDescription: descQuota},
					"encryption_status": str(descEnc),
				}},
			},
		},
	}
}

func (d *drivesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, r *datasource.ConfigureResponse) {
	d.c = clientFrom(req.ProviderData, &r.Diagnostics)
}

func (d *drivesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, r *datasource.ReadResponse) {
	if d.c == nil {
		r.Diagnostics.AddError(errNotConfigured, errNotConfiguredDetail)
		return
	}
	ds, err := d.c.ListDrives(ctx)
	if err != nil {
		r.Diagnostics.AddError("Unable to read drives", err.Error())
		return
	}
	sortDrives(ds)
	m := drivesModel{Drives: make([]driveModel, 0, len(ds))}
	for _, x := range ds {
		iso := types.BoolNull()
		if x.NFSIsolated != nil {
			iso = types.BoolValue(*x.NFSIsolated)
		}
		m.Drives = append(m.Drives, driveModel{
			ID: types.StringValue(x.ID), Name: types.StringValue(x.Name),
			Type: types.StringValue(x.Type), Status: types.StringValue(x.Status),
			NFSIsolated: iso, Quota: types.Int64Value(x.Quota),
			EncryptionStatus: types.StringValue(x.Protections.EncryptionStatus),
		})
	}
	r.Diagnostics.Append(r.State.Set(ctx, &m)...)
}
