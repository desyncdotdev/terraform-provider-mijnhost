# The id is domain/name/type/value. The value may hold slashes and spaces.
import {
  to = mijnhost_domain_dns_record.www
  id = "example.nl/www/A/192.0.2.10"
}

import {
  to = mijnhost_domain_dns_record.mail["10 mail.example.nl."]
  id = "example.nl/@/MX/10 mail.example.nl."
}
