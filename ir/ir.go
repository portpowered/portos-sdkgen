// Package ir defines the Port OS SDK intermediate representation: one normalized,
// language-neutral description of the public REST API and the capability interfaces.
//
// The IR is built from the published contract (`@portpowered/reference-data`:
// generated/openapi/openapi.json and generated/capabilities/capabilities.json) and is
// serialized as portos.ir.json. Every emitter reads only this document; no emitter
// reads OpenAPI directly.
//
// Rules every builder output obeys (emitters may rely on them):
//   - Every $ref is resolved; every named type appears once in Document.Types, sorted by Name.
//   - Every anonymous object, enum or union schema that needs a name gets a deterministic,
//     unique PascalCase name derived from its location (see BuildNaming in internal/build).
//   - TypeRef.Ref always names a type present in Document.Types.
//   - Operations are sorted by (Group, OperationID); Capabilities by (Name, Version).
//   - Wire names (JSON property names, parameter names, enum values) are kept verbatim;
//     emitters choose the idiomatic identifier for their language.
package ir

// Version is the IR schema version. Bump it on any breaking change to these types.
const Version = 1

// Document is the root of portos.ir.json.
type Document struct {
	IRVersion    int          `json:"irVersion"`
	Contract     Contract     `json:"contract"`
	Servers      []Server     `json:"servers"`
	Auth         Auth         `json:"auth"`
	Types        []Type       `json:"types"`
	Operations   []Operation  `json:"operations"`
	Capabilities []Capability `json:"capabilities"`
	// ErrorCodes lists the API error codes and families from the Error schema, if enumerated.
	ErrorCodes    []EnumValue `json:"errorCodes,omitempty"`
	ErrorFamilies []EnumValue `json:"errorFamilies,omitempty"`
}

// Contract identifies the contract the IR was built from. Emitters write these values
// into the generated code (CONTRACT_VERSION, SPEC_HASH) and the User-Agent.
type Contract struct {
	Package    string `json:"package"`    // "@portpowered/reference-data"
	Version    string `json:"version"`    // e.g. "0.5.27"
	APIVersion string `json:"apiVersion"` // OpenAPI info.version
	SpecHash   string `json:"specHash"`   // "sha256:<hex>" of openapi.json + capabilities.json bytes
}

type Server struct {
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
}

// Auth carries the OAuth facts from the spec's securitySchemes.
type Auth struct {
	AuthorizationURL string            `json:"authorizationUrl,omitempty"`
	TokenURL         string            `json:"tokenUrl,omitempty"`
	Scopes           map[string]string `json:"scopes,omitempty"`
}

// TypeKind is the shape of a named type.
type TypeKind string

const (
	KindObject TypeKind = "object" // Fields (+ optional AdditionalProperties)
	KindEnum   TypeKind = "enum"   // Values; emitters must keep it OPEN (unknown values preserved)
	KindUnion  TypeKind = "union"  // Variants (+ optional Discriminator); emitters keep it OPEN
	KindAlias  TypeKind = "alias"  // Target (e.g. a named string, array or map)
)

// Type is a named type.
type Type struct {
	Name        string   `json:"name"`   // unique PascalCase name
	Source      string   `json:"source"` // "#/components/schemas/X", or "capability:power@1.0/messages/turn-off", or a JSON pointer for anonymous schemas
	Kind        TypeKind `json:"kind"`
	Description string   `json:"description,omitempty"`
	Deprecated  bool     `json:"deprecated,omitempty"`

	// KindObject
	Fields []Field `json:"fields,omitempty"`
	// AdditionalProperties is set when the object also allows extra keys of this type.
	AdditionalProperties *TypeRef `json:"additionalProperties,omitempty"`

	// KindEnum
	EnumBase string      `json:"enumBase,omitempty"` // "string" or "integer"
	Values   []EnumValue `json:"values,omitempty"`

	// KindUnion
	Discriminator *Discriminator `json:"discriminator,omitempty"`
	Variants      []TypeRef      `json:"variants,omitempty"`

	// KindAlias
	Target *TypeRef `json:"target,omitempty"`

	Example any `json:"example,omitempty"`
}

// Field is one property of an object type. allOf members are flattened into Fields.
type Field struct {
	Name        string  `json:"name"` // wire name, verbatim (may contain '-', '.', etc.)
	Description string  `json:"description,omitempty"`
	Type        TypeRef `json:"type"`
	Required    bool    `json:"required,omitempty"`
	Nullable    bool    `json:"nullable,omitempty"`
	Deprecated  bool    `json:"deprecated,omitempty"`
	ReadOnly    bool    `json:"readOnly,omitempty"`
	WriteOnly   bool    `json:"writeOnly,omitempty"`
	Default     any     `json:"default,omitempty"`
}

type EnumValue struct {
	Value       any    `json:"value"` // string or integer, verbatim
	Description string `json:"description,omitempty"`
	Deprecated  bool   `json:"deprecated,omitempty"`
}

type Discriminator struct {
	Property string            `json:"property"` // wire name of the tag property
	Mapping  map[string]string `json:"mapping"`  // tag value -> variant type Name
}

// RefKind is the shape of a type reference.
type RefKind string

const (
	RefPrimitive RefKind = "primitive"
	RefNamed     RefKind = "ref"
	RefArray     RefKind = "array"
	RefMap       RefKind = "map"
)

