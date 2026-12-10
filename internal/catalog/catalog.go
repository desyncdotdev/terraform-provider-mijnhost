// Package catalog describes the data sources and resources that are built
// from the API description. tools/providergen writes them to
// internal/provider/catalog.gen.json from spec/mijnhost.json; internal/provider
// serves every entry with one generic implementation per kind.
package catalog

import "encoding/json"

// Catalog is everything the provider serves without hand-written code.
type Catalog struct {
	DataSources []DataSource `json:"data_sources"`
	Resources   []Resource   `json:"resources"`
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
	// Required says that a request needs the field.
	Required bool `json:"required,omitempty"`
	// Const is the only value the API takes for the field. It is not an
	// attribute: it is sent whenever the object it is in is sent.
	Const any `json:"const,omitempty"`
	Node
}

// Kinds of a Resource.
const (
	// Settings are read and written at one path, such as the PHP settings
	// of a hosting package. They are there already: creating the resource
	// starts managing them.
	Settings = "settings"
	// Item is one thing in a collection with a path of its own, such as
	// /domains/contacts/{id}. It is created with a POST on the collection.
	Item = "item"
	// Entry is one thing in a collection without a path of its own, such
	// as a DNS record. The request says which entry is meant.
	Entry = "entry"
)

// Resource manages one thing through the operations of the API.
type Resource struct {
	// Name is the type name without the provider prefix.
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Kind        string `json:"kind"`
	// Params are the parameters that say where the thing is. They cannot
	// change.
	Params     []Input     `json:"params,omitempty"`
	Attributes []Attribute `json:"attributes"`
	// ID says which item of a collection this is. Only an Item has one.
	ID     *ID        `json:"id,omitempty"`
	Create *Operation `json:"create,omitempty"`
	Read   *Operation `json:"read"`
	Update *Operation `json:"update,omitempty"`
	Delete *Operation `json:"delete,omitempty"`
}

// ID is the parameter in the path of an item that names the item.
type ID struct {
	// Name is the attribute name; Param is the name in the path.
	Name  string `json:"name"`
	Param string `json:"param"`
	Type  string `json:"type"`
	// Answer is where the answer of the create holds the value, such as
	// data, id. It is empty when the request names the item: the attribute
	// Name then holds the value.
	Answer []string `json:"answer,omitempty"`
	// Key is the field of an item in a list that holds the value.
	Key string `json:"key,omitempty"`
}

// Operation is a request to the API.
type Operation struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Path   string `json:"path"`
	// Wrap is the field of the request that holds the fields, as record in
	// {"record": {...}}.
	Wrap string `json:"wrap,omitempty"`
	// Params are the parameters that are also sent as a field of the request.
	Params []string `json:"params,omitempty"`
	// Query says that the fields of a delete go into the address instead
	// of the request.
	Query bool `json:"query,omitempty"`
	// Answer is where the answer holds the thing, such as data, app.
	Answer []string `json:"answer,omitempty"`
	// List is where the answer of a read holds the list to find the thing
	// in, when the thing has no path of its own.
	List []string `json:"list,omitempty"`
}

// Attribute is an attribute of a resource.
type Attribute struct {
	Field
	// Create and Update say which requests send the attribute. An
	// attribute that neither sends is only read.
	Create bool `json:"create,omitempty"`
	Update bool `json:"update,omitempty"`
	// UpdateOmits are the fields of an object that an update does not
	// take. A change of one of them needs a new thing.
	UpdateOmits []string `json:"update_omits,omitempty"`
	// Read says that the read holds the attribute. Created says that only
	// the answer of the create holds it, as a password that is shown once.
	Read    bool `json:"read,omitempty"`
	Created bool `json:"created,omitempty"`
	// Identity says that the attribute tells which entry of a list this is.
	Identity bool `json:"identity,omitempty"`
	// Previous is the field of an update that takes the value from before
	// the change, as old_value does for value.
	Previous string `json:"previous,omitempty"`
	// Rules are the names of rules in internal/provider/rules.go that say
	// how the attribute may be written, such as dns_name:domain.
	Rules []string `json:"rules,omitempty"`
}

// Immutable reports whether a change of the attribute needs a new thing.
func (a Attribute) Immutable(r *Resource) bool {
	if !a.Create && !a.Update {
		return false
	}
	if r.Kind == Settings {
		return false
	}
	if a.Identity {
		return a.Previous == ""
	}
	return !a.Update || r.Update == nil
}

// Parse reads a catalog as tools/providergen writes it.
func Parse(b []byte) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}
