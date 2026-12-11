package rust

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
		t.Fatal(err)
	}
	return &doc
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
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

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestGolden emits the fixture IR (formatted by rustfmt) and compares it with testdata/golden.
func TestGolden(t *testing.T) {
	if _, err := exec.LookPath("rustfmt"); err != nil {
		t.Skip("rustfmt not on PATH; the golden files are rustfmt output")
	}
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	out := t.TempDir()
	if err := Emit(doc, emit.Options{OutDir: out}); err != nil {
		t.Fatal(err)
	}
	got := readTree(t, out)
	golden := filepath.Join("testdata", "golden")
	if *update {
		if err := os.RemoveAll(golden); err != nil {
			t.Fatal(err)
		}
		for rel, content := range got {
			p := filepath.Join(golden, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	want := readTree(t, golden)
	if strings.Join(keys(got), ",") != strings.Join(keys(want), ",") {
		t.Fatalf("files differ:\n got %v\nwant %v", keys(got), keys(want))
	}
	for _, k := range keys(want) {
		if got[k] != want[k] {
			t.Errorf("%s differs from the golden file; run go test ./emit/rust/... -update and review the diff", k)
		}
	}
}

// TestDeterministicAndOwned checks byte-identical output across runs and that stale files are removed.
func TestDeterministicAndOwned(t *testing.T) {
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	a, err := Generate(doc)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Generate(doc)
	if err != nil {
		t.Fatal(err)
	}
	for k := range a {
		if a[k] != b[k] {
			t.Fatalf("%s is not deterministic", k)
		}
		if !strings.HasPrefix(a[k], "// "+emit.Header+"\n") {
			t.Fatalf("%s lacks the generated header", k)
		}
	}
	out := t.TempDir()
	stale := filepath.Join(out, "capabilities", "gone.rs")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("// old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Emit(doc, emit.Options{OutDir: out}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale file kept: %v", err)
	}
}

// TestNames pins the documented naming rules.
func TestNames(t *testing.T) {
	cases := map[string]string{
		"enumerateEndpoints": "enumerate_endpoints",
		"turn-off":           "turn_off",
		"getOAuthClient":     "get_oauth_client",
		"oAuthFlows":         "oauth_flows",
		"HTTPServer":         "http_server",
		"pm2-5-sensor":       "pm2_5_sensor",
		"x.api.key":          "x_api_key",
		"2fa":                "n2fa",
		"FIRE_FORGET":        "fire_forget",
	}
	for in, want := range cases {
		if got := snake(in); got != want {
			t.Errorf("snake(%q) = %q, want %q", in, got, want)
		}
	}
	if got := pascal("FIRE_FORGET"); got != "FireForget" {
		t.Errorf("pascal = %q", got)
	}
	if got := ident("type"); got != "r#type" {
		t.Errorf("ident(type) = %q", got)
	}
	if got := ident("self"); got != "self_" {
		t.Errorf("ident(self) = %q", got)
	}
	if got := typeName("String"); got != "StringModel" {
		t.Errorf("typeName(String) = %q", got)
	}
}

// TestRealIR emits the real contract IR when it exists. With PORTOS_RS_SDK set to the
// portos-rs checkout, it emits into crates/portos/src/generated and runs cargo check there.
func TestRealIR(t *testing.T) {
	path := filepath.Join("..", "..", "..", "_contract", "portos.ir.json")
	if _, err := os.Stat(path); err != nil {
		t.Skip("no real IR at " + path)
	}
	doc := loadIR(t, path)
	if _, err := Generate(doc); err != nil {
		t.Fatal(err)
	}
	repo := os.Getenv("PORTOS_RS_SDK")
	if repo == "" {
		return
	}
	if err := Emit(doc, emit.Options{OutDir: filepath.Join(repo, "crates", "portos", "src", "generated")}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("cargo", "check", "-p", "portos", "--all-targets")
	cmd.Dir = repo
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cargo check: %v\n%s", err, b)
	}
}