// TypeRef is a use of a type.
type TypeRef struct {
	Kind RefKind `json:"kind"`
	// RefPrimitive: "string" | "integer" | "number" | "boolean" | "any" | "binary"
	Primitive string `json:"primitive,omitempty"`
	// Format is the OpenAPI format, verbatim: "date-time", "int64", "int32", "uri", "uuid", "byte", ...
	Format string `json:"format,omitempty"`
	// RefNamed
	Ref string `json:"ref,omitempty"`
	// RefArray
	Items *TypeRef `json:"items,omitempty"`
	// RefMap (string keys)
	Values *TypeRef `json:"values,omitempty"`
	// Nullable marks a reference that may be JSON null.
	Nullable bool `json:"nullable,omitempty"`
}

// Operation is one public REST operation.
type Operation struct {
	OperationID string `json:"operationId"` // verbatim, e.g. "enumerateEndpoints"
	// Group is the lowerCamel slug of the first tag: "Endpoint Groups" -> "endpointGroups".
	Group        string  `json:"group"`
	Tag          string  `json:"tag"`
	HTTPMethod   string  `json:"httpMethod"` // "GET", "POST", ...
	Path         string  `json:"path"`       // verbatim template, e.g. "/{namespace}/{principalType}/{principalId}/tokens/{tokenId}"
	Summary      string  `json:"summary,omitempty"`
	Description  string  `json:"description,omitempty"`
	Deprecated   bool    `json:"deprecated,omitempty"`
	PathParams   []Param `json:"pathParams,omitempty"`
	QueryParams  []Param `json:"queryParams,omitempty"`
	HeaderParams []Param `json:"headerParams,omitempty"`
	RequestBody  *Body   `json:"requestBody,omitempty"`
	// Responses lists every documented response, sorted by status.
	Responses []Response `json:"responses"`
	// Success is the type of the first 2xx JSON response, nil when it has no body.
	Success *TypeRef `json:"success,omitempty"`
	// Auth is "none" when the operation has an empty security requirement, else "bearer".
	Auth   string   `json:"auth"`
	Scopes []string `json:"scopes,omitempty"`
	// Pagination is set when the operation takes a nextToken query parameter and its success
	// object returns nextToken (top-level, or inside one object field: see
	// Pagination.ResponseContainer) plus exactly one items array (a field named "errors",
	// which carries partial failures, is not counted).
	Pagination *Pagination `json:"pagination,omitempty"`
	// Idempotent is true for GET, HEAD, PUT, DELETE and for operations taking an Idempotency-Key header.
	Idempotent bool `json:"idempotent"`
}

type Param struct {
	Name        string  `json:"name"` // wire name, verbatim
	Description string  `json:"description,omitempty"`
	Type        TypeRef `json:"type"`
	Required    bool    `json:"required,omitempty"`
	Deprecated  bool    `json:"deprecated,omitempty"`
	// Explode is true when an array query parameter repeats the key (OpenAPI default for form style).
	Explode bool `json:"explode,omitempty"`
}

type Body struct {
	ContentType string  `json:"contentType"` // "application/json" or "application/x-www-form-urlencoded"
	Type        TypeRef `json:"type"`
	Required    bool    `json:"required,omitempty"`
}

type Response struct {
	Status      string   `json:"status"` // "200", "4XX", "default"
	Description string   `json:"description,omitempty"`
	ContentType string   `json:"contentType,omitempty"`
	Type        *TypeRef `json:"type,omitempty"`
}

type Pagination struct {
	RequestParam  string `json:"requestParam"`            // "nextToken"
	ResponseField string `json:"responseField"`           // "nextToken"
	// ResponseContainer is the object field of the success type that holds ResponseField
	// (e.g. "paginationContext" -> body.paginationContext.nextToken); empty when ResponseField
	// is a top-level field of the success type. Added in IR v1 (backward-compatible).
	ResponseContainer string `json:"responseContainer,omitempty"`
	ItemsField    string `json:"itemsField"`              // the array field holding the page's items
	PageSizeParam string `json:"pageSizeParam,omitempty"` // "maxResults"
}

// Capability is one capability interface version.
type Capability struct {
	Name        string                `json:"name"`      // "power"
	Version     string                `json:"version"`   // "1.0"
	Namespace   string                `json:"namespace"` // "port1/systems/zero/capability-interfaces/power", verbatim
	Description string                `json:"description,omitempty"`
	Messages    []CapabilityMessage   `json:"messages"`
	Attributes  []CapabilityAttribute `json:"attributes"`
	// Configuration names the configuration type, nil when the interface has none.
	Configuration *TypeRef `json:"configuration,omitempty"`
}

type CapabilityMessage struct {
	Name        string `json:"name"` // "turn-off", verbatim
	Description string `json:"description,omitempty"`
	// Direction is "in" (sent to the endpoint), "out" (emitted by it) or "both".
	Direction string `json:"direction"`
	// Payload is the message body type; always a named type (Ref), possibly an empty object.
	Payload TypeRef `json:"payload"`
}

type CapabilityAttribute struct {
	Name        string  `json:"name"` // verbatim
	Description string  `json:"description,omitempty"`
	Type        TypeRef `json:"type"`
}
