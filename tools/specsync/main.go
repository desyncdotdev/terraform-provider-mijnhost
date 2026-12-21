// Command specsync keeps spec/mijnhost.json in step with the my.host API.
//
// It works in two steps:
//
//	specsync fetch   downloads the two upstream specs into spec/upstream/
//	specsync build   merges and cleans them up into spec/mijnhost.json
//	specsync import official|apidog FILE
//	                 saves a spec downloaded by hand as an upstream copy
//
// Running it without a step does both. The build step reads only local files,
// so it can be run as often as needed without sending a request to my.host.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// The spec my.host publishes. It is the main source.
	officialURL = "https://mijn.host/api/v2/openapi.json"

	// The export behind the "Export" button of the documentation site. It
	// covers some endpoints the published spec does not have yet. It is not a
	// documented address, so a failure here only gives a warning.
	apidogURL  = "https://mijn.host/api/doc/api/v1/projects/347518/published-projects/export-data?branchId=311046"
	apidogBody = `{"type":"openapi","id":"347518","version":"3.0","moduleId":301248,"excludeExtension":true,"excludeTagsWithFolder":false,"branchId":311046,"projectId":347518}`

	userAgent = "terraform-provider-mijnhost-specsync (+https://github.com/desyncdotdev/terraform-provider-mijnhost)"
)

var methods = []string{"get", "put", "post", "patch", "delete"}

func main() {
	dir := flag.String("dir", "spec", "folder that holds the spec files")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: specsync [-dir spec] [fetch|build|import official|apidog FILE]")
		flag.PrintDefaults()
	}
	flag.Parse()

	step := flag.Arg(0)
	var err error
	switch step {
	case "fetch":
		err = fetch(*dir)
	case "build":
		err = build(*dir)
	case "import":
		err = importFile(*dir, flag.Arg(1), flag.Arg(2))
	case "":
		if err = fetch(*dir); err == nil {
			err = build(*dir)
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// fetch sends at most two requests: a conditional GET for the published spec
// and one POST for the documentation export.
func fetch(dir string) error {
	up := filepath.Join(dir, "upstream")
	if err := os.MkdirAll(up, 0o755); err != nil {
		return err
	}
	client := &http.Client{Timeout: 2 * time.Minute}

	etagFile := filepath.Join(up, "official.etag")
	req, _ := http.NewRequest(http.MethodGet, officialURL, nil)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	if etag, err := os.ReadFile(etagFile); err == nil {
		if _, err := os.Stat(filepath.Join(up, "official.json")); err == nil {
			req.Header.Set("If-None-Match", strings.TrimSpace(string(etag)))
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("published spec: %w", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return fmt.Errorf("published spec: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusNotModified:
		log.Print("published spec: not changed")
	case http.StatusOK:
		if err := saveSnapshot(filepath.Join(up, "official.json"), body); err != nil {
			return fmt.Errorf("published spec: %w", err)
		}
		if etag := resp.Header.Get("ETag"); etag != "" {
			if err := os.WriteFile(etagFile, []byte(etag+"\n"), 0o644); err != nil {
				return err
			}
		}
		log.Print("published spec: saved")
	default:
		return fmt.Errorf("published spec: %s", describe(resp, body))
	}

	req, _ = http.NewRequest(http.MethodPost, apidogURL, strings.NewReader(apidogBody))
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	req.Header.Set("X-Project-Id", "347518")
	resp, err = client.Do(req)
	if err != nil {
		warn("documentation export: %v; keeping the last copy", err)
		return nil
	}
	body, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		warn("documentation export: %v; keeping the last copy", err)
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		warn("documentation export: %s; keeping the last copy", describe(resp, body))
		return nil
	}
	if err := saveSnapshot(filepath.Join(up, "apidog.json"), body); err != nil {
		warn("documentation export: %v; keeping the last copy", err)
		return nil
	}
	log.Print("documentation export: saved")
	return nil
}

// blockHeaders tell who refused a request and when to come back.
var blockHeaders = []string{"Server", "Via", "Retry-After"}

// describe summarizes an unexpected response for the log.
func describe(resp *http.Response, body []byte) string {
	parts := []string{fmt.Sprintf("HTTP %d", resp.StatusCode)}
	for _, h := range blockHeaders {
		if v := resp.Header.Get(h); v != "" {
			parts = append(parts, fmt.Sprintf("%s: %s", strings.ToLower(h), v))
		}
	}
	text := strings.Join(strings.Fields(string(body)), " ")
	if len(text) > 300 {
		text = text[:300] + "..."
	}
	if text != "" {
		parts = append(parts, fmt.Sprintf("body: %q", text))
	}
	return strings.Join(parts, ", ")
}

func importFile(dir, name, file string) error {
	if (name != "official" && name != "apidog") || file == "" {
		return errors.New("usage: specsync import official|apidog FILE")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "upstream"), 0o755); err != nil {
		return err
	}
	return saveSnapshot(filepath.Join(dir, "upstream", name+".json"), b)
}

// saveSnapshot checks that body is an OpenAPI document and writes it with
// sorted keys, so that a change shows up as a small diff.
func saveSnapshot(path string, body []byte) error {
	doc, err := decode(body)
	if err != nil {
		return err
	}
	if _, ok := doc["paths"].(map[string]any); !ok {
		return errors.New("not an OpenAPI document: no paths")
	}
	return writeJSON(path, redact(doc))
}

// secretRe matches the examples in the spec that have the form of a real key
// or token. GitHub refuses a push that contains them, so they are replaced by
// a placeholder that keeps the prefix.
var secretRe = regexp.MustCompile(`\b(sb_secret_|sb_publishable_|mh_pat_)[A-Za-z0-9_-]{8,}`)

// redact replaces key-like examples in every string of v.
func redact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			t[k] = redact(e)
		}
	case []any:
		for i, e := range t {
			t[i] = redact(e)
		}
	case string:
		return secretRe.ReplaceAllString(t, "${1}EXAMPLE")
	}
	return v
}

