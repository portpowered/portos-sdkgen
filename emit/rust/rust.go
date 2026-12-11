// Package rust emits the Rust SDK's generated module (crates/portos/src/generated) from the IR.
//
// Layout of the output directory (a Rust module tree rooted at mod.rs):
//
//	mod.rs                contract constants and the module list
//	models.rs             one item per IR type: structs, open enums, open unions, aliases
//	params.rs             one struct per operation with path, query or header parameters
//	operations.rs         one struct per operation group with one async method per operation
//	errors.rs             error code and family constants
//	capabilities/mod.rs   one module per capability interface
//	capabilities/<x>.rs   message builders, attribute descriptors and constants
//
// The generated code relies on the hand-written runtime in the portos crate
// (crate::runtime, crate::Client, crate::Error, crate::Pages, crate::Page,
// crate::CapabilityMessage, crate::Attribute).
//
// When rustfmt is on PATH, the output is formatted with edition 2024 and max_width 120
// (the portos-rs settings), so it passes `cargo fmt --check` there.
package rust

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

const header = "// " + emit.Header + "\n\n"

// Emit writes the generated Rust module for doc into opts.OutDir.
func Emit(doc *ir.Document, opts emit.Options) error {
	if opts.OutDir == "" {
		return fmt.Errorf("rust emitter: empty output directory")
	}
	files, err := Generate(doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return err
	}
	staging, err := os.MkdirTemp("", "portos-sdkgen-rust-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if err := writeAll(staging, files); err != nil {
		return err
	}
	if err := format(staging, opts.OutDir); err != nil {
		return err
	}
	return sync(staging, opts.OutDir, files)
}

// Generate returns the generated files (relative path -> content) before formatting.
func Generate(doc *ir.Document) (map[string]string, error) {
	g, err := newGen(doc)
	if err != nil {
		return nil, err
	}
	models, envelopes := g.modelsFile()
	files := map[string]string{
		"mod.rs":              g.modFile(),
		"models.rs":           models,
		"models/envelopes.rs": envelopes,
		"params.rs":           g.paramsFile(),
		"operations.rs":       g.operationsFile(),
		"errors.rs":           g.errorsFile(),
	}
	for path, content := range g.capabilityFiles() {
		files[path] = content
	}
	return files, nil
}

func writeAll(dir string, files map[string]string) error {
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// format runs rustfmt over the staged module tree when rustfmt is available. It runs
// from outDir so a rust-toolchain.toml there selects the SDK repo's pinned rustfmt.
func format(staging, outDir string) error {
	bin, err := exec.LookPath("rustfmt")
	if err != nil {
		return nil
	}
	cfg := filepath.Join(staging, "rustfmt.toml")
	if err := os.WriteFile(cfg, []byte("edition = \"2024\"\nmax_width = 120\n"), 0o644); err != nil {
		return err
	}
	defer os.Remove(cfg)
	cmd := exec.Command(bin, "--edition", "2024", "--config-path", cfg, filepath.Join(staging, "mod.rs"))
	cmd.Dir = outDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("rust emitter: rustfmt failed: %v\n%s", err, stderr.String())
	}
	return nil
}

// sync copies changed files into outDir and deletes .rs files the emitter no longer produces.
func sync(staging, outDir string, files map[string]string) error {
	keep := map[string]bool{}
	for rel := range files {
		keep[filepath.FromSlash(rel)] = true
		src, err := os.ReadFile(filepath.Join(staging, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		dst := filepath.Join(outDir, filepath.FromSlash(rel))
		if old, err := os.ReadFile(dst); err == nil && bytes.Equal(old, src) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, src, 0o644); err != nil {
			return err
		}
	}
	var stale []string
	err := filepath.WalkDir(outDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".rs") {
			return err
		}
		rel, _ := filepath.Rel(outDir, p)
		if !keep[rel] {
			stale = append(stale, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(stale)
	for _, p := range stale {
		if err := os.Remove(p); err != nil {
			return err
		}
	}
	return nil
}

// writer accumulates generated source text.
type writer struct{ b strings.Builder }

func (w *writer) line(indent int, format string, args ...any) {
	if format == "" {
		w.b.WriteString("\n")
		return
	}
	w.b.WriteString(strings.Repeat("    ", indent))
	if len(args) == 0 {
		w.b.WriteString(format)
	} else {
		fmt.Fprintf(&w.b, format, args...)
	}
	w.b.WriteString("\n")
}

func (w *writer) raw(s string) { w.b.WriteString(s) }

func (w *writer) String() string { return w.b.String() }

// docs writes a description as /// (or //!) lines. Lines are left-trimmed outside code
// fences so no indented code block becomes a doctest, and fences are marked `text`.
func (w *writer) docs(indent int, prefix, text string) {
	for _, l := range docLines(text) {
		if l == "" {
			w.line(indent, "%s", prefix)
		} else {
			w.line(indent, "%s %s", prefix, l)
		}
	}
}

func docLines(text string) []string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r", ""))
	if text == "" {
		return nil
	}
	var out []string
	inFence := false
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimRight(l, " \t")
		t := strings.TrimLeft(l, " \t")
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			if inFence {
				out = append(out, "```")
			} else {
				out = append(out, "```text")
			}
			inFence = !inFence
			continue
		}
		if inFence {
			out = append(out, l)
		} else {
			out = append(out, t)
		}
	}
	if inFence {
		out = append(out, "```")
	}
	return out
}

func rustString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u{%x}`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
