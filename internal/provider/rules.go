package provider

import (
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
)

// Rules say how an attribute of a generated resource may be written, where
// the API description cannot. tools/providergen/config.json gives them to
// attributes by name; this file is the whole list.
//
//	dns_name:<param>  The name of a DNS record in the domain of parameter
//	                  <param>. "@" is the domain itself, "www" is www in the
//	                  domain, and a full name may end in a dot or not. The
//	                  API gets the full name with a dot.
//	dns_value:<attr>  The value of a DNS record whose type is in attribute
//	                  <attr>. A hostname in it must end in a dot.
//	hostname          A hostname. Capitals and a dot at the end make no
//	                  difference.
//	ignore_case       Capitals make no difference.
//	set               A list in which the order makes no difference.
var ruleNames = map[string]bool{"dns_name": true, "dns_value": true, "hostname": true, "ignore_case": true, "set": true}

// rule is one rule of an attribute, such as dns_name with argument domain.
type rule struct {
	name, arg string
}

func parseRules(list []string) []rule {
	out := make([]rule, 0, len(list))
	for _, s := range list {
		name, arg, _ := strings.Cut(s, ":")
		out = append(out, rule{name, arg})
	}
	return out
}

// canonical gives the one spelling of text that every spelling the rules
// allow comes down to. values are the other attributes of the resource.
func canonical(rules []rule, text string, values map[string]attr.Value) string {
	for _, r := range rules {
		switch r.name {
		case "dns_name":
			domain, _ := inputString(values[r.arg])
			text = fqdn(text, domain)
		case "hostname":
			text = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(text)), ".")
		case "ignore_case":
			text = strings.ToLower(text)
		}
	}
	return text
}

// sent gives text as it goes to the API: the canonical spelling for a rule
// that says what the API takes, and text itself otherwise.
func sent(rules []rule, text string, values map[string]attr.Value) string {
	for _, r := range rules {
		if r.name == "dns_name" {
			return canonical([]rule{r}, text, values)
		}
	}
	return text
}

// explain says in the docs of an attribute what its rules allow.
func explain(rules []rule) string {
	var out []string
	for _, r := range rules {
		switch r.name {
		case "dns_name":
			out = append(out, "`@` is the domain itself; a label such as `www` and the full name both work.")
		case "dns_value":
			out = append(out, "A hostname in the value of a `CNAME`, `ALIAS`, `NS`, `MX` or `SRV` record ends in a dot.")
		case "hostname":
			out = append(out, "Capitals and a dot at the end make no difference.")
		case "ignore_case":
			out = append(out, "Capitals make no difference.")
		case "set":
			out = append(out, "The order makes no difference.")
		}
	}
	return strings.Join(out, " ")
}

func isSet(rules []rule) bool {
	for _, r := range rules {
		if r.name == "set" {
			return true
		}
	}
	return false
}

// invalid says what is wrong with text, or nothing.
func invalid(rules []rule, text string, values map[string]attr.Value) string {
	for _, r := range rules {
		if r.name != "dns_value" {
			continue
		}
		typ, _ := inputString(values[r.arg])
		if host, ok := hostnameIn(typ, text); ok && !strings.HasSuffix(host, ".") {
			return fmt.Sprintf("In %q, add a dot at the end of %q, such as %q. Without it, the name would be read as part of the domain.", text, host, host+".")
		}
	}
	return ""
}

// fqdn gives the full name, with a trailing dot, for a record name as
// people write it: "@" or "" for the domain itself, a label such as "www",
// or a full name with or without the trailing dot.
func fqdn(name, domain string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	switch {
	case n == "@" || n == "":
		return d + "."
	case strings.HasSuffix(n, "."):
		return n
	case n == d || strings.HasSuffix(n, "."+d):
		return n + "."
	default:
		return n + "." + d + "."
	}
}

// hostnameIn gives the hostname in the value of a DNS record of a type that
// points to one.
func hostnameIn(typ, value string) (string, bool) {
	f := strings.Fields(value)
	switch typ = strings.ToUpper(typ); {
	case (typ == "CNAME" || typ == "ALIAS" || typ == "NS") && len(f) == 1:
		return f[0], true
	case typ == "MX" && len(f) == 2:
		return f[1], true
	case typ == "SRV" && len(f) == 4:
		return f[3], true
	}
	return "", false
}