func build(dir string) error {
	official, err := readJSON(filepath.Join(dir, "upstream", "official.json"))
	if err != nil {
		return err
	}
	apidog, err := readJSON(filepath.Join(dir, "upstream", "apidog.json"))
	if err != nil {
		log.Printf("warning: no documentation export (%v); using the published spec only", err)
		apidog = map[string]any{"paths": map[string]any{}}
	}

	r := &report{}
	collapse(official, "published spec", r)
	collapse(apidog, "documentation export", r)
	spec := merge(official, apidog, r)
	normalize(spec, r)

	if err := writeJSON(filepath.Join(dir, "mijnhost.json"), spec); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "operations.md"), []byte(operationList(spec, r)), 0o644); err != nil {
		return err
	}
	log.Printf("spec: %d operations (%d only in the documentation export, %d fields added from it)", r.total, len(r.fromExport), r.fieldsFromExport)
	return nil
}

type report struct {
	total            int
	fromExport       []string
	dropped          []string
	fieldsFromExport int
	addedFields      []string
}

// collapse keeps one path of each group of paths that differ only in
// parameter names or a trailing slash, as they describe the same address. The
// shortest path wins, then the first in sort order. It runs on each source
// before merging, so the result does not depend on map order.
func collapse(spec map[string]any, source string, r *report) {
	paths, _ := spec["paths"].(map[string]any)
	byShape := map[string][]string{}
	for _, p := range sortedKeys(paths) {
		byShape[shape(p)] = append(byShape[shape(p)], p)
	}
	for _, sh := range sortedKeys(anyMap(byShape)) {
		group := byShape[sh]
		if len(group) < 2 {
			continue
		}
		sort.Slice(group, func(i, j int) bool {
			return len(group[i]) < len(group[j]) || (len(group[i]) == len(group[j]) && group[i] < group[j])
		})
		keep := paths[group[0]].(map[string]any)
		for _, p := range group[1:] {
			for _, m := range methods {
				op, ok := paths[p].(map[string]any)[m]
				if !ok {
					continue
				}
				if _, exists := keep[m]; exists {
					r.dropped = append(r.dropped, fmt.Sprintf("%s %s in the %s (same as %s)", strings.ToUpper(m), p, source, group[0]))
					continue
				}
				keep[m] = renameParams(op.(map[string]any), p, group[0])
			}
			delete(paths, p)
		}
	}
}

