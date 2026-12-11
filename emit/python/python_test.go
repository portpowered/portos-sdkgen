package python

import (
	"bytes"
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

var update = flag.Bool("update", false, "rewrite the golden files under testdata/golden")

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

func TestGolden(t *testing.T) {
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	files, err := Render(doc, "")
	if err != nil {
		t.Fatal(err)
	}
	again, err := Render(doc, "")
	if err != nil {
		t.Fatal(err)
	}
	goldenDir := filepath.Join("testdata", "golden")
	if *update {
		if err := os.RemoveAll(goldenDir); err != nil {
			t.Fatal(err)
		}
		if err := writeFiles(goldenDir, files); err != nil {
			t.Fatal(err)
		}
	}
	var names []string
	for name, b := range files {
		names = append(names, name)
		if !bytes.Equal(b, again[name]) {
			t.Errorf("%s: output is not deterministic", name)
		}
		if !bytes.HasPrefix(b, []byte(headerLine)) {
			t.Errorf("%s: missing generated header", name)
		}
		want, err := os.ReadFile(filepath.Join(goldenDir, filepath.FromSlash(name)))
		if err != nil {
			t.Errorf("%s: %v (run go test ./emit/python/... -update)", name, err)
			continue
		}
		if !bytes.Equal(b, want) {
			t.Errorf("%s differs from golden (run go test ./emit/python/... -update and review the diff)", name)
		}
	}
	sort.Strings(names)
	var goldenNames []string
	_ = filepath.Walk(goldenDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && (strings.HasSuffix(p, ".py") || strings.HasSuffix(p, ".pyi")) {
			rel, _ := filepath.Rel(goldenDir, p)
			goldenNames = append(goldenNames, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(goldenNames)
	if strings.Join(names, ",") != strings.Join(goldenNames, ",") {
		t.Errorf("file set %v, golden has %v", names, goldenNames)
	}
}

func TestNaming(t *testing.T) {
	cases := map[string]string{
		"enumerateEndpoints":                   "enumerate_endpoints",
		"getOAuthClient":                       "get_oauth_client",
		"oAuthFlows":                           "oauth_flows",
		"getMCPOAuthProtectedResourceMetadata": "get_mcp_oauth_protected_resource_metadata",
		"getJWKS":                              "get_jwks",
		"auth-token":                           "auth_token",
		"created_at":                           "created_at",
		"pm2-5":                                "pm2_5",
		"HTTPServer":                           "http_server",
		"Endpoint Groups":                      "endpoint_groups",
		"2fa":                                  "n2fa",
	}
	for in, want := range cases {
		if got := snake(in); got != want {
			t.Errorf("snake(%q) = %q, want %q", in, got, want)
		}
	}
	if got := safeIdent("class", nil); got != "class_" {
		t.Errorf("safeIdent(class) = %q", got)
	}
	if got := safeIdent("json", fieldReserved); got != "json_" {
		t.Errorf("safeIdent(json) = %q", got)
	}
	for in, want := range map[string]string{"Configuration-2": "Configuration_2", "9Lives": "_9Lives", "Ok": "Ok"} {
		if got := typeIdent(in); got != want {
			t.Errorf("typeIdent(%q) = %q, want %q", in, got, want)
		}
	}
	if got := upperSnake("2X"); got != "V_2X" {
		t.Errorf("upperSnake(2X) = %q", got)
	}
}

// TestEmitRemovesStaleFiles checks that Emit deletes generated files it no longer
// produces and leaves hand-written files alone.
func TestEmitRemovesStaleFiles(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "capabilities", "gone.py")
	hand := filepath.Join(dir, "notes.py")
	_ = os.MkdirAll(filepath.Dir(stale), 0o755)
	_ = os.WriteFile(stale, []byte(headerLine+"x = 1\n"), 0o644)
	_ = os.WriteFile(hand, []byte("# mine\n"), 0o644)
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	if err := Emit(doc, emit.Options{OutDir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale generated file was not removed")
	}
	if _, err := os.Stat(hand); err != nil {
		t.Errorf("hand-written file was removed: %v", err)
	}
}

func python(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Skip("python not found")
	return ""
}

// TestCompiles byte-compiles the fixture output and, when present, the output for the
// real contract IR (../../../_contract/portos.ir.json).
func TestCompiles(t *testing.T) {
	py := python(t)
	irs := []string{filepath.Join("testdata", "fixture.ir.json")}
	real := filepath.Join("..", "..", "..", "_contract", "portos.ir.json")
	if _, err := os.Stat(real); err == nil {
		irs = append(irs, real)
	}
	for _, p := range irs {
		dir := t.TempDir()
		if err := Emit(loadIR(t, p), emit.Options{OutDir: dir}); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		out, err := exec.Command(py, "-m", "compileall", "-q", dir).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: compileall failed: %v\n%s", p, err, out)
		}
	}
}
