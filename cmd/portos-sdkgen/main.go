// Command portos-sdkgen builds the Port OS SDK IR and emits SDK code from it.
//
//	portos-sdkgen ir   --openapi openapi.json --capabilities capabilities.json --contract-version 0.5.27 --out portos.ir.json
//	portos-sdkgen emit --lang go|ts|python|rust --ir portos.ir.json --out <sdk>/generated
//	portos-sdkgen diff --old old.ir.json --new new.ir.json   (prints "breaking", "feature" or "none" and the changes)
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/emit/golang"
	"github.com/portpowered/portos-sdkgen/emit/python"
	"github.com/portpowered/portos-sdkgen/emit/rust"
	"github.com/portpowered/portos-sdkgen/emit/typescript"
	"github.com/portpowered/portos-sdkgen/internal/build"
	"github.com/portpowered/portos-sdkgen/ir"
)

var emitters = map[string]func(*ir.Document, emit.Options) error{
	"go":     golang.Emit,
	"ts":     typescript.Emit,
	"python": python.Emit,
	"rust":   rust.Emit,
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "ir":
		err = runIR(os.Args[2:])
	case "emit":
		err = runEmit(os.Args[2:])
	case "diff":
		err = runDiff(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "portos-sdkgen:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: portos-sdkgen ir|emit|diff [flags]")
	os.Exit(2)
}

func runIR(args []string) error {
	fs := flag.NewFlagSet("ir", flag.ExitOnError)
	in := build.Input{ContractPackage: "@portpowered/reference-data"}
	fs.StringVar(&in.OpenAPIPath, "openapi", "", "path to openapi.json")
	fs.StringVar(&in.CapabilitiesPath, "capabilities", "", "path to capabilities.json")
	fs.StringVar(&in.ContractVersion, "contract-version", "", "reference-data version")
	out := fs.String("out", "portos.ir.json", "output IR file")
	_ = fs.Parse(args)
	doc, err := build.Build(in)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(*out, append(b, '\n'), 0o644)
}

func readIR(path string) (*ir.Document, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc ir.Document
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if doc.IRVersion != ir.Version {
		return nil, fmt.Errorf("%s: irVersion %d, this generator reads %d", path, doc.IRVersion, ir.Version)
	}
	return &doc, nil
}

func runEmit(args []string) error {
	fs := flag.NewFlagSet("emit", flag.ExitOnError)
	lang := fs.String("lang", "", "go|ts|python|rust")
	irPath := fs.String("ir", "portos.ir.json", "IR file")
	var opts emit.Options
	fs.StringVar(&opts.OutDir, "out", "generated", "output directory (owned by the emitter)")
	fs.StringVar(&opts.PackageName, "package", "", "package name override")
	_ = fs.Parse(args)
	fn, ok := emitters[*lang]
	if !ok {
		return fmt.Errorf("unknown --lang %q", *lang)
	}
	doc, err := readIR(*irPath)
	if err != nil {
		return err
	}
	return fn(doc, opts)
}

func runDiff(args []string) error {
	return fmt.Errorf("diff: not implemented")
}
