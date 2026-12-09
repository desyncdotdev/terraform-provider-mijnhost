# A domain registered at mijn.host whose DNS runs at Cloudflare.
resource "mijnhost_domain" "example" {
  domain      = "example.nl"
  nameservers = cloudflare_zone.example.name_servers

  dnssec = {
    enabled    = true
    public_key = cloudflare_zone_dnssec.example.public_key
    flags      = cloudflare_zone_dnssec.example.flags
    algorithm  = cloudflare_zone_dnssec.example.algorithm
  }
}

# A domain that uses the nameservers of mijn.host.
resource "mijnhost_domain" "other" {
  domain             = "example.com"
  nameserver_profile = "default-mijnhost"
}
