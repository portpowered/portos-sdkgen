package build

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/portpowered/portos-sdkgen/ir"
)

var update = flag.Bool("update", false, "rewrite testdata/fixture/portos.ir.golden.json")

const fixtureDir = "../../testdata/fixture"

// fixtureWarnings holds the warnings of the last buildFixture call.
var fixtureWarnings []string

func buildFixture(t *testing.T) (*ir.Document, []byte) {
	t.Helper()
	fixtureWarnings = nil
	doc, err := Build(Input{
		OpenAPIPath:      filepath.Join(fixtureDir, "openapi.json"),
		CapabilitiesPath: filepath.Join(fixtureDir, "capabilities.json"),
		ContractPackage:  "@portpowered/reference-data",
		ContractVersion:  "0.0.0-fixture",
		Warn:             func(m string) { fixtureWarnings = append(fixtureWarnings, m) },
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return doc, b
}

func TestGolden(t *testing.T) {
	_, got := buildFixture(t)
	golden := filepath.Join(fixtureDir, "portos.ir.golden.json")
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/build -run TestGolden -update)", err)
	}
	if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), got) {
		t.Fatalf("IR differs from %s; inspect and rerun with -update", golden)
	}
}

func typeMap(d *ir.Document) map[string]*ir.Type {
	m := map[string]*ir.Type{}
	for i := range d.Types {
		m[d.Types[i].Name] = &d.Types[i]
	}
	return m
}

func opMap(d *ir.Document) map[string]*ir.Operation {
	m := map[string]*ir.Operation{}
	for i := range d.Operations {
		m[d.Operations[i].OperationID] = &d.Operations[i]
	}
	return m
}

func field(t *testing.T, ty *ir.Type, name string) *ir.Field {
	t.Helper()
	if ty == nil {
		t.Fatalf("type missing (looking for field %s)", name)
	}
	for i := range ty.Fields {
		if ty.Fields[i].Name == name {
			return &ty.Fields[i]
		}
	}
	t.Fatalf("%s has no field %s", ty.Name, name)
	return nil
}

