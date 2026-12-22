package github

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	sdkterraform "github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func TestAccGithubOrganizationIpAllowListEntry(t *testing.T) {
	const resourceName = "github_organization_ip_allow_list_entry.test"
	sameID := statecheck.CompareValue(compare.ValuesSame())
	checks := func(ip, name string, active bool) []statecheck.StateCheck {
		return []statecheck.StateCheck{
			sameID.AddStateValue(resourceName, tfjsonpath.New("id")),
			statecheck.ExpectKnownValue(resourceName, tfjsonpath.New("ip"), knownvalue.StringExact(ip)),
			statecheck.ExpectKnownValue(resourceName, tfjsonpath.New("name"), knownvalue.StringExact(name)),
			statecheck.ExpectKnownValue(resourceName, tfjsonpath.New("is_active"), knownvalue.Bool(active)),
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { skipUnlessEnterprise(t) },
		ProviderFactories: providerFactories,
		CheckDestroy:      testAccCheckOrganizationIPEntryDestroy,
		Steps: []resource.TestStep{
			{
				Config: `
resource "github_organization_ip_allow_list_entry" "test" {
  ip   = "192.0.2.0/24"
  name = "Test entry"
}
`,
				ConfigStateChecks: checks("192.0.2.0/24", "Test entry", true),
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: `
resource "github_organization_ip_allow_list_entry" "test" {
  ip        = "198.51.100.0/24"
  name      = "Updated entry"
  is_active = false
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionUpdate),
					},
				},
				ConfigStateChecks: checks("198.51.100.0/24", "Updated entry", false),
			},
			{
				Config: `
resource "github_organization_ip_allow_list_entry" "test" {
  ip        = "198.51.100.0/24"
  name      = "Renamed while disabled"
  is_active = false
}
`,
				ConfigStateChecks: checks("198.51.100.0/24", "Renamed while disabled", false),
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: `
resource "github_organization_ip_allow_list_entry" "test" {
  ip = "198.51.100.0/24"
}
`,
				ConfigStateChecks: checks("198.51.100.0/24", "", true),
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccCheckOrganizationIPEntryDestroy(s *terraform.State) error {
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "github_organization_ip_allow_list_entry" {
			continue
		}
		entry, err := lookupOrganizationIPEntry(context.Background(), testAccConf.meta, rs.Primary.ID)
		if err != nil {
			return err
		}
		if entry != nil {
			return fmt.Errorf("IP allow list entry %q still exists", rs.Primary.ID)
		}
	}
	return nil
}

func TestOrganizationIPEntryValidation(t *testing.T) {
	validate := resourceGithubOrganizationIpAllowListEntry().Schema["ip"].ValidateDiagFunc
	for ip, valid := range map[string]bool{
		"192.0.2.1":       true,
		"198.51.100.0/24": true,
		"2001:db8::":      true,
		"2001:db8::/32":   true,
		"0.0.0.0/0":       false,
		"::/0":            false,
		"192.0.2.1/0":     false,
		"2001:db8::1/0":   false,
		"0.0.0.0/1":       true,
		"::/1":            true,
		"bad":             false,
		"192.0.2.1/33":    false,
		"::/129":          false,
	} {
		if validate(ip, nil).HasError() == valid {
			t.Errorf("unexpected validation result for %q", ip)
		}
	}
}

func testOrganizationIPEntry(t *testing.T, org, nullMutation string) (*Owner, *schema.ResourceData) {
	t.Helper()
	var node map[string]any
	if org != "expected" {
		node = map[string]any{"id": "entry", "owner": map[string]string{"id": org}, "name": "foreign"}
	}
	client := newTestGraphQLClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string
			Variables struct {
				Input     map[string]any
				Login, ID string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		vars := req.Variables
		input := vars.Input
		if input != nil && org != "expected" {
			t.Fatalf("unexpected mutation for owner %q: %s", org, req.Query)
		}
		switch {
		case strings.Contains(req.Query, "createIpAllowListEntry"):
			if input["ownerId"] != "expected" || input["isActive"] != true || input["allowListValue"] != "192.0.2.1" {
				t.Fatalf("unexpected create input: %v", input)
			}
			if nullMutation == "create" {
				mustWrite(w, `{"data":{"createIpAllowListEntry":{"ipAllowListEntry":null}}}`)
				return
			}
			node = map[string]any{
				"id":        "entry",
				"owner":     map[string]string{"id": org},
				"createdAt": "start",
				"updatedAt": "start",
			}
			maps.Copy(node, input)
			delete(node, "ownerId")
			mustWrite(w, `{"data":{"createIpAllowListEntry":{"ipAllowListEntry":{"id":"entry","createdAt":"start","updatedAt":"start"}}}}`)
		case strings.Contains(req.Query, "updateIpAllowListEntry"):
			if input["ipAllowListEntryId"] != "entry" || node == nil {
				t.Fatal("update of unknown entry")
			}
			if nullMutation == "update" {
				mustWrite(w, `{"data":{"updateIpAllowListEntry":{"ipAllowListEntry":null}}}`)
				return
			}
			maps.Copy(node, input)
			delete(node, "ipAllowListEntryId")
			node["updatedAt"] = "now"
			mustWrite(w, `{"data":{"updateIpAllowListEntry":{"ipAllowListEntry":{"updatedAt":"now"}}}}`)
		case strings.Contains(req.Query, "deleteIpAllowListEntry"):
			if input["ipAllowListEntryId"] != "entry" || node == nil {
				t.Fatal("delete of unknown entry")
			}
			node = nil
			mustWrite(w, `{"data":{"deleteIpAllowListEntry":{"clientMutationId":null}}}`)
		case vars.Login != "configured" || (vars.ID != "" && vars.ID != "entry"):
			t.Fatalf("unexpected lookup: %+v", vars)
		case vars.ID == "":
			mustWrite(w, `{"data":{"organization":{"id":"expected"}}}`)
		case org == "missing":
			mustWrite(w, ipEntryLookupErrors(ipEntryMissingError))
		default:
			if err := json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"organization": map[string]string{"id": "expected"}, "node": node}}); err != nil {
				t.Fatal(err)
			}
		}
	}))
	owner := &Owner{name: "configured", IsOrganization: true, v4client: client}
	d := schema.TestResourceDataRaw(t, resourceGithubOrganizationIpAllowListEntry().Schema, map[string]any{"ip": "192.0.2.1", "name": "old"})
	return owner, d
}

func TestOrganizationIPEntryLifecycle(t *testing.T) {
	owner, d := testOrganizationIPEntry(t, "expected", "")
	res := resourceGithubOrganizationIpAllowListEntry()
	ctx := t.Context()

	if diags := res.CreateContext(ctx, d, owner); diags.HasError() {
		t.Fatal(diags)
	}
	if d.Id() != "entry" || d.Get("created_at") != "start" {
		t.Fatal("missing entry ID or creation time")
	}

	read := func(id string) *schema.ResourceData {
		t.Helper()
		state := schema.TestResourceDataRaw(t, res.Schema, nil)
		state.SetId(id)
		if diags := res.ReadContext(ctx, state, owner); diags.HasError() {
			t.Fatal(diags)
		}
		return state
	}

	d = read(d.Id())
	if d.Get("name") != "old" {
		t.Fatal("read did not restore the name")
	}

	if err := d.Set("ip", "198.51.100.1"); err != nil {
		t.Fatal(err)
	}
	if err := d.Set("is_active", false); err != nil {
		t.Fatal(err)
	}
	if err := d.Set("name", ""); err != nil {
		t.Fatal(err)
	}
	if diags := res.UpdateContext(ctx, d, owner); diags.HasError() {
		t.Fatal(diags)
	}
	if d.Get("updated_at") != "now" {
		t.Fatal("update did not set the timestamp")
	}

	d = read(d.Id())
	if d.Get("created_at") != "start" || d.Get("updated_at") != "now" {
		t.Fatalf("unexpected timestamps after refresh: %v", d.State())
	}
	if d.Id() != "entry" || d.Get("ip") != "198.51.100.1" || d.Get("name") != "" || d.Get("is_active") != false {
		t.Fatalf("unexpected state after refresh: %v", d.State())
	}
	if diags := res.DeleteContext(ctx, d, owner); diags.HasError() {
		t.Fatal(diags)
	}
	entry, err := lookupOrganizationIPEntry(ctx, owner, "entry")
	if err != nil || entry != nil {
		t.Fatalf("after delete: entry=%v, err=%v", entry, err)
	}
}

func TestOrganizationIPEntryNullMutation(t *testing.T) {
	res := resourceGithubOrganizationIpAllowListEntry()
	ctx := t.Context()
	t.Run("create", func(t *testing.T) {
		owner, d := testOrganizationIPEntry(t, "expected", "create")
		if !res.CreateContext(ctx, d, owner).HasError() || d.Id() != "" {
			t.Error("accepted null create result")
		}
	})
	t.Run("update", func(t *testing.T) {
		owner, d := testOrganizationIPEntry(t, "expected", "update")
		if diags := res.CreateContext(ctx, d, owner); diags.HasError() {
			t.Fatal(diags)
		}
		if !res.UpdateContext(ctx, d, owner).HasError() || d.Get("updated_at") != "start" {
			t.Error("accepted null update result")
		}
	})
}

func TestOrganizationIPEntryMissing(t *testing.T) {
	owner, d := testOrganizationIPEntry(t, "missing", "")
	res := resourceGithubOrganizationIpAllowListEntry()
	d.SetId("entry")
	if diags := res.ReadContext(t.Context(), d, owner); diags.HasError() {
		t.Fatal(diags)
	}
	if d.Id() != "" {
		t.Error("read retained missing entry")
	}
	d.SetId("entry")
	if !res.UpdateContext(t.Context(), d, owner).HasError() {
		t.Error("updated missing entry")
	}
	if diags := res.DeleteContext(t.Context(), d, owner); diags.HasError() {
		t.Fatal(diags)
	}
}

func TestOrganizationIPEntryFailedUpdatePreservesState(t *testing.T) {
	owner, d := testOrganizationIPEntry(t, "other", "")
	d.SetId("entry")
	res := resourceGithubOrganizationIpAllowListEntry()
	ctx := t.Context()

	// Apply without a refresh so the update itself detects the foreign owner.
	state := d.State()
	config := sdkterraform.NewResourceConfigRaw(map[string]any{"ip": "198.51.100.1", "name": "old"})
	diff, err := res.Diff(ctx, state, config, owner)
	if err != nil {
		t.Fatal(err)
	}
	got, diags := res.Apply(ctx, state, diff, owner)
	if !diags.HasError() || !strings.Contains(diags[0].Summary, "does not belong") {
		t.Fatalf("expected an ownership error, got %v", diags)
	}
	if got == nil || got.Attributes["ip"] != "192.0.2.1" {
		t.Fatalf("failed update changed the IP: %v", got)
	}
}

func TestOrganizationIPEntryOwnership(t *testing.T) {
	for name, org := range map[string]string{"foreign organization": "other", "non-organization": ""} {
		t.Run(name, func(t *testing.T) {
			owner, d := testOrganizationIPEntry(t, org, "")
			d.SetId("entry")
			res := resourceGithubOrganizationIpAllowListEntry()
			ctx := t.Context()
			if !res.ReadContext(ctx, d, owner).HasError() {
				t.Error("accepted foreign read")
			}
			if !res.UpdateContext(ctx, d, owner).HasError() {
				t.Error("accepted foreign update")
			}
			if !res.DeleteContext(ctx, d, owner).HasError() {
				t.Error("accepted foreign delete")
			}
			if d.Get("name") != "old" || d.Id() != "entry" {
				t.Error("modified state")
			}
		})
	}
}

const (
	ipEntryDeniedError  = `{"message":"Resource not accessible by integration"}`
	ipEntryMissingError = `{"message":"Could not resolve to a node with the global id of 'entry'"}`
)

func ipEntryLookupErrors(errs ...string) string {
	return fmt.Sprintf(`{"data":{"organization":{"id":"expected"},"node":null},"errors":[%s]}`, strings.Join(errs, ","))
}

func TestOrganizationIPEntryReadErrors(t *testing.T) {
	for name, response := range map[string]string{
		"permission denied":       ipEntryLookupErrors(ipEntryDeniedError),
		"unresolved organization": `{"data":{"organization":null,"node":null}}`,
		"no data":                 `{"errors":[` + ipEntryMissingError + `]}`,
		"both unresolved":         `{"data":{"organization":null,"node":null},"errors":[` + ipEntryMissingError + `]}`,
		"missing then denied":     ipEntryLookupErrors(ipEntryMissingError, ipEntryDeniedError),
		"denied then missing":     ipEntryLookupErrors(ipEntryDeniedError, ipEntryMissingError),
		"different node":          ipEntryLookupErrors(`{"message":"Could not resolve to a node with the global id of 'other'"}`),
	} {
		t.Run(name, func(t *testing.T) {
			client := newTestGraphQLClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				mustWrite(w, response)
			}))
			owner := &Owner{name: "configured", IsOrganization: true, v4client: client}
			res := resourceGithubOrganizationIpAllowListEntry()
			d := schema.TestResourceDataRaw(t, res.Schema, map[string]any{"ip": "192.0.2.1"})
			d.SetId("entry")
			if !res.ReadContext(t.Context(), d, owner).HasError() {
				t.Error("expected a lookup error")
			}
			if d.Id() != "entry" || d.Get("ip") != "192.0.2.1" {
				t.Errorf("failed read modified state: %v", d.State())
			}
		})
	}
}

func TestOrganizationIPEntryDeleteErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		response  string
		wantError bool
	}{
		{"permission denied", `{"errors":[` + ipEntryDeniedError + `]}`, true},
		{"deleted after lookup", `{"errors":[` + ipEntryMissingError + `]}`, false},
		{"missing then denied", `{"errors":[` + ipEntryMissingError + `,` + ipEntryDeniedError + `]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mutationSent bool
			client := newTestGraphQLClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(mustRead(r.Body), "deleteIpAllowListEntry") {
					mutationSent = true
					mustWrite(w, tc.response)
					return
				}
				mustWrite(w, `{"data":{"organization":{"id":"expected"},"node":{"id":"entry","owner":{"id":"expected"}}}}`)
			}))
			owner := &Owner{name: "configured", IsOrganization: true, v4client: client}
			res := resourceGithubOrganizationIpAllowListEntry()
			d := schema.TestResourceDataRaw(t, res.Schema, nil)
			d.SetId("entry")
			diags := res.DeleteContext(t.Context(), d, owner)
			if !mutationSent {
				t.Fatal("delete mutation was not sent")
			}
			if diags.HasError() != tc.wantError {
				t.Fatalf("want error %t, got %v", tc.wantError, diags)
			}
		})
	}
}
