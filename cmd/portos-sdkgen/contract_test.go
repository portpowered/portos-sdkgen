package main

import (
	"encoding/json"
	"testing"

	"github.com/portpowered/portos-sdkgen/ir"
)

// The builder keeps enum numbers as json.Number; emitters are written against a decoded IR
// file, so generate and update must hand them the same float64 values `ir` + `emit` would.
func TestRoundTripMatchesADecodedIRFile(t *testing.T) {
	doc := &ir.Document{
		IRVersion: ir.Version,
		Types: []ir.Type{{
			Name: "SampleRate", Kind: "enum", EnumBase: "integer",
			Values: []ir.EnumValue{{Value: json.Number("8000")}, {Value: json.Number("16000")}},
		}},
	}
	out, err := roundTrip(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range out.Types[0].Values {
		if _, ok := v.Value.(float64); !ok {
			t.Fatalf("value %v is %T, want float64", v.Value, v.Value)
		}
	}
}
