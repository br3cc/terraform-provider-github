---
page_title: "github_organization_ip_allow_list_entry (Resource) - GitHub"
description: |-
  Creates and manages IP allow list entries within a GitHub Organization
---

# github_organization_ip_allow_list_entry (Resource)

Manages an IP allow list entry for the GitHub Enterprise Cloud organization configured as the provider `owner`.

Authenticate as an organization owner using a classic personal access token with the [`admin:org` scope](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps). The [GitHub GraphQL reference](https://docs.github.com/en/graphql/reference/enterprise-admin#createipallowlistentry) does not list equivalent fine-grained token or GitHub App permissions for these mutations.

This resource does not enable enforcement. See [Managing allowed IP addresses for your organization](https://docs.github.com/en/enterprise-cloud@latest/organizations/keeping-your-organization-secure/managing-security-settings-for-your-organization/managing-allowed-ip-addresses-for-your-organization).

When enforcement is enabled, changes take effect immediately. Keep the Terraform runner’s IP address allowed while updating the list.

## Example Usage

```terraform
resource "github_organization_ip_allow_list_entry" "test" {
  ip        = "192.0.2.0/24"
  name      = "My IP Range Name"
  is_active = true
}
```

## Argument Reference

The following arguments are supported:

- `ip` - (Required) An IPv4 or IPv6 address or CIDR range. Changes update the entry in place. GitHub rejects ranges that cover the entire address space, including `0.0.0.0/0` and `::/0`.
- `name` - (Optional) A descriptive name for the IP allow list entry.
- `is_active` - (Optional) Whether the entry is currently active. Default: true.

## Attribute Reference

- `id` - The GraphQL node ID of the entry.
- `created_at` - The timestamp when the entry was created.
- `updated_at` - The timestamp when the entry was last updated.

## Import

Import an organization-owned entry using its GraphQL node ID from the [`github_organization_ip_allow_list` data source](../data-sources/organization_ip_allow_list.md). Entries automatically added by GitHub Apps cannot be edited, disabled, or deleted by the organization.

```shell
terraform import github_organization_ip_allow_list_entry.test IALE_kwHOC1234567890a
```
