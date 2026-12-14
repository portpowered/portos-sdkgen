package swift

import (
	"encoding/json"
	"flag"
	"io/fs"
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
			t.Errorf("%s differs from golden (run go test ./emit/swift/... -update and review the diff)", name)
		}
	}
}

// TestDeterministicAndOwnsOutDir re-emits into a directory holding a stale file.
func TestDeterministicAndOwnsOutDir(t *testing.T) {
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Stale.swift"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Emit(doc, emit.Options{OutDir: dir}); err != nil {
		t.Fatal(err)
	}
	first := readDir(t, dir)
	if _, ok := first["Stale.swift"]; ok {
		t.Error("Stale.swift was not removed")
	}
	if err := Emit(doc, emit.Options{OutDir: dir}); err != nil {
		t.Fatal(err)
	}
	second := readDir(t, dir)
	if len(first) != len(second) {
		t.Errorf("file count changed between two emits: %d then %d", len(first), len(second))
	}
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
	all := func(prefix string) string {
		var names []string
		for n := range files {
			if strings.HasPrefix(n, prefix) {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		var b strings.Builder
		for _, n := range names {
			b.WriteString(files[n])
		}
		return b.String()
	}
	models, ops, caps := all("Models+"), all("API"), all("Capabilities")
	for _, c := range []struct{ where, text, want string }{
		{"models", models, "public struct Configuration2: Codable, Hashable, Sendable {"},
		{"models", models, "public struct ErrorModel: Codable, Hashable, Sendable {"},
		{"models", models, "public struct ErrorCode: OpenStringEnum {"},
		{"models", models, `    public static let rateLimited = ErrorCode(rawValue: "rate.limited")`},
		{"models", models, "public indirect enum Pet: Codable, Hashable, Sendable {"},
		{"models", models, "    case unknown(JSONValue)"},
		{"models", models, "public struct Priority: OpenIntEnum {"},
		{"models", models, "    public static let _1 = Priority(rawValue: 1)"},
		{"models", models, "    public var authToken: String?"},
		{"models", models, `        case authToken = "auth-token"`},
		{"models", models, `(["header", "name"], .string("turn-on")), (["header", "version"], .string("1.0"))`},
		{"api", ops, "    public func enumerateEndpointsAll(_ params: EnumerateEndpointsParams = .init(), options: RequestOptions = .init()) -> PageSequence<Endpoint> {"},
		{"api", ops, "    public var ownerId: String?"},
		{"api", ops, "    public var idempotencyKey: String?"},
		{"api", ops, `JSONValue.encoding(body, setting: ["paginationContext", "nextToken"], to: token)`},
		{"api", ops, "    public func getMetrics(options: RequestOptions = .init()) async throws -> String {"},
		{"capabilities", caps, "public let power = powerV2_0"},
		{"capabilities", caps, "public let switch_ = SwitchCapability()"},
		{"capabilities", caps, "    public func turnOff(_ body: PowerTurnOffMessage = .init()) -> CapabilityMessage<PowerTurnOffMessage> {"},
		{"capabilities", caps, "    public func setBrightness(_ body: BrightnessSetBrightnessMessage) -> CapabilityMessage<BrightnessSetBrightnessMessage> {"},
		{"contract", files["Contract.swift"], `    public static let version = "0.0.1-fixture"`},
	} {
		if !strings.Contains(c.text, c.want) {
			t.Errorf("%s: missing %q", c.where, c.want)
		}
	}
	if strings.Contains(caps, "func powerChanged(") {
		t.Error("an out-only message got a builder")
	}
}

// TestCompiles builds the fixture output and, when present, the real contract IR's output with
// the portos-swift runtime. It skips when swift is not on PATH or ../portos-swift is missing.
func TestCompiles(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	sdks, _ := filepath.Abs(filepath.Join("..", "..", ".."))
	runtime := filepath.Join(sdks, "portos-swift", "Sources", "PortOS")
	if _, err := os.Stat(runtime); err != nil {
		t.Skip("portos-swift checkout not found next to portos-sdkgen")
	}
	if _, err := exec.LookPath("swift"); err != nil {
		t.Skip("swift not on PATH")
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
			src := filepath.Join(dir, "Sources", "PortOS")
			for _, sub := range []string{"Runtime", "Auth"} {
				copyDir(t, filepath.Join(runtime, sub), filepath.Join(src, sub))
			}
			if err := Emit(loadIR(t, cases[name]), emit.Options{OutDir: filepath.Join(src, "Generated")}); err != nil {
				t.Fatal(err)
			}
			manifest := "// swift-tools-version:5.9\nimport PackageDescription\n" +
				"let package = Package(name: \"PortOS\", platforms: [.macOS(.v13), .iOS(.v16)], " +
				"products: [.library(name: \"PortOS\", targets: [\"PortOS\"])], targets: [.target(name: \"PortOS\")])\n"
			if err := os.WriteFile(filepath.Join(dir, "Package.swift"), []byte(manifest), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("swift", "build")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("swift build: %v\n%s", err, out)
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

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func copyDir(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}
