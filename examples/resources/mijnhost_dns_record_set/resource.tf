resource "mijnhost_dns_record_set" "www" {
  domain = "example.nl"
  name   = "www"
  type   = "A"
  ttl    = 3600
  values = ["192.0.2.10", "192.0.2.11"]
}

resource "mijnhost_dns_record_set" "mail" {
  domain = "example.nl"
  name   = "@"
  type   = "MX"
  values = ["10 mail.example.nl.", "20 backup.example.nl."]
}
