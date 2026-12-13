package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/KDTheory/terraform-provider-unifidrive/internal/client"
)

var (
	_ resource.ResourceWithConfigure      = (*sharedDriveResource)(nil)
	_ resource.ResourceWithImportState    = (*sharedDriveResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*sharedDriveResource)(nil)
	_ resource.ResourceWithValidateConfig = (*sharedDriveResource)(nil)
)

// sharedDriveResource: resource "unifidrive_shared_drive".
//
// Scope, by design:
//   - creation of an empty shared drive (no quota, no encryption, no
//     member), on the storage pool of the existing shared drives;
//   - import and read of an existing shared drive;
//   - rename only, and rejected unless allow_rename = true (it changes the
//     NFS export path and breaks existing mounts);
//   - deletion is NEVER sent to the NAS: deleting a shared drive erases its
//     data. Removing the resource only removes it from the Terraform state.
type sharedDriveResource struct{ c *client.Client }

type sharedDriveResourceModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Type             types.String `tfsdk:"type"`
	Status           types.String `tfsdk:"status"`
	NFSIsolated      types.Bool   `tfsdk:"nfs_isolated"`
	Quota            types.Int64  `tfsdk:"quota"`
	EncryptionStatus types.String `tfsdk:"encryption_status"`
	AllowRename      types.Bool   `tfsdk:"allow_rename"`
	StoragePoolID    types.String `tfsdk:"storage_pool_id"`
}

func newSharedDriveResource() resource.Resource { return &sharedDriveResource{} }

func (r *sharedDriveResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_shared_drive"
}

func (r *sharedDriveResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	const (
		descResource = "A UniFi Drive shared drive, managed through the private, undocumented API of the UniFi Drive web application.\n\n" +
			"Creating the resource creates an empty shared drive (no quota, no encryption, no member, not exported to any NFS client) " +
			"on the storage pool of the existing shared drives. Existing shared drives can be imported by id.\n\n" +
			"**Deletion never deletes data**: destroying the resource or removing its block only removes it from the Terraform state; " +
			"the shared drive and its data stay on the NAS. Delete a shared drive from the UniFi Drive web UI if you really mean to.\n\n" +
			"**Renaming** is rejected unless `allow_rename = true`. A rename changes the NFS export path " +
			"(`/var/nfs/shared/<name>`) and breaks existing NFS mounts."
		descID       = "Drive id. Import an existing shared drive with `terraform import unifidrive_shared_drive.<name> <id>`."
		descName     = "Name of the shared drive. Changing it RENAMES the drive and changes its NFS export path (`/var/nfs/shared/<name>`): rejected unless `allow_rename = true`. Allowed characters: letters, digits, `_` and `.` (no leading dot, no `..`, no hyphen, at most 63 bytes, not a reserved system name)."
		descAllow    = "Allow renaming the shared drive. Defaults to `false`. Set it only for a reviewed change: a rename breaks the NFS mounts that use the old path."
		descType     = "Drive type, always `shared`."
		descStatus   = "Drive status as reported by the NAS."
		descIsolated = "Whether the drive is in NFS Isolated mode (read-only; this provider never enables it, as it is permanent on the NAS)."
		descQuota    = "Quota as reported by the NAS (read-only)."
		descEnc      = "Encryption status as reported by the NAS."
		descPool     = "Storage pool of the drive. On creation, defaults to the pool of the existing shared drives when there is exactly one. Cannot be changed afterwards."
	)
	computed := func(d string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: d, MarkdownDescription: d,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}}
	}
	resp.Schema = schema.Schema{
		Description:         descResource,
		MarkdownDescription: descResource,
		Attributes: map[string]schema.Attribute{
			"id":   computed(descID),
			"name": schema.StringAttribute{Required: true, Description: descName, MarkdownDescription: descName},
			"allow_rename": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: descAllow, MarkdownDescription: descAllow},
			"type":              computed(descType),
			"status":            computed(descStatus),
			"nfs_isolated":      schema.BoolAttribute{Computed: true, Description: descIsolated, MarkdownDescription: descIsolated},
			"quota":             schema.Int64Attribute{Computed: true, Description: descQuota, MarkdownDescription: descQuota},
			"encryption_status": computed(descEnc),
			"storage_pool_id": schema.StringAttribute{Optional: true, Computed: true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Description:         descPool,
				MarkdownDescription: descPool},
		},
	}
}

func (r *sharedDriveResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig: the name must be usable as is (no silent trimming, which
// would give an inconsistent result after apply).
func (r *sharedDriveResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var name types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("name"), &name)...)
	if resp.Diagnostics.HasError() || name.IsNull() || name.IsUnknown() {
		return
	}
	if err := client.ValidateSharedDriveName(name.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Invalid shared drive name", err.Error())
	}
}

