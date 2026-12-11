// Package contract fetches a release of the published contract package, @portpowered/reference-data,
// from the npm registry, and reads and writes the contract.json file each SDK repo uses to record
// which contract release (and which portos-sdkgen) its generated code came from.
package contract

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Package is the npm package that carries the contract.
const Package = "@portpowered/reference-data"

// DefaultRegistry is the public npm registry.
const DefaultRegistry = "https://registry.npmjs.org"

// The contract files inside the package tarball.
const (
	OpenAPIPath      = "package/generated/openapi/openapi.json"
	CapabilitiesPath = "package/generated/capabilities/capabilities.json"
)

// maxFile bounds each extracted contract file (the real ones are a few MB).
const maxFile = 64 << 20

// Release is one contract release: its exact version and its two contract files.
type Release struct {
	Version      string
	OpenAPI      []byte
	Capabilities []byte
}

// Fetcher downloads contract releases from an npm registry.
type Fetcher struct {
	Registry string       // DefaultRegistry when empty
	Client   *http.Client // http.DefaultClient when nil
}

type manifest struct {
	Version string `json:"version"`
	Dist    struct {
		Tarball   string `json:"tarball"`
		Integrity string `json:"integrity"`
	} `json:"dist"`
}

func (f Fetcher) client() *http.Client {
	if f.Client != nil {
		return f.Client
	}
	return http.DefaultClient
}

func (f Fetcher) get(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := f.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

// Resolve returns the exact version a version or dist-tag (for example "next") names.
func (f Fetcher) Resolve(ctx context.Context, versionOrTag string) (string, error) {
	m, err := f.manifest(ctx, versionOrTag)
	if err != nil {
		return "", err
	}
	return m.Version, nil
}

func (f Fetcher) manifest(ctx context.Context, versionOrTag string) (*manifest, error) {
	if versionOrTag == "" {
		return nil, errors.New("contract: empty version")
	}
	registry := f.Registry
	if registry == "" {
		registry = DefaultRegistry
	}
	body, err := f.get(ctx, strings.TrimRight(registry, "/")+"/"+Package+"/"+url.PathEscape(versionOrTag))
	if err != nil {
		return nil, fmt.Errorf("contract %s@%s: %w", Package, versionOrTag, err)
	}
	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("contract %s@%s: manifest: %w", Package, versionOrTag, err)
	}
	if m.Version == "" || m.Dist.Tarball == "" {
		return nil, fmt.Errorf("contract %s@%s: manifest has no version or tarball", Package, versionOrTag)
	}
	return &m, nil
}

// Fetch downloads the release a version or dist-tag names, checks the tarball against the
// registry's sha512 integrity, and returns the two contract files.
func (f Fetcher) Fetch(ctx context.Context, versionOrTag string) (*Release, error) {
	m, err := f.manifest(ctx, versionOrTag)
	if err != nil {
		return nil, err
	}
	tgz, err := f.get(ctx, m.Dist.Tarball)
	if err != nil {
		return nil, fmt.Errorf("contract %s@%s: %w", Package, m.Version, err)
	}
	if err := checkIntegrity(tgz, m.Dist.Integrity); err != nil {
		return nil, fmt.Errorf("contract %s@%s: %w", Package, m.Version, err)
	}
	files, err := extract(tgz, OpenAPIPath, CapabilitiesPath)
	if err != nil {
		return nil, fmt.Errorf("contract %s@%s: %w", Package, m.Version, err)
	}
	return &Release{Version: m.Version, OpenAPI: files[OpenAPIPath], Capabilities: files[CapabilitiesPath]}, nil
}

func checkIntegrity(b []byte, integrity string) error {
	for _, entry := range strings.Fields(integrity) {
		algo, digest, ok := strings.Cut(entry, "-")
		if !ok || algo != "sha512" {
			continue
		}
		want, err := base64.StdEncoding.DecodeString(digest)
		if err != nil {
			return fmt.Errorf("integrity %q: %w", entry, err)
		}
		got := sha512.Sum512(b)
		if !bytes.Equal(got[:], want) {
			return errors.New("tarball does not match the registry's sha512 integrity")
		}
		return nil
	}
	return fmt.Errorf("no sha512 integrity in %q", integrity)
}

func extract(tgz []byte, names ...string) (map[string][]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	out := map[string][]byte{}
	tr := tar.NewReader(zr)
	for len(out) < len(want) {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if !want[h.Name] || h.Typeflag != tar.TypeReg {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(tr, maxFile+1))
		if err != nil {
			return nil, err
		}
		if len(b) > maxFile {
			return nil, fmt.Errorf("%s is larger than %d bytes", h.Name, maxFile)
		}
		out[h.Name] = b
	}
	for _, n := range names {
		if _, ok := out[n]; !ok {
			return nil, fmt.Errorf("tarball has no %s", n)
		}
	}
	return out, nil
}

// Config is an SDK repo's contract.json: the contract release its generated code came from and
// the portos-sdkgen version (module version or commit) that generated it.
type Config struct {
	ReferenceData string `json:"referenceData"`
	Sdkgen        string `json:"sdkgen"`
}

// ReadConfig reads a contract.json file.
func ReadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.ReferenceData == "" {
		return nil, fmt.Errorf("%s: referenceData is empty", path)
	}
	return &c, nil
}

// WriteConfig writes a contract.json file (two-space indent, trailing newline).
func WriteConfig(path string, c *Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// Newer reports whether semantic version a is greater than b. Build metadata is ignored;
// a version with a pre-release is lower than the same version without one.
func Newer(a, b string) (bool, error) {
	c, err := compare(a, b)
	return c > 0, err
}

type semver struct {
	core [3]int
	pre  []string
}

func parse(v string) (semver, error) {
	var s semver
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "+")
	core, pre, hasPre := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return s, fmt.Errorf("version %q is not MAJOR.MINOR.PATCH", v)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return s, fmt.Errorf("version %q: bad number %q", v, p)
		}
		s.core[i] = n
	}
	if hasPre {
		s.pre = strings.Split(pre, ".")
	}
	return s, nil
}

func compare(a, b string) (int, error) {
	x, err := parse(a)
	if err != nil {
		return 0, err
	}
	y, err := parse(b)
	if err != nil {
		return 0, err
	}
	for i := range x.core {
		if x.core[i] != y.core[i] {
			return cmpInt(x.core[i], y.core[i]), nil
		}
	}
	switch {
	case len(x.pre) == 0 && len(y.pre) == 0:
		return 0, nil
	case len(x.pre) == 0:
		return 1, nil
	case len(y.pre) == 0:
		return -1, nil
	}
	for i := 0; i < len(x.pre) && i < len(y.pre); i++ {
		if c := comparePre(x.pre[i], y.pre[i]); c != 0 {
			return c, nil
		}
	}
	return cmpInt(len(x.pre), len(y.pre)), nil
}

func comparePre(a, b string) int {
	na, errA := strconv.Atoi(a)
	nb, errB := strconv.Atoi(b)
	switch {
	case errA == nil && errB == nil:
		return cmpInt(na, nb)
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	}
	return strings.Compare(a, b)
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
