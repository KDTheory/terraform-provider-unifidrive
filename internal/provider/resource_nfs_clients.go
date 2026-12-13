package provider

import (
	"context"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/KDTheory/terraform-provider-unifidrive/internal/client"
)

// nfsResourceID: the NAS has a single NFS list, so the resource is a singleton.
const nfsResourceID = "nfs"

var (
	_ resource.ResourceWithConfigure      = (*nfsClientsResource)(nil)
	_ resource.ResourceWithImportState    = (*nfsClientsResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*nfsClientsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*nfsClientsResource)(nil)
)

// nfsClientsResource: resource "unifidrive_nfs_clients". The whole NFS list
// of the NAS.
//
// Safety rails:
//   - at plan time the NAS is read and PlanNFS rejects any client present on
//     the NAS but not declared, and any unknown or personal drive;
//   - writes only go through ApplyNFS (fresh read, isolation lock);
//   - noRootSquash is not configurable: it is copied from the drive state;
//   - deletion removes the resource from the state WITHOUT sending anything
//     to the NAS.
type nfsClientsResource struct{ c *client.Client }

type declaredClientModel struct {
	Client types.String `tfsdk:"client"`
	Async  types.Bool   `tfsdk:"async"`
	// types.Map rather than map[string]types.String: a key may be unknown at
	// plan time (reference to a unifidrive_shared_drive created in the same
	// apply).
	Shares types.Map `tfsdk:"shares"`
}

type nfsClientsResourceModel struct {
	ID      types.String          `tfsdk:"id"`
	Clients []declaredClientModel `tfsdk:"clients"`
}

func newNFSClientsResource() resource.Resource { return &nfsClientsResource{} }

func (r *nfsClientsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nfs_clients"
}

func (r *nfsClientsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	const (
		descResource = "The WHOLE list of NFS clients of the NAS and their permission on each shared drive, managed through the private, " +
			"undocumented API of the UniFi Drive web application.\n\n" +
			"The NAS replaces the entire list on every write, so this resource manages the whole list: declare every client. " +
			"A client present on the NAS but missing from the configuration makes the plan fail instead of silently losing its access. " +
			"There can be only one instance of this resource per NAS; import the current list with `terraform import unifidrive_nfs_clients.<name> nfs`.\n\n" +
			"The NFS Isolated mode (no root squash) is never enabled by this provider, because it is permanent on the NAS: " +
			"drives that are already isolated stay isolated.\n\n" +
			"**Deletion never changes the NAS**: destroying the resource or removing its block only removes it from the Terraform state; " +
			"the NFS list on the NAS stays as it is."
		descID      = "Always `nfs`."
		descClients = "Every NFS client of the NAS and its permissions."
		descClient  = "IP address or host name of the NFS client, without spaces."
		descAsync   = "Use asynchronous writes for this client. Defaults to `false`."
		descShares  = "Map of drive id (see the `unifidrive_drives` data source or `unifidrive_shared_drive.<name>.id`) to permission: `rw` (read-write) or `ro` (read-only)."
	)
	resp.Schema = schema.Schema{
		Description:         descResource,
		MarkdownDescription: descResource,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				Description:         descID,
				MarkdownDescription: descID,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"clients": schema.SetNestedAttribute{
				Required:            true,
				Description:         descClients,
				MarkdownDescription: descClients,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"client": schema.StringAttribute{Required: true, Description: descClient, MarkdownDescription: descClient},
					"async": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
						Description: descAsync, MarkdownDescription: descAsync},
					"shares": schema.MapAttribute{Required: true, ElementType: types.StringType,
						Description: descShares, MarkdownDescription: descShares},
				}},
			},
		},
	}
}

func (r *nfsClientsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig: errors visible without even reading the NAS.
func (r *nfsClientsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m nfsClientsResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, c := range m.Clients {
		if c.Client.IsUnknown() || c.Client.IsNull() {
			continue
		}
		v := c.Client.ValueString()
		if v == "" || strings.ContainsAny(v, " \t\n") {
			resp.Diagnostics.AddAttributeError(path.Root("clients"), "Invalid client", "empty client or client with a space: "+v)
		}
		shares, known := sharesOf(ctx, c, &resp.Diagnostics)
		if !known {
			continue
		}
		for id, p := range shares {
			if p.IsUnknown() {
				continue
			}
			if p.ValueString() != client.PermissionRW && p.ValueString() != client.PermissionRO {
				resp.Diagnostics.AddAttributeError(path.Root("clients"), "Invalid permission",
					v+" / "+id+": "+p.ValueString()+" (expected rw or ro)")
			}
		}
	}
}

// ModifyPlan reads the NAS and rejects the plan if it would make a client
// lose its access.
func (r *nfsClientsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		resp.Diagnostics.AddWarning("The NAS will not be changed",
			"unifidrive_nfs_clients will only be removed from the Terraform state. The NFS list on the NAS stays as it is.")
		return
	}
	if r.c == nil {
		return
	}
	// Only the clients matter: id is unknown on creation, and the check must
	// run anyway.
	var m nfsClientsResourceModel
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("clients"), &m.Clients)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, c := range m.Clients {
		if c.Client.IsUnknown() || c.Async.IsUnknown() {
			return // value computed later: checked again at apply by ApplyNFS
		}
		shares, known := sharesOf(ctx, c, &resp.Diagnostics)
		if !known || resp.Diagnostics.HasError() {
			return // checked again at apply by ApplyNFS, with known values
		}
		for _, p := range shares {
			if p.IsUnknown() {
				return
			}
		}
	}
	current, err := r.c.ReadNFS(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read NFS permissions", err.Error())
		return
	}
	drives, err := r.c.ListDrives(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read drives", err.Error())
		return
	}
	declared, diags := declaredClients(ctx, m)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := client.PlanNFS(current, drives, declared); err != nil {
		resp.Diagnostics.AddError("NFS plan rejected", err.Error())
	}
}