func anyMap[V any](m map[string]V) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// merge starts from the published spec and adds the operations that only the
// documentation export has, with any shared responses they point to.
func merge(official, apidog map[string]any, r *report) map[string]any {
	paths := official["paths"].(map[string]any)
	known := map[string]string{} // path shape -> path as written in the published spec
	for p := range paths {
		known[shape(p)] = p
	}

	exportPaths, _ := apidog["paths"].(map[string]any)
	for _, p := range sortedKeys(exportPaths) {
		item := exportPaths[p].(map[string]any)
		target, ok := known[shape(p)]
		if !ok {
			target = strings.TrimSuffix(p, "/")
			if target == "" {
				target = "/"
			}
			known[shape(p)] = target
			paths[target] = map[string]any{}
		}
		dst := paths[target].(map[string]any)
		for _, m := range methods {
			op, ok := item[m]
			if !ok {
				continue
			}
			if have, exists := dst[m].(map[string]any); exists {
				// Both have it: keep the published one, and add the fields
				// only the export describes.
				exp := renameParams(op.(map[string]any), p, target)
				r.fieldsFromExport += addFields(have["requestBody"], exp["requestBody"], strings.ToUpper(m)+" "+strings.TrimSuffix(target, "/"), r)
				r.fieldsFromExport += addFields(have["responses"], exp["responses"], strings.ToUpper(m)+" "+strings.TrimSuffix(target, "/"), r)
				continue
			}
			dst[m] = renameParams(op.(map[string]any), p, target)
			r.fromExport = append(r.fromExport, strings.ToUpper(m)+" "+target)
		}
	}

	// Copy shared responses the added operations may point to.
	oc := child(official, "components")
	for kind, v := range child(apidog, "components") {
		if kind == "securitySchemes" {
			continue
		}
		dst := child(oc, kind)
		for name, def := range v.(map[string]any) {
			if _, ok := dst[name]; !ok {
				dst[name] = def
			}
		}
	}
	return official
}

// addFields adds to dst the schema properties that only src has, at any depth.
// What dst already has is never changed. It returns how many were added.
func addFields(dst, src any, where string, r *report) int {
	d, ok1 := dst.(map[string]any)
	sm, ok2 := src.(map[string]any)
	if !ok1 || !ok2 {
		return 0
	}
	n := 0
	for _, k := range sortedKeys(sm) {
		sv := sm[k]
		dv, exists := d[k]
		if k == "properties" {
			dp, ok1 := dv.(map[string]any)
			sp, ok2 := sv.(map[string]any)
			if !exists || !ok1 || !ok2 {
				continue
			}
			for _, name := range sortedKeys(sp) {
				if _, has := dp[name]; !has {
					dp[name] = sp[name]
					r.addedFields = append(r.addedFields, where+": "+name)
					n++
				} else {
					n += addFields(dp[name], sp[name], where, r)
				}
			}
			continue
		}
		if exists {
			n += addFields(dv, sv, where, r)
		}
	}
	return n
}

var paramRe = regexp.MustCompile(`\{[^}]+\}`)

// shape gives the path with its parameter names and trailing slash removed,
// so /domains/contacts/{id} and /domains/contacts/{profile}/ match.
func shape(p string) string {
	return paramRe.ReplaceAllString(strings.TrimSuffix(p, "/"), "{}")
}

// renameParams gives the path parameters of op the names used in target.
func renameParams(op map[string]any, from, to string) map[string]any {
	a, b := paramRe.FindAllString(from, -1), paramRe.FindAllString(to, -1)
	if len(a) != len(b) {
		return op
	}
	names := map[string]string{}
	for i := range a {
		names[strings.Trim(a[i], "{}")] = strings.Trim(b[i], "{}")
	}
	params, _ := op["parameters"].([]any)
	for _, p := range params {
		pm, ok := p.(map[string]any)
		if !ok || pm["in"] != "path" {
			continue
		}
		if n, ok := names[pm["name"].(string)]; ok {
			pm["name"] = n
		}
	}
	return op
}

