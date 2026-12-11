// Package python emits the python SDK's generated/ folder from the IR.
package python

import (
	"errors"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

// Emit writes the generated python code for doc into opts.OutDir.
func Emit(doc *ir.Document, opts emit.Options) error {
	_ = doc
	_ = opts
	return errors.New("python emitter: not implemented")
}
