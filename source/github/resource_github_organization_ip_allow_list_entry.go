package github

import (
	"context"
	"fmt"
	"net/netip"
	"reflect"
	"strings"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/shurcooL/githubv4"

	"github.com/integrations/terraform-provider-github/v6/internal/tfpluginv2util"
)

func resourceGithubOrganizationIpAllowListEntry() *schema.Resource {
	return &schema.Resource{
		Description:   "Manage a GitHub Organization IP Allow List Entry.",
		CreateContext: resourceGithubOrganizationIpAllowListEntryCreate,
		ReadContext:   resourceGithubOrganizationIpAllowListEntryRead,
		UpdateContext: resourceGithubOrganizationIpAllowListEntryUpdate,
		DeleteContext: resourceGithubOrganizationIpAllowListEntryDelete,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},

		Schema: map[string]*schema.Schema{
			"ip": {
				Type:             schema.TypeString,
				Required:         true,
				ValidateDiagFunc: validateOrganizationIPEntry,
				Description:      "An IP address or range of IP addresses in CIDR notation.",
			},
			"name": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "An optional name for the IP allow list entry.",
			},
			"is_active": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Whether the entry is currently active.",
			},
			"created_at": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Timestamp of when the entry was created.",
			},
			"updated_at": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Timestamp of when the entry was last updated.",
			},
		},
	}
}

func validateOrganizationIPEntry(v any, path cty.Path) diag.Diagnostics {
	value, ok := v.(string)
	if addr, err := netip.ParseAddr(value); ok && err == nil && addr.Zone() == "" {
		return nil
	}
	prefix, err := netip.ParsePrefix(value)
	if err == nil && prefix.Bits() > 0 {
		return nil
	}
	return diag.Diagnostics{{
		Severity:      diag.Error,
		Summary:       "Expected an IPv4 or IPv6 address or CIDR range with a nonzero prefix length",
		AttributePath: path,
	}}
}

func organizationIPEntryOwner(m any) (*Owner, diag.Diagnostics) {
	meta, ok := m.(*Owner)
	if !ok || meta == nil {
		return nil, diag.Errorf("expected provider metadata of type *Owner, got %T", m)
	}
	if ok, diags := checkOrganizationOK(meta); !ok {
		return nil, diags
	}
	return meta, nil
}

func resourceGithubOrganizationIpAllowListEntryCreate(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
	meta, diags := organizationIPEntryOwner(m)
	if diags.HasError() {
		return diags
	}

	client := meta.v4client
	orgName := meta.name

	organizationID, err := getOrganizationID(ctx, client, orgName)
	if err != nil {
		return diag.FromErr(err)
	}

	var mutation struct {
		CreateIpAllowListEntry struct {
			IpAllowListEntry *struct {
				ID        githubv4.String
				CreatedAt githubv4.String
				UpdatedAt githubv4.String
			}
		} `graphql:"createIpAllowListEntry(input: $input)"`
	}

	name := tfpluginv2util.Get[string](d, "name")
	input := githubv4.CreateIpAllowListEntryInput{
		OwnerID:        githubv4.ID(organizationID),
		AllowListValue: githubv4.String(tfpluginv2util.Get[string](d, "ip")),
		IsActive:       githubv4.Boolean(tfpluginv2util.Get[bool](d, "is_active")),
	}

	if name != "" {
		input.Name = new(githubv4.String(name))
	}

	err = client.Mutate(ctx, &mutation, input, nil)
	if err != nil {
		return diag.FromErr(err)
	}

	created := mutation.CreateIpAllowListEntry.IpAllowListEntry
	if created == nil || created.ID == "" {
		return diag.Errorf("GitHub returned no IP allow list entry ID for organization %q after creation", orgName)
	}
	d.SetId(string(created.ID))

	if err := d.Set("created_at", created.CreatedAt); err != nil {
		return diag.FromErr(err)
	}
	if err := d.Set("updated_at", created.UpdatedAt); err != nil {
		return diag.FromErr(err)
	}

	return nil
}

type organizationIPEntry struct {
	ID             githubv4.String
	AllowListValue githubv4.String
	Name           githubv4.String
	IsActive       githubv4.Boolean
	CreatedAt      githubv4.String
	UpdatedAt      githubv4.String
	Owner          struct {
		Organization struct {
			ID githubv4.String
		} `graphql:"... on Organization"`
	}
}

// The GraphQL client returns an unexported slice whose Error method reports
// only the first message. Never treat a mixed response as proof of deletion.
func isMissingOrganizationIPEntry(err error, id string) bool {
	errs := reflect.ValueOf(err)
	return errs.Kind() == reflect.Slice && errs.Len() == 1 &&
		strings.TrimSuffix(err.Error(), ".") == fmt.Sprintf("Could not resolve to a node with the global id of '%s'", id)
}

