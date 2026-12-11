package build

import (
	"strings"
	"testing"

	"github.com/portpowered/portos-sdkgen/ir"
)

func TestValidateRejectsNonIdentifierNames(t *testing.T) {
	d := &ir.Document{IRVersion: ir.Version, Types: []ir.Type{{Name: "Configuration-2", Kind: ir.KindObject}}}
	if err := Validate(d); err == nil || !strings.Contains(err.Error(), `"Configuration-2"`) {
		t.Fatalf("Validate = %v, want a non-identifier error", err)
	}
}
