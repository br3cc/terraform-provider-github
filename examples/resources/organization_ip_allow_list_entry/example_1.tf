resource "github_organization_ip_allow_list_entry" "test" {
  ip        = "192.0.2.0/24"
  name      = "My IP Range Name"
  is_active = true
}
