package claudeimage

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func registryServer(t *testing.T, status int, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/@anthropic-ai/claude-code-linux-arm64/2.1.3" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	old := registryURL
	registryURL = srv.URL + "/"
	t.Cleanup(func() { registryURL = old })
}

const goodTarball = "https://registry.npmjs.org/@anthropic-ai/claude-code-linux-arm64/-/claude-code-linux-arm64-2.1.3.tgz"

func TestRegistryIntegrityReturnsThePublishedSHA512(t *testing.T) {
	sum := sha512.Sum512([]byte("synthetic tarball"))
	registryServer(t, 200, `{"version":"2.1.3","dist":{"integrity":"sha512-`+base64.StdEncoding.EncodeToString(sum[:])+`","tarball":"`+goodTarball+`"}}`)
	got, err := RegistryIntegrity(context.Background(), "2.1.3", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if got != hex.EncodeToString(sum[:]) || !validSHA512(got) {
		t.Fatalf("integrity = %q", got)
	}
}

func TestRegistryIntegrityRefusesAnythingButOneMatchingSHA512(t *testing.T) {
	good := base64.StdEncoding.EncodeToString(make([]byte, 64))
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"missing version":  {404, `{}`},
		"other version":    {200, `{"version":"2.1.4","dist":{"integrity":"sha512-` + good + `","tarball":"` + goodTarball + `"}}`},
		"other tarball":    {200, `{"version":"2.1.3","dist":{"integrity":"sha512-` + good + `","tarball":"https://evil.example/claude.tgz"}}`},
		"sha1 only":        {200, `{"version":"2.1.3","dist":{"integrity":"sha1-AAAA","tarball":"` + goodTarball + `"}}`},
		"two hashes":       {200, `{"version":"2.1.3","dist":{"integrity":"sha512-` + good + ` sha512-` + good + `","tarball":"` + goodTarball + `"}}`},
		"short digest":     {200, `{"version":"2.1.3","dist":{"integrity":"sha512-AAAA","tarball":"` + goodTarball + `"}}`},
		"not json":         {200, `<html>`},
		"oversized answer": {200, `{"version":"2.1.3","pad":"` + strings.Repeat("x", registryMetadataLimit) + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			registryServer(t, tc.status, tc.body)
			if got, err := RegistryIntegrity(context.Background(), "2.1.3", "arm64"); err == nil {
				t.Fatalf("accepted %q", got)
			}
		})
	}
}

func TestRegistryIntegrityValidatesBeforeAsking(t *testing.T) {
	registryServer(t, 500, "")
	for _, tc := range [][2]string{{"latest", "arm64"}, {"2.1.3/../x", "arm64"}, {"2.1.3", "riscv64"}} {
		if _, err := RegistryIntegrity(context.Background(), tc[0], tc[1]); err == nil {
			t.Errorf("accepted %q", tc)
		}
	}
}
