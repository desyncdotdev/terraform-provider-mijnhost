// Package catalog describes the data sources that are built from the API
// description. tools/providergen writes them to
// internal/provider/catalog.gen.json from spec/mijnhost.json; internal/provider
// serves every entry with one generic implementation.
package catalog

import "encoding/json"

// Catalog is everything the provider serves without hand-written code.
type Catalog struct {
	DataSources []DataSource `json:"data_sources"`
}

// DataSource reads one GET operation.
type DataSource struct {
	// Name is the type name without the provider prefix, such as
	// domain_contact for mijnhost_domain_contact.
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	OperationID string `json:"operation_id"`
	// Path is the path of the operation, with its parameters in braces.
	Path   string  `json:"path"`
	Inputs []Input `json:"inputs,omitempty"`
	// Flatten names the field of the answer whose fields become the
	// attributes, such as data. When empty, Attributes are read from the
	// answer itself.
	Flatten    string  `json:"flatten,omitempty"`
	Attributes []Field `json:"attributes"`
}

// Input is a setting of a data source that is sent with the request.
type Input struct {
	// Name is the attribute name; Param is the name the API uses.
	Name  string `json:"name"`
	Param string `json:"param"`
	// In is path or query.
	In          string `json:"in"`
	Type        string `json:"type"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description,omitempty"`
	// Echo is the field of the answer that holds the value the API used for
	// this input. An input that is not set takes that value.
	Echo string `json:"echo,omitempty"`
}

// Types of a Node and of an Input. An Input only has the first four.
const (
	String  = "string"
	Integer = "integer"
	Number  = "number"
	Boolean = "boolean"
	List    = "list"
	Map     = "map"
	Object  = "object"
	// JSON is a value the API description does not describe. It is kept as
	// JSON text, for jsondecode.
	JSON = "json"
	// Body is the whole answer as JSON text, for an operation whose answer
	// the API description does not describe at all.
	Body = "body"
)

// Node is the type of a value in an answer.
type Node struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Sensitive   bool   `json:"sensitive,omitempty"`
	// Elem is the type of the elements of a list or map.
	Elem *Node `json:"elem,omitempty"`
	// Fields are the fields of an object.
	Fields []Field `json:"fields,omitempty"`
}

// Field is a named value: an attribute of a data source or a field of an
// object.
type Field struct {
	// Name is the attribute name; Key is the name in the JSON of the API.
	Name string `json:"name"`
	Key  string `json:"key"`
	Node
}

// Parse reads a catalog as tools/providergen writes it.
func Parse(b []byte) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}
