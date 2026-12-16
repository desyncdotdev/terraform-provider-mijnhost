# With Terraform, use "terraform import" instead of "tofu import".
# domain/name/type/value. The value may hold slashes and spaces.
tofu import mijnhost_domain_dns_record.www "example.nl/www/A/192.0.2.10"
tofu import 'mijnhost_domain_dns_record.mail["10 mail.example.nl."]' "example.nl/@/MX/10 mail.example.nl."
