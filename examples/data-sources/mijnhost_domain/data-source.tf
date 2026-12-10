data "mijnhost_domain" "example" {
  domain = "example.nl"
}

output "renewal_date" {
  value = data.mijnhost_domain.example.renewal_date
}