// normalize fixes what stops code generators from reading the spec well.
func normalize(spec map[string]any, r *report) {
	paths := spec["paths"].(map[string]any)

	// Trailing slashes.
	for _, p := range sortedKeys(paths) {
		if t := strings.TrimSuffix(p, "/"); t != p && t != "" {
			paths[t] = paths[p]
			delete(paths, p)
		}
	}

	used := map[string]bool{}
	for _, p := range sortedKeys(paths) {
		item := paths[p].(map[string]any)
		for _, m := range methods {
			op, ok := item[m].(map[string]any)
			if !ok {
				continue
			}
			r.total++

			// Accept, Content-Type and User-Agent are set by the client, not
			// by whoever calls it.
			if params, ok := op["parameters"].([]any); ok {
				kept := params[:0]
				for _, prm := range params {
					pm, _ := prm.(map[string]any)
					if pm != nil && pm["in"] == "header" {
						switch strings.ToLower(fmt.Sprint(pm["name"])) {
						case "accept", "content-type", "user-agent":
							continue
						}
					}
					kept = append(kept, prm)
				}
				if len(kept) == 0 {
					delete(op, "parameters")
				} else {
					op["parameters"] = kept
				}
			}

			// The name always comes from the method and path, also when the
			// spec has one, so the generated client keeps its function names
			// when mijn.host adds or changes operation names.
			id := operationID(m, p)
			for n := 2; used[id]; n++ {
				id = fmt.Sprintf("%s%d", operationID(m, p), n)
			}
			op["operationId"] = id
			used[id] = true

			// Per-operation security is the same as the global one; drop it so
			// only the bearer token remains.
			delete(op, "security")
		}
	}

	// Only the personal access token is current; the API-Key headers are
	// deprecated and listed twice with different case.
	schemes := child(child(spec, "components"), "securitySchemes")
	for name := range schemes {
		if name != "bearerAuth" {
			delete(schemes, name)
		}
	}
	spec["security"] = []any{map[string]any{"bearerAuth": []any{}}}
}

// operationID builds a name such as getDomainsByDomainDns from the method and
// the path. It depends only on the path, so it does not change when the
// summary of an endpoint is reworded.
func operationID(method, path string) string {
	var b strings.Builder
	b.WriteString(method)
	for _, seg := range strings.Split(strings.Trim(path, "/"), "/") {
		if seg == "" {
			continue
		}
		if strings.HasPrefix(seg, "{") {
			b.WriteString("By")
			seg = strings.Trim(seg, "{}")
		}
		b.WriteString(pascal(seg))
	}
	return b.String()
}

func pascal(s string) string {
	var b strings.Builder
	up := true
	for _, c := range s {
		if c == '-' || c == '_' || c == '.' || c == ' ' {
			up = true
			continue
		}
		if up {
			b.WriteString(strings.ToUpper(string(c)))
			up = false
		} else {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// operationList is a short, sorted overview that makes the changes in a pull
// request easy to read.
func operationList(spec map[string]any, r *report) string {
	var b strings.Builder
	b.WriteString("# Operations\n\nGenerated by `tools/specsync` from the published spec and the documentation export. Do not edit.\n\n")
	b.WriteString("| Method | Path | Operation | Summary |\n|---|---|---|---|\n")
	paths := spec["paths"].(map[string]any)
	export := map[string]bool{}
	for _, e := range r.fromExport {
		export[e] = true
	}
	for _, p := range sortedKeys(paths) {
		for _, m := range methods {
			op, ok := paths[p].(map[string]any)[m].(map[string]any)
			if !ok {
				continue
			}
			summary := strings.ReplaceAll(fmt.Sprint(op["summary"]), "|", "\\|")
			if export[strings.ToUpper(m)+" "+p] {
				summary += " (documentation export only)"
			}
			fmt.Fprintf(&b, "| %s | `%s` | `%s` | %s |\n", strings.ToUpper(m), p, op["operationId"], summary)
		}
	}
	if len(r.addedFields) > 0 {
		b.WriteString("\n## Fields only in the documentation export\n\n")
		for _, f := range r.addedFields {
			fmt.Fprintf(&b, "- `%s`\n", f)
		}
	}
	if len(r.dropped) > 0 {
		b.WriteString("\n## Left out\n\nThese duplicate an address that is already in the list:\n\n")
		for _, d := range r.dropped {
			fmt.Fprintf(&b, "- `%s`\n", d)
		}
	}
	return b.String()
}

func child(m map[string]any, key string) map[string]any {
	c, ok := m[key].(map[string]any)
	if !ok {
		c = map[string]any{}
		m[key] = c
	}
	return c
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func decode(b []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var doc map[string]any
	if err := d.Decode(&doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func readJSON(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return decode(b)
}

func writeJSON(path string, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

// warn logs a warning that GitHub Actions also shows on the run.
func warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		fmt.Printf("::warning::%s\n", msg)
	}
	log.Print("warning: " + msg)
}
