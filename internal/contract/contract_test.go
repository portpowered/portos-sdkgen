package contract

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func tarball(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func integrity(b []byte) string {
	sum := sha512.Sum512(b)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

// registry serves one version under its own name and the dist-tag "next".
func registry(t *testing.T, version string, tgz []byte, integ string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + Package + "/" + version, "/" + Package + "/next":
			m := map[string]any{"version": version, "dist": map[string]string{
				"tarball": srv.URL + "/tarball.tgz", "integrity": integ,
			}}
			_ = json.NewEncoder(w).Encode(m)
		case "/tarball.tgz":
			_, _ = w.Write(tgz)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchResolvesTagAndExtractsContract(t *testing.T) {
	tgz := tarball(t, map[string]string{
		"package/package.json":  `{}`,
		OpenAPIPath:             `{"openapi":"3.0.3"}`,
		CapabilitiesPath:        `{"interfaces":[]}`,
		"package/docs/extra.md": "x",
	})
	srv := registry(t, "0.5.28", tgz, integrity(tgz))
	f := Fetcher{Registry: srv.URL, Client: srv.Client()}

	v, err := f.Resolve(context.Background(), "next")
	if err != nil || v != "0.5.28" {
		t.Fatalf("Resolve(next) = %q, %v", v, err)
	}
	rel, err := f.Fetch(context.Background(), "next")
	if err != nil {
		t.Fatal(err)
	}
	if rel.Version != "0.5.28" || string(rel.OpenAPI) != `{"openapi":"3.0.3"}` || string(rel.Capabilities) != `{"interfaces":[]}` {
		t.Fatalf("Fetch = %+v", rel)
	}
}

func TestFetchRejectsIntegrityMismatchAndMissingFiles(t *testing.T) {
	good := tarball(t, map[string]string{OpenAPIPath: "{}", CapabilitiesPath: "{}"})
	other := tarball(t, map[string]string{OpenAPIPath: "{}"})

	srv := registry(t, "1.0.0", good, integrity(other))
	_, err := Fetcher{Registry: srv.URL, Client: srv.Client()}.Fetch(context.Background(), "1.0.0")
	if err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("mismatch: err = %v", err)
	}

	srv = registry(t, "1.0.0", other, integrity(other))
	_, err = Fetcher{Registry: srv.URL, Client: srv.Client()}.Fetch(context.Background(), "1.0.0")
	if err == nil || !strings.Contains(err.Error(), "no "+CapabilitiesPath) {
		t.Fatalf("missing file: err = %v", err)
	}

	_, err = Fetcher{Registry: srv.URL, Client: srv.Client()}.Fetch(context.Background(), "9.9.9")
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("unknown version: err = %v", err)
	}
}

func TestConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "contract.json")
	in := &Config{ReferenceData: "0.5.28", Sdkgen: "v0.1.0"}
	if err := WriteConfig(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := ReadConfig(path)
	if err != nil || *out != *in {
		t.Fatalf("ReadConfig = %+v, %v", out, err)
	}
	if err := WriteConfig(path, &Config{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadConfig(path); err == nil {
		t.Fatal("empty referenceData accepted")
	}
}

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"0.5.28", "0.5.27", true},
		{"0.5.27", "0.5.28", false},
		{"0.5.28", "0.5.28", false},
		{"0.10.0", "0.9.9", true},
		{"1.0.0", "1.0.0-rc.1", true},
		{"1.0.0-rc.2", "1.0.0-rc.1", true},
		{"1.0.0-rc.10", "1.0.0-rc.9", true},
		{"1.0.0-rc.1", "1.0.0-beta", true},
		{"0.5.28+build.1", "0.5.28", false},
	}
	for _, c := range cases {
		got, err := Newer(c.a, c.b)
		if err != nil || got != c.want {
			t.Errorf("Newer(%q, %q) = %v, %v; want %v", c.a, c.b, got, err, c.want)
		}
	}
	if _, err := Newer("0.5", "0.5.0"); err == nil {
		t.Error("Newer accepted 0.5")
	}
}
