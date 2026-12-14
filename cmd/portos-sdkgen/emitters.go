//go:build !noemit

package main

import (
	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/emit/golang"
	"github.com/portpowered/portos-sdkgen/emit/kotlin"
	"github.com/portpowered/portos-sdkgen/emit/python"
	"github.com/portpowered/portos-sdkgen/emit/rust"
	"github.com/portpowered/portos-sdkgen/emit/swift"
	"github.com/portpowered/portos-sdkgen/emit/typescript"
	"github.com/portpowered/portos-sdkgen/ir"
)

var emitters = map[string]func(*ir.Document, emit.Options) error{
	"go":     golang.Emit,
	"ts":     typescript.Emit,
	"python": python.Emit,
	"rust":   rust.Emit,
	"swift":  swift.Emit,
	"kotlin": kotlin.Emit,
}
