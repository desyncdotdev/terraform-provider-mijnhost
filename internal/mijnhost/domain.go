package mijnhost

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/apiclient"
)

// Domain is what the provider reads of a domain.
type Domain struct {
	Name          string
	Status        string
	RenewalDate   string
	Nameservers   []string
	ManagedDNS    bool
	IsLocked      bool
	Tags          []string
	DNSSECEnabled bool
	DNSKeys       []DNSKey
	DSRecords     []DSRecord
}

// DNSKey is a DNSSEC public key as the registry has it.
type DNSKey struct {
	Flags     int
	Algorithm int
	PublicKey string
}

// DSRecord is a DNSSEC DS record. Only registries that work with DS records,
// such as those of .se and .nu, return them.
type DSRecord struct {
	KeyTag     int
	Algorithm  int
	DigestType int
	Digest     string
}

// GetDomain reads a domain in the account.
//
// The answer is read here instead of by the generated client: the spec says
// the DNSSEC key fields alg and flags are strings, but the API sends numbers,
// and the generated client then cannot read the answer at all. Both are
// accepted, so this keeps working when either side changes.
func (c *Client) GetDomain(ctx context.Context, domain string) (*Domain, error) {
	resp, err := c.API.GetDomainsByDomain(ctx, domainKey(domain))
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if err := Check(resp, body); err != nil {
		return nil, err
	}
	var r struct {
		Data *struct {
			Domain        string   `json:"domain"`
			Status        string   `json:"status"`
			RenewalDate   string   `json:"renewal_date"`
			Nameservers   []string `json:"nameservers"`
			ManagedDNS    bool     `json:"managed_dns"`
			IsLocked      bool     `json:"is_locked"`
			Tags          []string `json:"tags"`
			DNSSECEnabled flexInt  `json:"dnssec_enabled"`
			DNSKeys       []struct {
				Flags     flexInt `json:"flags"`
				Algorithm flexInt `json:"alg"`
				PublicKey string  `json:"pubKey"`
			} `json:"dnssec_keys"`
			DS []struct {
				KeyTag     flexInt `json:"keytag"`
				Algorithm  flexInt `json:"alg"`
				DigestType flexInt `json:"digest_type"`
				Digest     string  `json:"digest"`
			} `json:"dnssec_ds"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.Data == nil {
		return nil, errUnreadable(resp.Header.Get("Content-Type"))
	}
	d := r.Data
	out := &Domain{
		Name:          d.Domain,
		Status:        d.Status,
		RenewalDate:   d.RenewalDate,
		Nameservers:   d.Nameservers,
		ManagedDNS:    d.ManagedDNS,
		IsLocked:      d.IsLocked,
		Tags:          d.Tags,
		DNSSECEnabled: d.DNSSECEnabled != 0,
	}
	for _, k := range d.DNSKeys {
		out.DNSKeys = append(out.DNSKeys, DNSKey{Flags: int(k.Flags), Algorithm: int(k.Algorithm), PublicKey: k.PublicKey})
	}
	for _, ds := range d.DS {
		out.DSRecords = append(out.DSRecords, DSRecord{KeyTag: int(ds.KeyTag), Algorithm: int(ds.Algorithm), DigestType: int(ds.DigestType), Digest: ds.Digest})
	}
	return out, nil
}

// flexInt reads a whole number sent as a JSON number, as a string such as
// "257", or as true or false.
type flexInt int

func (n *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(strings.Trim(strings.TrimSpace(string(b)), `"`))
	switch s {
	case "", "null", "false":
		*n = 0
		return nil
	case "true":
		*n = 1
		return nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("not a whole number: %s", b)
	}
	*n = flexInt(v)
	return nil
}

// DomainUpdate holds the settings to change. A nil field is left as it is.
type DomainUpdate struct {
	// Nameservers delegates the domain to these hostnames.
	Nameservers []string
	// NameserverProfile sets a saved nameserver profile, such as
	// default-mijnhost. It cannot be used together with Nameservers.
	NameserverProfile *string
	IsLocked          *bool
	// DNSSEC sets one key, or with Disable removes all keys.
	DNSSEC *DNSKey
	// DisableDNSSEC removes all DNSSEC keys at the registry.
	DisableDNSSEC bool
}

// UpdateDomain changes the settings in u.
func (c *Client) UpdateDomain(ctx context.Context, domain string, u DomainUpdate) error {
	var b apiclient.PutDomainsByDomainJSONRequestBody
	if u.Nameservers != nil {
		ns := append([]string(nil), u.Nameservers...)
		b.Nameservers = &ns
	}
	b.Nameserver = u.NameserverProfile
	b.IsLocked = u.IsLocked
	switch {
	case u.DisableDNSSEC:
		off := false
		b.Dnssec = &struct {
			Alg      *apiclient.PutDomainsByDomainJSONBodyDnssecAlg      `json:"alg,omitempty"`
			Enabled  *bool                                               `json:"enabled,omitempty"`
			Flags    *apiclient.PutDomainsByDomainJSONBodyDnssecFlags    `json:"flags,omitempty"`
			Protocol *apiclient.PutDomainsByDomainJSONBodyDnssecProtocol `json:"protocol,omitempty"`
			PubKey   *string                                             `json:"pubKey,omitempty"`
		}{Enabled: &off}
	case u.DNSSEC != nil:
		on := true
		alg := apiclient.PutDomainsByDomainJSONBodyDnssecAlg(u.DNSSEC.Algorithm)
		flags := apiclient.PutDomainsByDomainJSONBodyDnssecFlags(u.DNSSEC.Flags)
		protocol := apiclient.PutDomainsByDomainJSONBodyDnssecProtocol(3) // the only protocol DNSSEC has
		key := u.DNSSEC.PublicKey
		b.Dnssec = &struct {
			Alg      *apiclient.PutDomainsByDomainJSONBodyDnssecAlg      `json:"alg,omitempty"`
			Enabled  *bool                                               `json:"enabled,omitempty"`
			Flags    *apiclient.PutDomainsByDomainJSONBodyDnssecFlags    `json:"flags,omitempty"`
			Protocol *apiclient.PutDomainsByDomainJSONBodyDnssecProtocol `json:"protocol,omitempty"`
			PubKey   *string                                             `json:"pubKey,omitempty"`
		}{Alg: &alg, Enabled: &on, Flags: &flags, Protocol: &protocol, PubKey: &key}
	}
	resp, err := c.API.PutDomainsByDomainWithResponse(ctx, domainKey(domain), b)
	if err != nil {
		return err
	}
	return Check(resp.HTTPResponse, resp.Body)
}

// SameNameservers reports whether a and b name the same nameservers, whatever
// the order, case or trailing dot. Nameservers are always full names, so the
// trailing dot does not change their meaning.
func SameNameservers(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, n := range a {
		seen[nsKey(n)]++
	}
	for _, n := range b {
		k := nsKey(n)
		if seen[k] == 0 {
			return false
		}
		seen[k]--
	}
	return true
}

func nsKey(n string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(n)), ".")
}

// SamePublicKey reports whether two DNSSEC public keys are the same, leaving
// out spaces and line breaks, which some sources put in long keys.
func SamePublicKey(a, b string) bool {
	return strings.Join(strings.Fields(a), "") == strings.Join(strings.Fields(b), "")
}