// TestFixtureRules spells out the rules the golden file encodes, so a regenerated golden
// cannot silently accept a regression.
func TestFixtureRules(t *testing.T) {
	doc, _ := buildFixture(t)
	types, ops := typeMap(doc), opMap(doc)

	// allOf flattening: Named's fields plus the inline member's, required merged.
	ep := types["Endpoint"]
	for _, f := range []string{"context", "id", "labels", "lastSeenAt", "name", "settings", "state"} {
		field(t, ep, f)
	}
	if !field(t, ep, "id").Required || !field(t, ep, "state").Required || field(t, ep, "name").Required {
		t.Error("Endpoint: required flags not merged from allOf members")
	}
	// Single-element allOf wrapper = ref with the wrapper's description.
	if c := field(t, ep, "context"); c.Type.Ref != "Named" || c.Description != "The endpoint context." {
		t.Errorf("Endpoint.context = %+v", c)
	}
	// Inline enum naming and nullable.
	if f := field(t, ep, "state"); f.Type.Ref != "EndpointState" || types["EndpointState"].Kind != ir.KindEnum {
		t.Errorf("Endpoint.state = %+v", f.Type)
	}
	if f := field(t, ep, "lastSeenAt"); !f.Nullable || !f.Type.Nullable || f.Type.Format != "date-time" {
		t.Errorf("Endpoint.lastSeenAt = %+v", f)
	}
	if f := field(t, types["EndpointSettings"], "mode"); f.Type.Ref != "EndpointSettingsMode" || f.Default != "AUTO" {
		t.Errorf("EndpointSettings.mode = %+v", f)
	}
	if f := field(t, ep, "labels"); f.Type.Kind != ir.RefMap || f.Type.Values.Primitive != "string" {
		t.Errorf("Endpoint.labels = %+v", f.Type)
	}
	// Operation-level names.
	if body := ops["upsertEndpoint"].RequestBody; body == nil || body.Type.Ref != "UpsertEndpointRequest" || !body.Required {
		t.Errorf("upsertEndpoint body = %+v", body)
	}
	if f := field(t, types["UpsertEndpointRequest"], "color"); f.Type.Ref != "UpsertEndpointRequestColor" {
		t.Errorf("UpsertEndpointRequest.color = %+v", f.Type)
	}
	if p := ops["enumerateEndpoints"].QueryParams[2]; p.Name != "sort" || p.Type.Ref != "EnumerateEndpointsSort" {
		t.Errorf("enumerateEndpoints sort param = %+v", p)
	}
	if p := ops["enumerateEndpoints"].QueryParams[3]; !p.Explode {
		t.Errorf("array query param expand should explode: %+v", p)
	}
	gt := types["GenerateTokenResponse"]
	if !field(t, gt, "access_token").WriteOnly || !field(t, gt, "expires_in").Required {
		t.Errorf("GenerateTokenResponse = %+v", gt.Fields)
	}
	// Discriminated unions: explicit mapping, and mapping derived from the tag enums.
	if d := types["Plugin"].Discriminator; d == nil || d.Mapping["HTTP"] != "HttpPlugin" || d.Mapping["WEBSOCKET"] != "WebsocketPlugin" {
		t.Errorf("Plugin discriminator = %+v", d)
	}
	if d := types["Credential"].Discriminator; d == nil || d.Mapping["PIN"] != "CredentialPin" || d.Mapping["PASSWORD"] != "CredentialPassword" {
		t.Errorf("Credential discriminator = %+v", d)
	}
	// Pagination: nested paginationContext.nextToken, and top-level nextToken.
	if p := ops["enumerateEndpoints"].Pagination; p == nil || p.ItemsField != "results" || p.ResponseContainer != "paginationContext" || p.PageSizeParam != "maxResults" {
		t.Errorf("enumerateEndpoints pagination = %+v", p)
	}
	if p := ops["enumerateTokens"].Pagination; p == nil || p.ItemsField != "tokens" || p.ResponseContainer != "" || p.PageSizeParam != "" {
		t.Errorf("enumerateTokens pagination = %+v", p)
	}
	// Auth, scopes, idempotency.
	if o := ops["generateToken"]; o.Auth != "none" || o.RequestBody.ContentType != "application/x-www-form-urlencoded" {
		t.Errorf("generateToken = %s %+v", o.Auth, o.RequestBody)
	}
	if o := ops["enumerateEndpoints"]; o.Auth != "bearer" || len(o.Scopes) != 1 || o.Scopes[0] != "endpoint:read" || !o.Idempotent {
		t.Errorf("enumerateEndpoints auth = %s %v %v", o.Auth, o.Scopes, o.Idempotent)
	}
	if !ops["upsertEndpoint"].Idempotent || ops["sendMessage"].Idempotent || !ops["deleteEndpoint"].Idempotent {
		t.Error("idempotency: want upsertEndpoint (Idempotency-Key) and deleteEndpoint, not sendMessage")
	}
	if s := ops["upsertEndpoint"].Success; s == nil || s.Ref != "Endpoint" {
		t.Errorf("upsertEndpoint success = %+v", s)
	}
	if ops["deleteEndpoint"].Success != nil {
		t.Error("deleteEndpoint: 204 has no success type")
	}
	// Exclusions and the schemas only they use.
	for _, id := range []string{"handleThingWebhook", "beginOAuthAuthorization"} {
		if ops[id] != nil {
			t.Errorf("%s should be excluded", id)
		}
	}
	if types["WebhookOnly"] != nil {
		t.Error("WebhookOnly is reachable only from an excluded operation and must be dropped")
	}
	// x-go-type header and primitive components.
	if f := field(t, types["PowerInterfaceTurnOnMessageEnvelope"], "header"); f.Type.Ref != "MessageHeader" {
		t.Errorf("envelope header = %+v", f.Type)
	}
	if a := types["PortosIdentifier"]; a == nil || a.Kind != ir.KindAlias || a.Target.Primitive != "string" {
		t.Errorf("PortosIdentifier = %+v", a)
	}
	// Component keys that are not identifiers, or bundler collision families, get derived names.
	for src, want := range map[string]string{
		"#/components/schemas/configuration":   "CalendarProviderConfiguration",
		"#/components/schemas/configuration-2": "ContactsProviderConfiguration",
		"#/components/schemas/status-info":     "ServiceStatus",
		"#/components/schemas/item":            "Item",
		"#/components/schemas/item-2":          "Item2",
	} {
		found := ""
		for _, ty := range doc.Types {
			if ty.Source == src {
				found = ty.Name
			}
		}
		if found != want {
			t.Errorf("%s named %q, want %q", src, found, want)
		}
	}
	for _, ty := range doc.Types {
		if !identRE.MatchString(ty.Name) {
			t.Errorf("type name %q is not an identifier", ty.Name)
		}
	}
	// Capabilities.
	if len(doc.Capabilities) != 4 || doc.Capabilities[0].Name != "air-quality-sensor" || doc.Capabilities[3].Name != "power" {
		t.Fatalf("capabilities not sorted: %+v", doc.Capabilities)
	}
	aq, cal, contacts, power := doc.Capabilities[0], doc.Capabilities[1], doc.Capabilities[2], doc.Capabilities[3]
	// Configuration reuse: the matching OpenAPI component is used and no duplicate is built;
	// a mismatching one is reported and the type is built from capabilities.json.
	if cal.Configuration == nil || cal.Configuration.Ref != "CalendarProviderConfiguration" {
		t.Errorf("calendar-provider configuration = %+v", cal.Configuration)
	}
	for _, ty := range doc.Types {
		if ty.Source == "capability:calendar-provider@1.0/configuration" {
			t.Errorf("duplicate configuration type %s built from capabilities.json", ty.Name)
		}
	}
	if c := types[contacts.Configuration.Ref]; c == nil || c.Source != "capability:contacts-provider@1.0/configuration" || c.Name == "ContactsProviderConfiguration" {
		t.Errorf("contacts-provider configuration should be built from capabilities.json: %+v", c)
	}
	if len(fixtureWarnings) != 1 || !strings.Contains(fixtureWarnings[0], "contacts-provider@1.0 configuration") {
		t.Errorf("warnings = %q, want one for contacts-provider", fixtureWarnings)
	}
	if aq.Configuration == nil || aq.Configuration.Ref != "AirQualitySensorConfiguration" {
		t.Errorf("air-quality-sensor configuration = %+v", aq.Configuration)
	}
	attr := types["AirQualitySensorAirQualityIndexAttribute"]
	if aq.Attributes[0].Type.Ref != attr.Name {
		t.Errorf("attribute type = %+v", aq.Attributes[0].Type)
	}
	if r, pr := field(t, attr, "range"), field(t, attr, "previousRange"); r.Type.Ref != "AirQualitySensorAirQualityIndexAttributeRange" || pr.Type.Ref != r.Type.Ref {
		t.Errorf("internal $ref should share the range type: %+v vs %+v", r.Type, pr.Type)
	}
	if d := types["AirQualitySensorAirQualityIndexAttributeShape"].Discriminator; d == nil || d.Mapping["Point"] != "AirQualitySensorAirQualityIndexAttributeShapePoint" {
		t.Errorf("external discriminator mapping should be derived from tags: %+v", d)
	}
	want := map[string][2]string{
		"power-changed": {"out", "PowerPowerChangedMessage"},
		"turn-off":      {"in", "PowerTurnOffMessage"},
		"turn-on":       {"in", "PowerInterfaceTurnOnMessage"},
	}
	for _, m := range power.Messages {
		if w := want[m.Name]; m.Direction != w[0] || m.Payload.Ref != w[1] {
			t.Errorf("power %s = %s %s, want %v", m.Name, m.Direction, m.Payload.Ref, w)
		}
	}
	if ty := types["PowerTurnOffMessage"]; ty.Kind != ir.KindObject || len(ty.Fields) != 0 {
		t.Errorf("empty payload should be an empty object: %+v", ty)
	}
	// Errors and contract.
	if len(doc.ErrorCodes) != 2 || len(doc.ErrorFamilies) != 2 {
		t.Errorf("error enums = %v %v", doc.ErrorCodes, doc.ErrorFamilies)
	}
	if doc.Auth.TokenURL != "https://auth.example.test/auth/token" || len(doc.Auth.Scopes) != 2 {
		t.Errorf("auth = %+v", doc.Auth)
	}
}

