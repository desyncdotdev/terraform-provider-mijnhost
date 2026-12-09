package mijnhost

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/apiclient"
)

// Record is one value of a DNS record set.
type Record struct {
	Type  string
	Name  string // full name with a trailing dot, such as www.example.nl.
	Value string
	TTL   int
}

// FQDN gives the full name, with a trailing dot, for a record name as people
// write it: "@" or "" for the domain itself, a label such as "www", or a full
// name with or without the trailing dot.
func FQDN(name, domain string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	d := strings.TrimSuffix(strings.ToLower(domain), ".")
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

// zoneCacheTime is how long the records of a domain are reused. A plan reads
// every record set of a domain at about the same moment; with the cache that
// is one request per domain instead of one per record set.
const zoneCacheTime = 30 * time.Second

type zone struct {
	mu      sync.Mutex
	records []Record
	at      time.Time
}

// domainKey is how a domain is sent to the API: lower case, without a
// trailing dot.
func domainKey(domain string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
}

func (c *Client) zone(domain string) *zone {
	z, _ := c.zones.LoadOrStore(domainKey(domain), &zone{})
	return z.(*zone)
}

// Forget drops the saved records of domain, so the next read asks the API.
// Every write calls it; call it before a read that must be current.
func (c *Client) Forget(domain string) {
	z := c.zone(domain)
	z.mu.Lock()
	z.records = nil
	z.mu.Unlock()
}

// Records lists all DNS records of domain.
func (c *Client) Records(ctx context.Context, domain string) ([]Record, error) {
	z := c.zone(domain)
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.records != nil && time.Since(z.at) < zoneCacheTime {
		return append([]Record(nil), z.records...), nil
	}
	records, err := c.fetchRecords(ctx, domain)
	if err != nil {
		return nil, err
	}
	z.records, z.at = records, time.Now()
	return append([]Record(nil), records...), nil
}

func (c *Client) fetchRecords(ctx context.Context, domain string) ([]Record, error) {
	resp, err := c.API.GetDomainsByDomainDnsWithResponse(ctx, domainKey(domain))
	if err != nil {
		return nil, err
	}
	if err := Check(resp.HTTPResponse, resp.Body); err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, errUnreadable(resp.HTTPResponse.Header.Get("Content-Type"))
	}
	out := make([]Record, 0, len(resp.JSON200.Data.Records))
	for _, r := range resp.JSON200.Data.Records {
		out = append(out, Record{Type: r.Type, Name: FQDN(r.Name, domain), Value: r.Value, TTL: r.Ttl})
	}
	return out, nil
}

// RecordSet gives the values of one record set and its TTL. It returns no
// values when the set does not exist.
func (c *Client) RecordSet(ctx context.Context, domain, typ, name string) (values []string, ttl int, err error) {
	all, err := c.Records(ctx, domain)
	if err != nil {
		return nil, 0, err
	}
	fqdn := FQDN(name, domain)
	for _, r := range all {
		if strings.EqualFold(r.Type, typ) && r.Name == fqdn {
			values = append(values, r.Value)
			ttl = r.TTL
		}
	}
	return values, ttl, nil
}

// AddRecord adds one value to a record set and creates the set when needed.
// A ttl of 0 keeps the TTL the set has.
func (c *Client) AddRecord(ctx context.Context, domain, typ, name, value string, ttl int) error {
	var b apiclient.PostDomainsByDomainDnsJSONRequestBody
	b.Record.Type = apiclient.PostDomainsByDomainDnsJSONBodyRecordType(typ)
	b.Record.Name = FQDN(name, domain)
	b.Record.Value = value
	if ttl > 0 {
		b.Record.Ttl = &ttl
	}
	defer c.Forget(domain)
	resp, err := c.API.PostDomainsByDomainDnsWithResponse(ctx, domainKey(domain), b)
	if err != nil {
		return err
	}
	return Check(resp.HTTPResponse, resp.Body)
}

// ReplaceRecord replaces oldValue in a record set by value. It also sets the
// TTL of the set when ttl is more than 0.
func (c *Client) ReplaceRecord(ctx context.Context, domain, typ, name, oldValue, value string, ttl int) error {
	var b apiclient.PatchDomainsByDomainDnsJSONRequestBody
	b.Record.Type = apiclient.PatchDomainsByDomainDnsJSONBodyRecordType(typ)
	b.Record.Name = FQDN(name, domain)
	b.Record.Value = value
	b.Record.OldValue = &oldValue
	if ttl > 0 {
		b.Record.Ttl = &ttl
	}
	defer c.Forget(domain)
	resp, err := c.API.PatchDomainsByDomainDnsWithResponse(ctx, domainKey(domain), b)
	if err != nil {
		return err
	}
	return Check(resp.HTTPResponse, resp.Body)
}

// DeleteRecord removes one value from a record set. Removing the last value
// removes the set. A value that is already gone is not an error.
func (c *Client) DeleteRecord(ctx context.Context, domain, typ, name, value string) error {
	var b apiclient.DeleteDomainsByDomainDnsJSONRequestBody
	b.Record.Type = typ
	b.Record.Name = FQDN(name, domain)
	b.Record.Value = value
	defer c.Forget(domain)
	resp, err := c.API.DeleteDomainsByDomainDnsWithResponse(ctx, domainKey(domain), b)
	if err != nil {
		return err
	}
	if err := Check(resp.HTTPResponse, resp.Body); err != nil && !IsNotFound(err) {
		return err
	}
	return nil
}

func errUnreadable(contentType string) error {
	return errors.New("my.host API: the answer could not be read (content type " + contentType + "); try again later")
}