// ModifyPlan: checks creation at plan time (free name, known pool), warns
// on removal, and rejects a pool change or a rename without allow_rename.
func (r *sharedDriveResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	switch {
	case req.Plan.Raw.IsNull():
		resp.Diagnostics.AddWarning("The shared drive will not be deleted",
			"unifidrive_shared_drive will only be removed from the Terraform state. The shared drive and its data stay on the NAS. "+
				"To delete a shared drive, use the UniFi Drive web UI.")
	case req.State.Raw.IsNull():
		r.planCreate(ctx, req, resp)
	default:
		var before, after sharedDriveResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &before)...)
		resp.Diagnostics.Append(req.Plan.Get(ctx, &after)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if !after.StoragePoolID.IsUnknown() && !after.StoragePoolID.IsNull() && !before.StoragePoolID.IsNull() &&
			after.StoragePoolID.ValueString() != before.StoragePoolID.ValueString() {
			resp.Diagnostics.AddAttributeError(path.Root("storage_pool_id"), "Storage pool change rejected",
				"A shared drive cannot be moved to another storage pool by this provider (current pool: "+before.StoragePoolID.ValueString()+").")
			return
		}
		if !after.Name.IsUnknown() && after.Name.ValueString() != before.Name.ValueString() {
			if !after.AllowRename.ValueBool() {
				resp.Diagnostics.AddAttributeError(path.Root("name"), "Rename rejected",
					`"`+before.Name.ValueString()+`" -> "`+after.Name.ValueString()+`": renaming changes the NFS export path `+
						"and breaks existing mounts. To rename anyway, set allow_rename = true.")
				return
			}
			resp.Diagnostics.AddWarning("Renaming a shared drive",
				`"`+before.Name.ValueString()+`" will become "`+after.Name.ValueString()+`". `+
					"The NFS export path will change too (/var/nfs/shared/"+after.Name.ValueString()+"): "+
					"mounts that use the old path will break.")
		}
	}
}

// planCreate reads the NAS (read-only), rejects at plan time a name already
// taken or an unknown pool, and sets the chosen pool in the plan.
func (r *sharedDriveResource) planCreate(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var plan sharedDriveResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || r.c == nil || plan.Name.IsUnknown() {
		return
	}
	var configuredPool types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("storage_pool_id"), &configuredPool)...)
	if resp.Diagnostics.HasError() || configuredPool.IsUnknown() {
		return
	}
	ds, err := r.c.ListDrives(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read drives", err.Error())
		return
	}
	pool, _, err := client.PlanCreateSharedDrive(ds, plan.Name.ValueString(), configuredPool.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Creation rejected", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("storage_pool_id"), pool)...)
	resp.Diagnostics.AddWarning("Creating a shared drive",
		`"`+plan.Name.ValueString()+`" will be created empty on pool `+pool+": no quota, no encryption, no member, "+
			"and not exported to any NFS client. If a shared drive with this name disappeared from the NAS, it is created again, empty.")
}

func (r *sharedDriveResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.c == nil {
		resp.Diagnostics.AddError(errNotConfigured, errNotConfiguredDetail)
		return
	}
	var plan sharedDriveResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	d, err := r.c.CreateSharedDrive(ctx, plan.Name.ValueString(), plan.StoragePoolID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Shared drive creation rejected or failed", err.Error())
		return
	}
	m := modelFromDrive(d)
	m.AllowRename = plan.AllowRename
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *sharedDriveResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m sharedDriveResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.read(ctx, m.ID.ValueString(), &m, resp)
	if resp.Diagnostics.HasError() || m.ID.IsNull() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *sharedDriveResource) read(ctx context.Context, id string, m *sharedDriveResourceModel, resp *resource.ReadResponse) {
	if r.c == nil {
		resp.Diagnostics.AddError(errNotConfigured, errNotConfiguredDetail)
		return
	}
	d, err := r.c.DriveByID(ctx, id)
	if errors.Is(err, client.ErrDriveNotFound) {
		// Gone from the NAS: remove it from the state; the next plan will
		// then offer to create it again, empty (with a warning at plan time).
		resp.State.RemoveResource(ctx)
		m.ID = types.StringNull()
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read the shared drive", err.Error())
		return
	}
	if d.Type != "shared" {
		resp.Diagnostics.AddError("Not a shared drive", "unifidrive_shared_drive only manages shared drives; "+id+" is of type "+d.Type+".")
		return
	}
	keep := m.AllowRename
	*m = modelFromDrive(d)
	m.AllowRename = keep
	if m.AllowRename.IsNull() || m.AllowRename.IsUnknown() {
		m.AllowRename = types.BoolValue(false) // after an import
	}
}

func (r *sharedDriveResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.c == nil {
		resp.Diagnostics.AddError(errNotConfigured, errNotConfiguredDetail)
		return
	}
	var plan, state sharedDriveResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	switch {
	case !plan.AllowRename.ValueBool() && plan.Name.ValueString() != state.Name.ValueString():
		// Already rejected at plan time; second lock.
		resp.Diagnostics.AddError("Rename rejected", "allow_rename = true is required to rename a shared drive.")
		return
	case !plan.AllowRename.ValueBool():
		// Without allow_rename, no write at all, even if the state is stale
		// (apply -refresh=false after a manual rename): just read again.
	default:
		if err := r.c.RenameSharedDrive(ctx, state.ID.ValueString(), plan.Name.ValueString()); err != nil {
			resp.Diagnostics.AddError("Rename rejected or failed", err.Error())
			return
		}
	}
	d, err := r.c.DriveByID(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read the shared drive after the update", err.Error())
		return
	}
	m := modelFromDrive(d)
	m.AllowRename = plan.AllowRename
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Delete deliberately makes no call to the NAS.
func (r *sharedDriveResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *sharedDriveResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func modelFromDrive(d client.Drive) sharedDriveResourceModel {
	iso := types.BoolNull()
	if d.NFSIsolated != nil {
		iso = types.BoolValue(*d.NFSIsolated)
	}
	return sharedDriveResourceModel{
		ID: types.StringValue(d.ID), Name: types.StringValue(d.Name), Type: types.StringValue(d.Type),
		Status: types.StringValue(d.Status), NFSIsolated: iso, Quota: types.Int64Value(d.Quota),
		EncryptionStatus: types.StringValue(d.Protections.EncryptionStatus),
		StoragePoolID:    types.StringValue(d.StoragePoolID),
	}
}