func (r *nfsClientsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *nfsClientsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *nfsClientsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	if r.c == nil {
		resp.Diagnostics.AddError(errNotConfigured, errNotConfiguredDetail)
		return
	}
	n, err := r.c.ReadNFS(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read NFS permissions", err.Error())
		return
	}
	m := stateFromNAS(n)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Delete deliberately makes no call to the NAS.
func (r *nfsClientsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *nfsClientsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != nfsResourceID {
		resp.Diagnostics.AddError("Invalid import id", "Use: terraform import <address> nfs")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), nfsResourceID)...)
}

func (r *nfsClientsResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics) {
	if r.c == nil {
		diags.AddError(errNotConfigured, errNotConfiguredDetail)
		return
	}
	var m nfsClientsResourceModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	declared, dd := declaredClients(ctx, m)
	diags.Append(dd...)
	if diags.HasError() {
		return
	}
	if _, err := r.c.ApplyNFS(ctx, declared); err != nil {
		diags.AddError("NFS write rejected or failed", err.Error())
		return
	}
	n, err := r.c.ReadNFS(ctx)
	if err != nil {
		diags.AddError("Unable to read NFS permissions after the write", err.Error())
		return
	}
	s := stateFromNAS(n)
	diags.Append(state.Set(ctx, &s)...)
}

// sharesOf reads the shares map of a client. known = false when the map (or
// one of its keys) is only known at apply time.
func sharesOf(ctx context.Context, c declaredClientModel, diags *diag.Diagnostics) (map[string]types.String, bool) {
	if c.Shares.IsUnknown() {
		return nil, false
	}
	shares := map[string]types.String{}
	if c.Shares.IsNull() {
		return shares, true
	}
	diags.Append(c.Shares.ElementsAs(ctx, &shares, false)...)
	return shares, true
}

// declaredClients is only called when everything is known (apply, or plan
// without unknown values). A value still unknown is an error: nothing is sent
// to the NAS.
func declaredClients(ctx context.Context, m nfsClientsResourceModel) ([]client.DeclaredClient, diag.Diagnostics) {
	var diags diag.Diagnostics
	out := make([]client.DeclaredClient, 0, len(m.Clients))
	for _, c := range m.Clients {
		tfShares, known := sharesOf(ctx, c, &diags)
		if !known {
			diags.AddError("Unknown NFS shares", "the shares of "+c.Client.ValueString()+" are not known yet")
			return nil, diags
		}
		shares := map[string]string{}
		for id, p := range tfShares {
			if p.IsUnknown() || p.IsNull() {
				diags.AddError("Unknown NFS permission", c.Client.ValueString()+" / "+id)
				return nil, diags
			}
			shares[id] = p.ValueString()
		}
		out = append(out, client.DeclaredClient{Client: c.Client.ValueString(), Async: c.Async.ValueBool(), SharedDrives: shares})
	}
	return out, diags
}

func stateFromNAS(n client.NFSSettings) nfsClientsResourceModel {
	cs := append([]client.NFSConnection(nil), n.Connections...)
	sort.Slice(cs, func(i, j int) bool { return cs[i].Client < cs[j].Client })
	m := nfsClientsResourceModel{ID: types.StringValue(nfsResourceID), Clients: make([]declaredClientModel, 0, len(cs))}
	for _, c := range cs {
		shares := map[string]attr.Value{}
		for _, p := range c.SharedDrives {
			shares[p.ID] = types.StringValue(p.Permission)
		}
		m.Clients = append(m.Clients, declaredClientModel{Client: types.StringValue(c.Client), Async: types.BoolValue(c.Async),
			Shares: types.MapValueMust(types.StringType, shares)})
	}
	return m
}
