package diff

import (
	"strings"
	"testing"

	"github.com/portpowered/portos-sdkgen/ir"
)

func str() ir.TypeRef            { return ir.TypeRef{Kind: ir.RefPrimitive, Primitive: "string"} }
func ref(name string) ir.TypeRef { return ir.TypeRef{Kind: ir.RefNamed, Ref: name} }

// base is a tiny IR: one object, one enum, one operation, one capability.
func base() *ir.Document {
	return &ir.Document{
		IRVersion: ir.Version,
		Contract:  ir.Contract{Version: "1.0.0"},
		Types: []ir.Type{
			{Name: "Endpoint", Kind: ir.KindObject, Fields: []ir.Field{
				{Name: "id", Type: str(), Required: true},
				{Name: "state", Type: ref("State")},
			}},
			{Name: "State", Kind: ir.KindEnum, EnumBase: "string", Values: []ir.EnumValue{{Value: "ON"}, {Value: "OFF"}}},
			{Name: "TurnOn", Kind: ir.KindObject},
		},
		Operations: []ir.Operation{{
			OperationID: "listEndpoints", Group: "endpoints", HTTPMethod: "GET", Path: "/endpoints", Auth: "bearer",
			QueryParams: []ir.Param{{Name: "type", Type: str()}},
			Success:     &ir.TypeRef{Kind: ir.RefArray, Items: &ir.TypeRef{Kind: ir.RefNamed, Ref: "Endpoint"}},
		}},
		Capabilities: []ir.Capability{{
			Name: "power", Version: "1.0", Namespace: "ns/power",
			Messages: []ir.CapabilityMessage{{Name: "turn-on", Direction: "in", Payload: ref("TurnOn")}},
		}},
	}
}

func TestCompare(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(d *ir.Document)
		level  Level
		want   string // a line the report must contain
	}{
		{"identical", func(d *ir.Document) {}, None, ""},
		{"contract version only", func(d *ir.Document) { d.Contract.Version = "1.0.1"; d.Types[0].Description = "x" }, None, ""},
		{"operation removed", func(d *ir.Document) { d.Operations = nil }, Breaking, "breaking: operation listEndpoints removed"},
		{"operation added", func(d *ir.Document) {
			d.Operations = append(d.Operations, ir.Operation{OperationID: "zap", Group: "endpoints", HTTPMethod: "POST", Path: "/zap", Auth: "bearer"})
		}, Feature, "feature: operation zap added"},
		{"type removed", func(d *ir.Document) { d.Types = d.Types[:2] }, Breaking, "breaking: type TurnOn removed"},
		{"field removed", func(d *ir.Document) { d.Types[0].Fields = d.Types[0].Fields[:1] }, Breaking, "breaking: field Endpoint.state removed"},
		{"optional field added", func(d *ir.Document) {
			d.Types[0].Fields = append(d.Types[0].Fields, ir.Field{Name: "zone", Type: str()})
		}, Feature, "feature: field Endpoint.zone added"},
		{"field became required", func(d *ir.Document) { d.Types[0].Fields[1].Required = true }, Breaking, "breaking: field Endpoint.state became required"},
		{"field type changed", func(d *ir.Document) {
			d.Types[0].Fields[0].Type = ir.TypeRef{Kind: ir.RefPrimitive, Primitive: "integer"}
		}, Breaking, "breaking: field Endpoint.id type string -> integer"},
		{"enum value removed", func(d *ir.Document) { d.Types[1].Values = d.Types[1].Values[:1] }, Breaking, "breaking: enum State value OFF removed"},
		{"enum value added", func(d *ir.Document) {
			d.Types[1].Values = append(d.Types[1].Values, ir.EnumValue{Value: "STANDBY"})
		}, Feature, "feature: enum State value STANDBY added"},
		{"param became required", func(d *ir.Document) { d.Operations[0].QueryParams[0].Required = true }, Breaking, "breaking: operation listEndpoints query parameter type became required"},
		{"capability message removed", func(d *ir.Document) { d.Capabilities[0].Messages = nil }, Breaking, "breaking: capability power@1.0 message turn-on removed"},
		{"capability message added", func(d *ir.Document) {
			d.Capabilities[0].Messages = append(d.Capabilities[0].Messages, ir.CapabilityMessage{Name: "turn-off", Direction: "in", Payload: ref("TurnOn")})
		}, Feature, "feature: capability power@1.0 message turn-off added"},
		{"capability added", func(d *ir.Document) {
			d.Capabilities = append(d.Capabilities, ir.Capability{Name: "zzz", Version: "1.0"})
		}, Feature, "feature: capability zzz@1.0 added"},
		{"breaking wins over feature", func(d *ir.Document) {
			d.Types[0].Fields = append(d.Types[0].Fields[:1], ir.Field{Name: "zone", Type: str()})
		}, Breaking, "feature: field Endpoint.zone added"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := base()
			c.mutate(n)
			level, changes := Compare(base(), n)
			out := Format(level, changes)
			if level != c.level {
				t.Fatalf("level = %s, want %s\n%s", level, c.level, out)
			}
			first, _, _ := strings.Cut(out, "\n")
			if first != c.level.String() {
				t.Errorf("first line = %q", first)
			}
			if c.want != "" && !strings.Contains(out, c.want+"\n") {
				t.Errorf("report lacks %q:\n%s", c.want, out)
			}
			if c.want == "" && len(changes) != 0 {
				t.Errorf("want no changes, got:\n%s", out)
			}
		})
	}
}
