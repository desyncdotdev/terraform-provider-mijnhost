resource "mijnhost_domain_dns_record" "www" {
  domain = "example.nl"
  name   = "www"
  type   = "A"
  value  = "192.0.2.10"
  ttl    = 3600
}

# One resource per value: a name with two MX records is two resources.
resource "mijnhost_domain_dns_record" "mail" {
  for_each = toset(["10 mail.example.nl.", "20 backup.example.nl."])

  domain = "example.nl"
  name   = "@"
  type   = "MX"
  value  = each.value
}
