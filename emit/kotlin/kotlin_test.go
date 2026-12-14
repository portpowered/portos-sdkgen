package kotlin

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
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

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestGolden emits the fixture IR and compares every file with testdata/golden.
func TestGolden(t *testing.T) {
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	files, err := Render(doc, "")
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
	golden := readTree(t, goldenDir)
	if len(golden) != len(files) {
		t.Errorf("golden has %d files, emitter produced %d (run go test -update)", len(golden), len(files))
	}
	for name, got := range files {
		if !strings.HasPrefix(got, headerLine) {
			t.Errorf("%s: missing generated header", name)
		}
		if golden[name] != got {
			t.Errorf("%s differs from golden (run go test ./emit/kotlin/... -update and review the diff)", name)
		}
	}
}

// TestDeterministicAndOwnsOutDir re-emits into a directory holding stale files.
func TestDeterministicAndOwnsOutDir(t *testing.T) {
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	dir := t.TempDir()
	stale := filepath.Join(dir, "com", "old", "Stale.kt")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Emit(doc, emit.Options{OutDir: dir}); err != nil {
		t.Fatal(err)
	}
	first := readTree(t, dir)
	if _, err := os.Stat(filepath.Join(dir, "com", "old")); !os.IsNotExist(err) {
		t.Error("the stale file and its directory were not removed")
	}
	if err := Emit(doc, emit.Options{OutDir: dir}); err != nil {
		t.Fatal(err)
	}
	second := readTree(t, dir)
	if len(first) != len(second) {
		t.Fatalf("file count changed between emits: %d vs %d", len(first), len(second))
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
	files, err := Render(doc, "")
	if err != nil {
		t.Fatal(err)
	}
	const p = "com/portoperatingsystem/portos/"
	all := func(prefix string) string {
		var b strings.Builder
		for name, c := range files {
			if strings.HasPrefix(name, p+prefix) {
				b.WriteString(c)
			}
		}
		return b.String()
	}
	models, api, caps := all("models/"), all("api/"), all("capabilities/")
	for _, c := range []struct{ where, got, want string }{
		{"models", models, "public data class Configuration2("},
		{"models", models, "public data class Promise("},
		{"models", models, "public data class ErrorModel("},
		{"models", models, "public value class ErrorCode(public val value: String) {"},
		{"models", models, "        public val RATE_LIMITED: ErrorCode = ErrorCode(\"rate.limited\")"},
		{"models", models, "public sealed interface Pet {"},
		{"models", models, "    public data class Dog(public val value: com.portoperatingsystem.portos.models.Dog) : Pet"},
		{"models", models, "                \"dog\", \"puppy\" -> return UnionSupport.decode(json, serializer<com.portoperatingsystem.portos.models.Dog>())?.let { Dog(it) } ?: Unknown(json)"},
		{"models", models, "public sealed interface CapabilityRequestMessage {"},
		{"models", models, "    @SerialName(\"auth-token\")\n    public val authToken: String? = null,"},
		{"models", models, "public typealias Timestamp = String"},
		{"api", api, "    public fun enumerateEndpointsAll(params: EnumerateEndpointsParams = EnumerateEndpointsParams(), options: RequestOptions = RequestOptions()): Flow<Endpoint> {"},
		{"api", api, "    public val idempotencyKey: String? = null,"},
		{"api", api, "withPath(json, \"paginationContext.nextToken\", token)"},
		{"api", api, "    public suspend fun getMetrics(options: RequestOptions = RequestOptions()): String ="},
		{"api", api, "        bodyType = BodyType.FORM,"},
		{"capabilities", caps, "public object PowerV2_0 : CapabilityInterface("},
		{"capabilities", caps, "public object Power : CapabilityInterface("},
		{"capabilities", caps, "public object Switch : CapabilityInterface("},
		{"capabilities", caps, "    public fun turnOff(body: PowerTurnOffMessage = PowerTurnOffMessage()): CapabilityMessage<PowerTurnOffMessage> ="},
		{"capabilities", caps, "    public fun setBrightness(body: BrightnessSetBrightnessMessage): CapabilityMessage<BrightnessSetBrightnessMessage> ="},
		{"capabilities", caps, "    \"power@2.0\" to PowerV2_0,"},
		{"contract", files[p+"Contract.kt"], "public const val CONTRACT_VERSION: String = \"0.0.1-fixture\""},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("%s: missing %q", c.where, c.want)
		}
	}
	if strings.Contains(caps, "powerChanged(") {
		t.Error("an out-only message got a builder")
	}
}

// TestRealContract emits the newest contract IR, when present, to check the emitter handles it.
func TestRealContract(t *testing.T) {
	path := filepath.Join("..", "..", "..", "_contract", "portos.ir.json")
	if _, err := os.Stat(path); err != nil {
		t.Skip("no ../_contract/portos.ir.json")
	}
	files, err := Render(loadIR(t, path), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 10 {
		t.Fatalf("only %d files", len(files))
	}
}
