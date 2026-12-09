data "mijnhost_domain" "example" {
  domain = "example.nl"
}

output "nameservers" {
  value = data.mijnhost_domain.example.nameservers
}
