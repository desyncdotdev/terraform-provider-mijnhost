package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeAPI behaves like the DNS part of the my.host API, closely enough for
// the provider tests. It follows the descriptions in spec/mijnhost.json.
type fakeAPI struct {
	mu       sync.Mutex
	domains  map[string][]fakeRecord // domain -> records
	settings map[string]*fakeDomain  // domain -> registrar settings
	calls    []string
	puts     []map[string]any // bodies of PUT /domains/{domain}

	// failPost makes the POST with this number (1 is the first) answer 500.
	failPost int
	posts    int
	// html makes every GET answer 200 with an HTML page, as a maintenance
	// page would.
	html bool
}

type fakeRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
	TTL   int    `json:"ttl"`
}

// fakeDomain is what GET /domains/{domain} returns and PUT changes.
type fakeDomain struct {
	Nameservers []string
	Locked      bool
	DNSSEC      bool
	Keys        []map[string]any // alg and flags as numbers, as the real API sends them (the spec says strings)
	DS          []map[string]any
}

const testToken = "mh_pat_test"

func newFakeAPI(t *testing.T, domains ...string) (*fakeAPI, string) {
	t.Helper()
	f := &fakeAPI{domains: map[string][]fakeRecord{}, settings: map[string]*fakeDomain{}}
	for _, d := range domains {
		f.domains[d] = nil
		f.settings[d] = &fakeDomain{Nameservers: []string{"ns1.mijn.host", "ns2.mijn.host"}, Locked: true}
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)

	if f.html && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Maintenance</html>"))
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+testToken {
		reply(w, http.StatusUnauthorized, nil)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 2 || parts[0] != "domains" {
		reply(w, http.StatusNotFound, nil)
		return
	}
	domain := parts[1]
	records, ok := f.domains[domain]
	if !ok {
		// The API answers 400 for a domain that is not in the account.
		reply(w, http.StatusBadRequest, nil)
		return
	}

	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
		d := f.settings[domain]
		enabled := 0
		if d.DNSSEC {
			enabled = 1
		}
		reply(w, http.StatusOK, map[string]any{
			"domain": domain, "status": "Active", "renewal_date": "2027-01-01",
			"nameservers": d.Nameservers, "managed_dns": true,
			"dnssec_enabled": enabled, "dnssec_keys": nonNilMaps(d.Keys), "dnssec_ds": nonNilMaps(d.DS),
			"is_locked": d.Locked, "tags": []string{"test"},
		})
	case len(parts) == 2 && r.Method == http.MethodPut:
		f.putDomain(w, r, domain)
	case len(parts) == 3 && parts[2] == "dns":
		f.dns(w, r, domain, records)
	default:
		reply(w, http.StatusNotFound, nil)
	}
}

