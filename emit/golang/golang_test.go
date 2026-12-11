package golang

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

var update = flag.Bool("update", false, "rewrite the golden files")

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

func TestGolden(t *testing.T) {
	doc := loadIR(t, filepath.Join("testdata", "fixture.ir.json"))
	files, err := Render(doc, emit.Options{})
	if err != nil {
		t.Fatal(err)
	}
	again, err := Render(doc, emit.Options{})
	if err != nil {
		t.Fatal(err)
	}
	goldenDir := filepath.Join("testdata", "golden")
	if *update {
		if err := os.RemoveAll(goldenDir); err != nil {
			t.Fatal(err)
		}
	}
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		got := files[n]
		if string(again[n]) != string(got) {
			t.Errorf("%s: output is not deterministic", n)
		}
		if !strings.HasPrefix(string(got), "// "+emit.Header+"\n") {
			t.Errorf("%s: missing header", n)
		}
		p := filepath.Join(goldenDir, filepath.FromSlash(n)+".golden")
		if *update {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, got, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("%s: %v (run go test -update)", n, err)
			continue
		}
		if string(want) != string(got) {
			t.Errorf("%s differs from %s (run go test -update and review the diff)", n, p)
		}
	}
	if !*update {
		var goldens int
		_ = filepath.WalkDir(goldenDir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				goldens++
			}
			return nil
		})
		if goldens != len(files) {
			t.Errorf("%d golden files, %d generated files (run go test -update)", goldens, len(files))
		}
	}
}

func TestMethodNames(t *testing.T) {
	cases := []struct{ group, op, want string }{
		{"endpoints", "enumerateEndpoints", "Enumerate"},
		{"endpoints", "endpointQuery", "Query"},
		{"endpointGroups", "addEndpointGroupMembers", "AddMembers"},
		{"endpointGroups", "endpointGroupsManage", "Manage"},
		{"endpointSimulators", "upsertSimulator", "Upsert"},
		{"messages", "sendMessage", "Send"},
		{"tokens", "revokeOAuthGrant", "RevokeOAuthGrant"},
		{"infrastructure", "ping", "Ping"},
		{"oauthFlows", "getJWKS", "GetJWKS"},
		{"oauthFlows", "getMCPOAuthProtectedResourceMetadata", "GetMCPOAuthProtectedResourceMetadata"},
	}
	for _, c := range cases {
		if got := shortMethodName(c.group, c.op); got != c.want {
			t.Errorf("shortMethodName(%q, %q) = %q, want %q", c.group, c.op, got, c.want)
		}
	}
	got := methodNames("endpoints", []string{"getEndpoint", "getEndpoints"})
	if got["getEndpoint"] != "GetEndpoint" || got["getEndpoints"] != "GetEndpoints" {
		t.Errorf("collision fallback: %v", got)
	}
	for in, want := range map[string]string{"ownerId": "OwnerID", "auth-token": "AuthToken", "created_at": "CreatedAt", "OAUTH_TOKEN": "OAuthToken", "pm2-5": "Pm25", "2fa": "X2fa"} {
		if got := pascal(in); got != want {
			t.Errorf("pascal(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestCompiles emits the fixture (and the real contract IR when present) into a throwaway module
// and runs go vet on it.
func TestCompiles(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	irs := map[string]string{"fixture": filepath.Join("testdata", "fixture.ir.json")}
	real := filepath.Join("..", "..", "..", "_contract", "portos.ir.json")
	if _, err := os.Stat(real); err == nil {
		irs["contract"] = real
	}
	for name, path := range irs {
		t.Run(name, func(t *testing.T) {
			doc := loadIR(t, path)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/portpowered/portos-go\n\ngo 1.24\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := Emit(doc, emit.Options{OutDir: filepath.Join(dir, "generated")}); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(goBin, "vet", "./...")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go vet: %v\n%s", err, out)
			}
		})
	}
}