func TestPascal(t *testing.T) {
	for in, want := range map[string]string{
		"air-quality-sensor": "AirQualitySensor",
		"client_id":          "ClientId",
		"ROBOROCK_PIN":       "RoborockPin",
		"nextToken":          "NextToken",
		"OAuth":              "OAuth",
		"4XX":                "V4xx",
	} {
		if got := pascal(in); got != want {
			t.Errorf("pascal(%q) = %q, want %q", in, got, want)
		}
	}
	if got := lowerCamel("OAuth flows"); got != "oauthFlows" {
		t.Errorf("lowerCamel = %q", got)
	}
	if got := lowerCamel("Endpoint Groups"); got != "endpointGroups" {
		t.Errorf("lowerCamel = %q", got)
	}
}

// TestRealContract builds the published contract when the workspace has it.
func TestRealContract(t *testing.T) {
	gen := "../../../_contract/package/generated"
	in := Input{
		OpenAPIPath:      filepath.Join(gen, "openapi", "openapi.json"),
		CapabilitiesPath: filepath.Join(gen, "capabilities", "capabilities.json"),
		ContractPackage:  "@portpowered/reference-data",
		ContractVersion:  "0.5.27",
	}
	if _, err := os.Stat(in.OpenAPIPath); err != nil {
		t.Skip("contract not present:", err)
	}
	doc, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(doc); err != nil { // no dangling refs, sorted, unique
		t.Fatal(err)
	}
	if len(doc.Operations) != 86 {
		t.Errorf("operations = %d, want 86 (97 in the spec minus 11 excluded)", len(doc.Operations))
	}
	ops := opMap(doc)
	for _, e := range Excluded {
		if ops[e.OperationID] != nil {
			t.Errorf("%s should be excluded", e.OperationID)
		}
	}
	for _, id := range []string{"generateToken", "deviceAuthorize", "registerDynamicOAuthClient", "getOAuthAuthorizationServerMetadata", "sendMessage", "enumerateEndpoints"} {
		if ops[id] == nil {
			t.Errorf("%s missing", id)
		}
	}
	if p := ops["enumerateEndpoints"].Pagination; p == nil || p.ItemsField != "results" {
		t.Errorf("enumerateEndpoints pagination = %+v", p)
	}
	var power *ir.Capability
	for i := range doc.Capabilities {
		if doc.Capabilities[i].Name == "power" && doc.Capabilities[i].Version == "1.0" {
			power = &doc.Capabilities[i]
		}
	}
	if power == nil {
		t.Fatal("power@1.0 missing")
	}
	have := map[string]bool{}
	for _, m := range power.Messages {
		have[m.Name] = true
	}
	if !have["turn-on"] || !have["turn-off"] {
		t.Errorf("power@1.0 messages = %v", have)
	}
	if len(doc.ErrorCodes) == 0 || len(doc.ErrorFamilies) == 0 {
		t.Error("error codes/families not enumerated")
	}
	// Byte-stable: a second build gives identical bytes.
	a, _ := Marshal(doc)
	doc2, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Marshal(doc2)
	if !bytes.Equal(a, b) {
		t.Error("two builds differ")
	}
	t.Logf("types=%d operations=%d capabilities=%d bytes=%d", len(doc.Types), len(doc.Operations), len(doc.Capabilities), len(a))
}

// TestMainContract builds monorepo main's contract (_contract/main) when the workspace has it.
func TestMainContract(t *testing.T) {
	dir := "../../../_contract/main"
	in := Input{
		OpenAPIPath:      filepath.Join(dir, "openapi.json"),
		CapabilitiesPath: filepath.Join(dir, "capabilities.json"),
		ContractPackage:  "@portpowered/reference-data",
		ContractVersion:  "0.5.27+main",
	}
	if _, err := os.Stat(in.OpenAPIPath); err != nil {
		t.Skip("main contract not present:", err)
	}
	doc, err := Build(in) // Build validates: identifier names, no dangling refs
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, ty := range doc.Types {
		names[ty.Name] = true
	}
	for _, n := range []string{"CalendarProviderConfiguration", "ContactsProviderConfiguration", "TextConfiguration"} {
		if !names[n] {
			t.Errorf("type %s missing (bundler 'configuration-N' components)", n)
		}
	}
	t.Logf("types=%d operations=%d capabilities=%d", len(doc.Types), len(doc.Operations), len(doc.Capabilities))
}