func (f *fakeAPI) dns(w http.ResponseWriter, r *http.Request, domain string, records []fakeRecord) {
	if r.Method == http.MethodGet {
		reply(w, http.StatusOK, map[string]any{"domain": domain, "records": nonNilRecords(records)})
		return
	}
	var body struct {
		Record struct {
			fakeRecord
			TTL      *int    `json:"ttl"`
			OldValue *string `json:"old_value"`
		} `json:"record"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		reply(w, http.StatusBadRequest, nil)
		return
	}
	in := body.Record
	if !strings.HasSuffix(in.Name, ".") {
		reply(w, http.StatusBadRequest, nil)
		return
	}
	same := func(rec fakeRecord) bool { return rec.Type == in.Type && rec.Name == in.Name }
	setTTL := func(ttl int) {
		for i := range records {
			if same(records[i]) {
				records[i].TTL = ttl
			}
		}
	}
	setSize, setTTLNow := 0, 3600
	for _, rec := range records {
		if same(rec) {
			setSize++
			setTTLNow = rec.TTL
		}
	}

	switch r.Method {
	case http.MethodPost:
		f.posts++
		if f.posts == f.failPost {
			reply(w, http.StatusInternalServerError, nil)
			return
		}
		for _, rec := range records {
			if same(rec) && rec.Value == in.Value {
				reply(w, http.StatusOK, nil) // "DNS record already exists"
				return
			}
		}
		if in.Type == "CNAME" && setSize > 0 {
			reply(w, http.StatusBadRequest, nil)
			return
		}
		ttl := setTTLNow
		if in.TTL != nil {
			ttl = *in.TTL
		}
		records = append(records, fakeRecord{Type: in.Type, Name: in.Name, Value: in.Value, TTL: ttl})
		setTTL(ttl)
	case http.MethodPatch:
		ttl := setTTLNow
		if in.TTL != nil {
			ttl = *in.TTL
		}
		replaced := false
		for i := range records {
			if same(records[i]) && (in.OldValue == nil || records[i].Value == *in.OldValue) {
				records[i].Value = in.Value
				replaced = true
				break
			}
		}
		if !replaced {
			records = append(records, fakeRecord{Type: in.Type, Name: in.Name, Value: in.Value, TTL: ttl})
		}
		setTTL(ttl)
	case http.MethodDelete:
		kept := records[:0]
		found := false
		for _, rec := range records {
			if same(rec) && rec.Value == in.Value {
				found = true
				continue
			}
			kept = append(kept, rec)
		}
		if !found {
			reply(w, http.StatusNotFound, nil)
			return
		}
		records = kept
	default:
		reply(w, http.StatusMethodNotAllowed, nil)
		return
	}
	f.domains[domain] = records
	reply(w, http.StatusOK, nil)
}

// putDomain follows the description of PUT /domains/{domain}: fields left
// out are not changed, nameserver and nameservers cannot be sent together, the
// mijn.host nameservers are refused in nameservers, and dnssec enabled false
// removes all keys.
func (f *fakeAPI) putDomain(w http.ResponseWriter, r *http.Request, domain string) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		reply(w, http.StatusBadRequest, nil)
		return
	}
	f.puts = append(f.puts, body)
	d := f.settings[domain]
	profile, hasProfile := body["nameserver"].(string)
	list, hasList := body["nameservers"].([]any)
	if hasProfile && hasList {
		reply(w, http.StatusBadRequest, nil)
		return
	}
	if hasProfile {
		if profile != "default-mijnhost" {
			reply(w, http.StatusBadRequest, nil)
			return
		}
		d.Nameservers = []string{"ns1.mijn.host", "ns2.mijn.host"}
	}
	if hasList {
		var ns []string
		for _, n := range list {
			s := n.(string)
			if strings.HasSuffix(strings.TrimSuffix(s, "."), ".mijn.host") {
				reply(w, http.StatusBadRequest, nil)
				return
			}
			// The registry keeps names in lower case, without the dot.
			ns = append(ns, strings.TrimSuffix(strings.ToLower(s), "."))
		}
		d.Nameservers = ns
	}
	if v, ok := body["is_locked"].(bool); ok {
		d.Locked = v
	}
	if sec, ok := body["dnssec"].(map[string]any); ok {
		if sec["enabled"] == false {
			d.DNSSEC, d.Keys = false, nil
		} else {
			if sec["pubKey"] == nil || sec["flags"] == nil || sec["alg"] == nil || sec["protocol"] == nil {
				reply(w, http.StatusBadRequest, nil)
				return
			}
			d.DNSSEC = true
			d.Keys = []map[string]any{{
				"pubKey": sec["pubKey"],
				"flags":  sec["flags"],
				"alg":    sec["alg"],
			}}
		}
	}
	reply(w, http.StatusOK, nil)
}

func nonNilMaps(m []map[string]any) []map[string]any {
	if m == nil {
		return []map[string]any{}
	}
	return m
}

func (f *fakeAPI) set(domain string, recs ...fakeRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.domains[domain] = append(f.domains[domain], recs...)
}

func (f *fakeAPI) records(domain string) []fakeRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRecord(nil), f.domains[domain]...)
}

func nonNilRecords(r []fakeRecord) []fakeRecord {
	if r == nil {
		return []fakeRecord{}
	}
	return r
}

func reply(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", "test-request")
	w.WriteHeader(status)
	out := map[string]any{"status": status, "status_description": http.StatusText(status)}
	if data != nil {
		out["data"] = data
	}
	_ = json.NewEncoder(w).Encode(out)
}