func lookupOrganizationIPEntry(ctx context.Context, owner *Owner, id string) (*organizationIPEntry, error) {
	var query struct {
		Organization struct{ ID githubv4.String } `graphql:"organization(login: $login)"`
		Node         *struct {
			IpAllowListEntry organizationIPEntry `graphql:"... on IpAllowListEntry"`
		} `graphql:"node(id: $id)"`
	}

	variables := map[string]any{
		"id":    githubv4.ID(id),
		"login": githubv4.String(owner.name),
	}

	if err := owner.v4client.Query(ctx, &query, variables); err != nil {
		if query.Organization.ID != "" && query.Node == nil && isMissingOrganizationIPEntry(err, id) {
			return nil, nil
		}
		return nil, err
	}
	if query.Organization.ID == "" {
		return nil, fmt.Errorf("could not resolve organization %q", owner.name)
	}
	if query.Node == nil {
		return nil, nil
	}
	entry := &query.Node.IpAllowListEntry
	if entry.ID == "" || entry.Owner.Organization.ID != query.Organization.ID {
		return nil, fmt.Errorf("IP allow list entry %q does not belong to organization %q", id, owner.name)
	}
	return entry, nil
}

func resourceGithubOrganizationIpAllowListEntryRead(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
	meta, diags := organizationIPEntryOwner(m)
	if diags.HasError() {
		return diags
	}

	entry, err := lookupOrganizationIPEntry(ctx, meta, d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	if entry == nil {
		tflog.Info(ctx, "Removing missing IP allow list entry from state", map[string]any{"id": d.Id()})
		d.SetId("")
		return nil
	}
	if err := d.Set("name", entry.Name); err != nil {
		return diag.FromErr(err)
	}
	if err := d.Set("ip", entry.AllowListValue); err != nil {
		return diag.FromErr(err)
	}
	if err := d.Set("is_active", entry.IsActive); err != nil {
		return diag.FromErr(err)
	}
	if err := d.Set("created_at", entry.CreatedAt); err != nil {
		return diag.FromErr(err)
	}
	if err := d.Set("updated_at", entry.UpdatedAt); err != nil {
		return diag.FromErr(err)
	}

	return nil
}

func resourceGithubOrganizationIpAllowListEntryUpdate(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
	// Otherwise the SDK records the planned IP even when the update fails.
	d.Partial(true)

	meta, diags := organizationIPEntryOwner(m)
	if diags.HasError() {
		return diags
	}

	entry, err := lookupOrganizationIPEntry(ctx, meta, d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	if entry == nil {
		return diag.Errorf("IP allow list entry %q not found", d.Id())
	}
	client := meta.v4client

	var mutation struct {
		UpdateIpAllowListEntry struct {
			IpAllowListEntry *struct {
				UpdatedAt githubv4.String
			}
		} `graphql:"updateIpAllowListEntry(input: $input)"`
	}

	name := tfpluginv2util.Get[string](d, "name")
	input := githubv4.UpdateIpAllowListEntryInput{
		Name:               new(githubv4.String(name)),
		IPAllowListEntryID: githubv4.ID(d.Id()),
		AllowListValue:     githubv4.String(tfpluginv2util.Get[string](d, "ip")),
		IsActive:           githubv4.Boolean(tfpluginv2util.Get[bool](d, "is_active")),
	}

	err = client.Mutate(ctx, &mutation, input, nil)
	if err != nil {
		return diag.FromErr(err)
	}

	updated := mutation.UpdateIpAllowListEntry.IpAllowListEntry
	if updated == nil || updated.UpdatedAt == "" {
		return diag.Errorf("GitHub returned no update timestamp for IP allow list entry %q", d.Id())
	}
	d.Partial(false)
	if err := d.Set("updated_at", updated.UpdatedAt); err != nil {
		return diag.FromErr(err)
	}

	return nil
}

func resourceGithubOrganizationIpAllowListEntryDelete(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
	meta, diags := organizationIPEntryOwner(m)
	if diags.HasError() {
		return diags
	}

	entry, err := lookupOrganizationIPEntry(ctx, meta, d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	if entry == nil {
		return nil
	}
	client := meta.v4client

	var mutation struct {
		DeleteIpAllowListEntry struct {
			ClientMutationID githubv4.String
		} `graphql:"deleteIpAllowListEntry(input: $input)"`
	}

	input := githubv4.DeleteIpAllowListEntryInput{
		IPAllowListEntryID: githubv4.ID(d.Id()),
	}

	err = client.Mutate(ctx, &mutation, input, nil)
	if err != nil && !isMissingOrganizationIPEntry(err, d.Id()) {
		return diag.FromErr(err)
	}

	return nil
}
