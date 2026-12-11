// Package rust emits the rust SDK's generated/ folder from the IR.
package rust

import (
	"errors"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

// Emit writes the generated rust code for doc into opts.OutDir.
func Emit(doc *ir.Document, opts emit.Options) error {
	_ = doc
	_ = opts
	return errors.New("rust emitter: not implemented")
}
