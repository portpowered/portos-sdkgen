// Package typescript emits the typescript SDK's generated/ folder from the IR.
package typescript

import (
	"errors"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

// Emit writes the generated typescript code for doc into opts.OutDir.
func Emit(doc *ir.Document, opts emit.Options) error {
	_ = doc
	_ = opts
	return errors.New("typescript emitter: not implemented")
}
