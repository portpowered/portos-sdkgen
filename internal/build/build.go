// Package build turns the published contract (openapi.json + capabilities.json) into the IR.
package build

import (
	"errors"

	"github.com/portpowered/portos-sdkgen/ir"
)

// Input names the contract files.
type Input struct {
	OpenAPIPath      string // generated/openapi/openapi.json
	CapabilitiesPath string // generated/capabilities/capabilities.json
	ContractPackage  string // "@portpowered/reference-data"
	ContractVersion  string // e.g. "0.5.27"
}

// Build reads the contract and returns the IR document.
func Build(in Input) (*ir.Document, error) {
	_ = in
	return nil, errors.New("build: not implemented")
}
