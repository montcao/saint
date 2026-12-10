package claudeimage

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// registryURL is the npm registry the image recipe downloads from. A test
// points it at a local server.
var registryURL = "https://registry.npmjs.org/"

// registryMetadataLimit bounds one version's metadata document.
const registryMetadataLimit = 1 << 20

// npmArch is the architecture name in the native package's name.
func npmArch(arch string) (string, error) {
	switch arch {
	case "arm64":
		return "arm64", nil
	case "amd64":
		return "x64", nil
	}
	return "", errors.New("unsupported Linux guest architecture")
}

// RegistryIntegrity asks the npm registry for the sha512 it publishes for the
// native Claude package of one exact version and architecture, and returns it
// as hex. The image build refuses a download that does not match it.
//
// No checksum for Claude lives in the repository, because the version follows
// the host's installed CLI. This pins the guest to the same artifact the
// registry serves for that version, which is the source the host's own install
// trusted; it is not a fixed artifact reviewed in advance.
func RegistryIntegrity(ctx context.Context, version, arch string) (string, error) {
	if !ValidVersion(version) {
		return "", errors.New("invalid Claude version")
	}
	a, err := npmArch(arch)
	if err != nil {
		return "", err
	}
	pkg := "claude-code-linux-" + a
	bounded, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(bounded, http.MethodGet, registryURL+"@anthropic-ai/"+pkg+"/"+version, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("npm registry unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("npm registry has no %s %s (HTTP %d)", pkg, version, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, registryMetadataLimit+1))
	if err != nil {
		return "", fmt.Errorf("read npm registry metadata: %w", err)
	}
	if len(raw) > registryMetadataLimit {
		return "", errors.New("npm registry metadata is larger than expected")
	}
	var meta struct {
		Version string `json:"version"`
		Dist    struct {
			Integrity string `json:"integrity"`
			Tarball   string `json:"tarball"`
		} `json:"dist"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return "", errors.New("npm registry metadata is not valid JSON")
	}
	if meta.Version != version {
		return "", errors.New("npm registry answered for a different version")
	}
	// The recipe downloads this exact address; metadata naming another one
	// describes a different file.
	want := "https://registry.npmjs.org/@anthropic-ai/" + pkg + "/-/" + pkg + "-" + version + ".tgz"
	if meta.Dist.Tarball != want {
		return "", errors.New("npm registry names an unexpected tarball for this version")
	}
	return parseSHA512(meta.Dist.Integrity)
}

// parseSHA512 accepts exactly one sha512 in subresource-integrity form.
func parseSHA512(sri string) (string, error) {
	digest, ok := strings.CutPrefix(sri, "sha512-")
	if !ok || strings.ContainsAny(digest, " \t\n") {
		return "", errors.New("npm registry publishes no single sha512 for this version")
	}
	sum, err := base64.StdEncoding.DecodeString(digest)
	if err != nil || len(sum) != 64 {
		return "", errors.New("npm registry sha512 is malformed")
	}
	return hex.EncodeToString(sum), nil
}

func validSHA512(s string) bool {
	if len(s) != 128 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && strings.ToLower(s) == s
}
