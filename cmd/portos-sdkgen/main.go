// Command portos-sdkgen builds the Port OS SDK IR and emits SDK code from it.
//
//	portos-sdkgen ir   --openapi openapi.json --capabilities capabilities.json --contract-version 0.5.27 --out portos.ir.json
//	portos-sdkgen emit --lang go|ts|python|rust|swift|kotlin --ir portos.ir.json --out <sdk>/generated
//	portos-sdkgen diff --old old.ir.json --new new.ir.json   (prints "breaking", "feature" or "none" and the changes)
//	portos-sdkgen contract --version 0.5.28|next [--out portos.ir.json]   (downloads a reference-data release from npm)
//	portos-sdkgen generate --config contract.json --lang go --out generated   (emits from the release contract.json names)
//	portos-sdkgen update   --config contract.json --tag next --lang go --out generated   (moves to a newer release)
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/internal/build"
	"github.com/portpowered/portos-sdkgen/internal/diff"
	"github.com/portpowered/portos-sdkgen/ir"
)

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
	case "contract":
		err = runContract(os.Args[2:])
	case "generate":
		err = runGenerate(os.Args[2:])
	case "update":
		err = runUpdate(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "portos-sdkgen:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: portos-sdkgen ir|emit|diff|contract|generate|update [flags]")
	os.Exit(2)
}

func runIR(args []string) error {
	fs := flag.NewFlagSet("ir", flag.ExitOnError)
	in := build.Input{
		ContractPackage: "@portpowered/reference-data",
		Warn:            func(msg string) { fmt.Fprintln(os.Stderr, "warning:", msg) },
	}
	fs.StringVar(&in.OpenAPIPath, "openapi", "", "path to openapi.json")
	fs.StringVar(&in.CapabilitiesPath, "capabilities", "", "path to capabilities.json")
	fs.StringVar(&in.ContractVersion, "contract-version", "", "reference-data version")
	out := fs.String("out", "portos.ir.json", "output IR file")
	_ = fs.Parse(args)
	if in.OpenAPIPath == "" || in.CapabilitiesPath == "" || in.ContractVersion == "" {
		return fmt.Errorf("ir: --openapi, --capabilities and --contract-version are required")
	}
	doc, err := build.Build(in)
	if err != nil {
		return err
	}
	b, err := build.Marshal(doc)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s: %d types, %d operations, %d capabilities\n", *out, len(doc.Types), len(doc.Operations), len(doc.Capabilities))
	return nil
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
	lang := fs.String("lang", "", "go|ts|python|rust|swift|kotlin")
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
	fs := flag.NewFlagSet("diff", flag.ExitOnError)
	oldPath := fs.String("old", "", "previous IR file")
	newPath := fs.String("new", "", "new IR file")
	_ = fs.Parse(args)
	if *oldPath == "" || *newPath == "" {
		return fmt.Errorf("diff: --old and --new are required")
	}
	oldDoc, err := readIR(*oldPath)
	if err != nil {
		return err
	}
	newDoc, err := readIR(*newPath)
	if err != nil {
		return err
	}
	level, changes := diff.Compare(oldDoc, newDoc)
	_, err = fmt.Print(diff.Format(level, changes))
	return err
}
