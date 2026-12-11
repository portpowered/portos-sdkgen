//go:build noemit

package main

import (
	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

// Built with -tags noemit: only the ir and diff commands, for when an emitter does not compile.
var emitters = map[string]func(*ir.Document, emit.Options) error{}
