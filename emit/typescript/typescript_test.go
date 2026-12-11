package typescript

import (
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/portpowered/portos-sdkgen/emit"
	"github.com/portpowered/portos-sdkgen/ir"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/golden")

func loadIR(t *testing.T, path string) *ir.Document {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc ir.Document
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return &doc
}

// TestGolden emits the fixture IR and compares every file with testdata/golden.
func TestGolden(t *testing.T) {
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	files, err := Render(doc)
	if err != nil {
		t.Fatal(err)
	}
	goldenDir := filepath.Join("testdata", "golden")
	if *update {
		if err := os.RemoveAll(goldenDir); err != nil {
			t.Fatal(err)
		}
		if err := Emit(doc, emit.Options{OutDir: goldenDir}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(goldenDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(files) {
		t.Errorf("golden has %d files, emitter produced %d (run go test -update)", len(entries), len(files))
	}
	for name, got := range files {
		if !strings.HasPrefix(got, "// "+emit.Header+"\n") {
			t.Errorf("%s: missing generated header", name)
		}
		want, err := os.ReadFile(filepath.Join(goldenDir, name))
		if err != nil {
			t.Errorf("%s: %v (run go test -update)", name, err)
			continue
		}
		if got != string(want) {
			t.Errorf("%s differs from golden (run go test ./emit/typescript/... -update and review the diff)", name)
		}
	}
}

// TestDeterministicAndOwnsOutDir re-emits into a directory holding a stale file.
func TestDeterministicAndOwnsOutDir(t *testing.T) {
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stale.ts"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Emit(doc, emit.Options{OutDir: dir}); err != nil {
		t.Fatal(err)
	}
	first := readDir(t, dir)
	if _, ok := first["stale.ts"]; ok {
		t.Error("stale.ts was not removed")
	}
	if err := Emit(doc, emit.Options{OutDir: dir}); err != nil {
		t.Fatal(err)
	}
	second := readDir(t, dir)
	for name, content := range first {
		if second[name] != content {
			t.Errorf("%s changed between two emits", name)
		}
	}
}

// TestNaming pins the naming rules the SDK README documents.
func TestNaming(t *testing.T) {
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	files, err := Render(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ file, want string }{
		{"models.ts", "export interface Configuration2 {"},
		{"models.ts", "export interface PromiseModel {"},
		{"models.ts", "export interface ErrorModel {"},
		{"models.ts", "export type ErrorCode = 'BAD_REQUEST' | 'NOT_FOUND' | 'OLD_CODE' | 'rate.limited' | (string & {});"},
		{"models.ts", "  'rate.limited': 'rate.limited',"},
		{"models.ts", "export type Pet = Cat | Dog | UnknownVariant;"},
		{"models.ts", "export function isDog(v: unknown): v is Dog {\n  return matchShape(v, [], [[['kind'], 'dog']]) || matchShape(v, [], [[['kind'], 'puppy']]);"},
		{"models.ts", "    [['header', 'name'], 'turn-on'],\n    [['header', 'version'], '1.0'],"},
		{"models.ts", "export type StringOrNumber = string | number;"},
		{"models.ts", "  'auth-token'?: string;"},
		{"operations.ts", "  enumerateEndpointsAll(params: EnumerateEndpointsParams = {}, options?: RequestOptions): AsyncIterableIterator<M.Endpoint> {"},
		{"operations.ts", "  ownerId?: string;"},
		{"operations.ts", "  idempotencyKey?: string;"},
		{"operations.ts", "withPath(body, 'paginationContext.nextToken', token)"},
		{"operations.ts", "  getMetrics(options?: RequestOptions): Promise<string> {"},
		{"capabilities.ts", "export const power = powerV2_0;"},
		{"capabilities.ts", "export const switch_ = {"},
		{"capabilities.ts", "  turnOff(body: M.PowerTurnOffMessage = {}): CapabilityMessage<'turn-off', M.PowerTurnOffMessage> {"},
		{"capabilities.ts", "  setBrightness(body: M.BrightnessSetBrightnessMessage): CapabilityMessage<'set-brightness', M.BrightnessSetBrightnessMessage> {"},
		{"meta.ts", "export const CONTRACT_VERSION = '0.0.1-fixture';"},
	} {
		if !strings.Contains(files[c.file], c.want) {
			t.Errorf("%s: missing %q", c.file, c.want)
		}
	}
	if strings.Contains(files["capabilities.ts"], "powerChanged(") {
		t.Error("an out-only message got a builder")
	}
}

// TestCompiles type-checks the fixture output and, when present, the real contract IR's
// output against the portos-js runtime with the SDK's strict compiler settings.
// It skips when portos-js or its node_modules are missing.
func TestCompiles(t *testing.T) {
	sdks, _ := filepath.Abs(filepath.Join("..", "..", ".."))
	js := filepath.Join(sdks, "portos-js")
	tsc := filepath.Join(js, "node_modules", "typescript", "bin", "tsc")
	if _, err := os.Stat(tsc); err != nil {
		t.Skip("portos-js/node_modules/typescript not installed")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not on PATH")
	}
	cases := map[string]string{"fixture": filepath.Join("testdata", "fixture.ir.json")}
	if real := filepath.Join(sdks, "_contract", "portos.ir.json"); fileExists(real) {
		cases["contract"] = real
	} else {
		t.Log("no _contract/portos.ir.json; compiling the fixture only")
	}
	names := make([]string, 0, len(cases))
	for n := range cases {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Emit(loadIR(t, cases[name]), emit.Options{OutDir: filepath.Join(dir, "src", "generated")}); err != nil {
				t.Fatal(err)
			}
			copyDir(t, filepath.Join(js, "src", "runtime"), filepath.Join(dir, "src", "runtime"))
			tsconfig := `{
  "compilerOptions": {
    "target": "es2022", "lib": ["es2022", "dom", "dom.iterable"], "module": "nodenext",
    "moduleResolution": "nodenext", "strict": true, "noUncheckedIndexedAccess": true,
    "isolatedModules": true, "verbatimModuleSyntax": true, "erasableSyntaxOnly": true,
    "allowImportingTsExtensions": true, "noEmit": true, "skipLibCheck": true, "types": []
  },
  "include": ["src"]
}
`
			if err := os.WriteFile(filepath.Join(dir, "tsconfig.json"), []byte(tsconfig), 0o644); err != nil {
				t.Fatal(err)
			}
			// The runtime imports the generated meta; a package.json makes .ts ESM resolution work.
			if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"type":"module"}`), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("node", tsc, "-p", filepath.Join(dir, "tsconfig.json"))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("tsc failed: %v\n%s", err, truncate(string(out), 4000))
			}
		})
	}
}

func readDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func copyDir(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ts") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(from, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, e.Name()), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n..."
}
