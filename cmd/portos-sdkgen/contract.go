package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/internal/build"
	"github.com/portpowered/portos-sdkgen/internal/contract"
	"github.com/portpowered/portos-sdkgen/internal/diff"
	"github.com/portpowered/portos-sdkgen/ir"
)

func fetcher(registry string) contract.Fetcher {
	return contract.Fetcher{Registry: registry, Client: &http.Client{Timeout: 2 * time.Minute}}
}

// fetchIR downloads a contract release and builds its IR.
func fetchIR(ctx context.Context, f contract.Fetcher, versionOrTag string) (*ir.Document, error) {
	rel, err := f.Fetch(ctx, versionOrTag)
	if err != nil {
		return nil, err
	}
	doc, err := build.Build(build.Input{
		OpenAPI:         rel.OpenAPI,
		Capabilities:    rel.Capabilities,
		ContractPackage: contract.Package,
		ContractVersion: rel.Version,
		Warn:            func(msg string) { fmt.Fprintln(os.Stderr, "warning:", msg) },
	})
	if err != nil {
		return nil, err
	}
	return roundTrip(doc)
}

// roundTrip gives the document exactly the values an emitter sees when it reads an IR file
// (`ir` then `emit`): the builder keeps numbers as json.Number, a decoded file has float64.
func roundTrip(doc *ir.Document) (*ir.Document, error) {
	b, err := build.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var out ir.Document
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func writeIR(doc *ir.Document, path string) error {
	b, err := build.Marshal(doc)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func emitDoc(lang string, doc *ir.Document, opts emit.Options) error {
	fn, ok := emitters[lang]
	if !ok {
		return fmt.Errorf("unknown --lang %q", lang)
	}
	return fn(doc, opts)
}

// runContract resolves a contract version or dist-tag, prints the exact version, and with --out
// writes that release's IR.
func runContract(args []string) error {
	fs := flag.NewFlagSet("contract", flag.ExitOnError)
	version := fs.String("version", "", "reference-data version or dist-tag (e.g. 0.5.28 or next)")
	out := fs.String("out", "", "write the release's IR here (omit to only resolve the version)")
	registry := fs.String("registry", contract.DefaultRegistry, "npm registry")
	_ = fs.Parse(args)
	if *version == "" {
		return fmt.Errorf("contract: --version is required")
	}
	ctx := context.Background()
	f := fetcher(*registry)
	if *out == "" {
		v, err := f.Resolve(ctx, *version)
		if err != nil {
			return err
		}
		fmt.Println(v)
		return nil
	}
	doc, err := fetchIR(ctx, f, *version)
	if err != nil {
		return err
	}
	if err := writeIR(doc, *out); err != nil {
		return err
	}
	fmt.Println(doc.Contract.Version)
	return nil
}

// runGenerate emits an SDK's generated code from the contract release its contract.json names.
func runGenerate(args []string) error {
	fs := flag.NewFlagSet("generate", flag.ExitOnError)
	config := fs.String("config", "contract.json", "the SDK's contract.json")
	lang := fs.String("lang", "", "go|ts|python|rust|swift|kotlin")
	var opts emit.Options
	fs.StringVar(&opts.OutDir, "out", "generated", "output directory (owned by the emitter)")
	fs.StringVar(&opts.PackageName, "package", "", "package name override")
	irOut := fs.String("ir-out", "", "also write the IR here")
	registry := fs.String("registry", contract.DefaultRegistry, "npm registry")
	_ = fs.Parse(args)
	cfg, err := contract.ReadConfig(*config)
	if err != nil {
		return err
	}
	doc, err := fetchIR(context.Background(), fetcher(*registry), cfg.ReferenceData)
	if err != nil {
		return err
	}
	if *irOut != "" {
		if err := writeIR(doc, *irOut); err != nil {
			return err
		}
	}
	if err := emitDoc(*lang, doc, opts); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "generated %s from %s@%s\n", opts.OutDir, contract.Package, cfg.ReferenceData)
	return nil
}

// runUpdate moves an SDK to the newest contract release a dist-tag names. When that release is
// newer than contract.json's, it regenerates the code, rewrites contract.json and classifies the
// change with diff. It prints key=value lines for $GITHUB_OUTPUT: changed, previous, version and,
// when changed, level (breaking|feature|none) and prefix (the conventional-commit type).
func runUpdate(args []string) error {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	config := fs.String("config", "contract.json", "the SDK's contract.json")
	tag := fs.String("tag", "next", "dist-tag (or version) to move to")
	lang := fs.String("lang", "", "go|ts|python|rust|swift|kotlin")
	var opts emit.Options
	fs.StringVar(&opts.OutDir, "out", "generated", "output directory (owned by the emitter)")
	fs.StringVar(&opts.PackageName, "package", "", "package name override")
	summary := fs.String("summary", "", "write a Markdown summary of the change here")
	registry := fs.String("registry", contract.DefaultRegistry, "npm registry")
	_ = fs.Parse(args)
	if _, ok := emitters[*lang]; !ok {
		return fmt.Errorf("unknown --lang %q", *lang)
	}
	cfg, err := contract.ReadConfig(*config)
	if err != nil {
		return err
	}
	ctx := context.Background()
	f := fetcher(*registry)
	latest, err := f.Resolve(ctx, *tag)
	if err != nil {
		return err
	}
	newer, err := contract.Newer(latest, cfg.ReferenceData)
	if err != nil {
		return err
	}
	if !newer {
		fmt.Printf("changed=false\nprevious=%s\nversion=%s\n", cfg.ReferenceData, cfg.ReferenceData)
		return nil
	}
	oldDoc, err := fetchIR(ctx, f, cfg.ReferenceData)
	if err != nil {
		return err
	}
	newDoc, err := fetchIR(ctx, f, latest)
	if err != nil {
		return err
	}
	level, changes := diff.Compare(oldDoc, newDoc)
	if err := emitDoc(*lang, newDoc, opts); err != nil {
		return err
	}
	previous := cfg.ReferenceData
	cfg.ReferenceData = latest
	if err := contract.WriteConfig(*config, cfg); err != nil {
		return err
	}
	if *summary != "" {
		if err := os.WriteFile(*summary, []byte(updateSummary(previous, latest, level, changes)), 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("changed=true\nprevious=%s\nversion=%s\nlevel=%s\nprefix=%s\n", previous, latest, level, commitPrefix(level))
	return nil
}

func commitPrefix(level diff.Level) string {
	switch level {
	case diff.Breaking:
		return "feat!"
	case diff.Feature:
		return "feat"
	}
	return "fix"
}

func updateSummary(previous, latest string, level diff.Level, changes []diff.Change) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Contract `%s` %s -> %s: **%s**.\n\n", contract.Package, previous, latest, level)
	if len(changes) == 0 {
		b.WriteString("No API changes (descriptions, examples or the contract version only).\n")
		return b.String()
	}
	b.WriteString("```text\n")
	b.WriteString(diff.Format(level, changes))
	b.WriteString("```\n")
	return b.String()
}
