// Helpers every image mode shares: the parent manifest's pin and seal, its
// prepared image inputs, the shared build fields and an offline environment.
// The scratch-image supplement left with the competition worker on 2026-12-21.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const imageSourcePolicy = `{"rules":[{"action":"DENY","selector":{"identifier":"docker-image://*"}},{"action":"DENY","selector":{"identifier":"http://*"}},{"action":"DENY","selector":{"identifier":"https://*"}},{"action":"DENY","selector":{"identifier":"git://*"}},{"action":"DENY","selector":{"identifier":"ssh://*"}}]}`

// The fields every image build shares: only a pinned local executable and a
// Unix socket can build, into a fresh output disjoint from the parent.
type imageBuildConfig struct {
	CandidateManifest toolPin
	Output            string
	Buildx            toolPin
	DockerSocket      string
}

// Strict JSON is shared by the new config, parent manifest and OCI metadata.
func decodeImageJson(raw []byte, target any, strict bool) error {
	if err := validateBuildJsonKeys(raw, strict); err != nil {
		return err
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	if strict {
		decoder.DisallowUnknownFields()
	}
	return decoder.Decode(target)
}

// Existing physical paths may contain neither lexical aliases nor symlinks.
func physicalImagePath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("image path must be canonical absolute")
	}
	physical, err := filepath.EvalSymlinks(path)
	if err != nil || physical != path {
		return errors.New("image path must be physical and existing")
	}
	return nil
}

// New output must be disjoint from the immutable parent candidate, in both directions.
func (self imageBuildConfig) validate() error {
	for _, path := range []string{self.CandidateManifest.Path, self.Buildx.Path, self.DockerSocket, filepath.Dir(self.Output)} {
		if err := physicalImagePath(path); err != nil {
			return err
		}
	}
	if !filepath.IsAbs(self.Output) || filepath.Clean(self.Output) != self.Output {
		return errors.New("image output must be canonical absolute")
	}
	parent := filepath.Dir(self.CandidateManifest.Path)
	for _, pair := range [][2]string{{parent, self.Output}, {self.Output, parent}} {
		relative, err := filepath.Rel(pair[0], pair[1])
		if err != nil || relative == "." || filepath.IsLocal(relative) {
			return errors.New("image output must be disjoint from parent candidate")
		}
	}
	info, err := os.Lstat(self.DockerSocket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return errors.New("local Docker Unix socket required")
	}
	return verifyBuildTool(self.Buildx)
}

// No inherited credentials, proxy, remote builder or Docker configuration survive.
func imageBuildEnvironment(config imageBuildConfig) []string {
	return []string{"PATH=/usr/bin:/bin", "HOME=" + filepath.Join(config.Output, "home"), "TMPDIR=" + filepath.Join(config.Output, "tmp"), "DOCKER_CONFIG=" + filepath.Join(config.Output, "docker-config"), "BUILDX_CONFIG=" + filepath.Join(config.Output, "buildx-config"), "DOCKER_HOST=unix://" + config.DockerSocket, "BUILDX_BUILDER=default", "BUILDX_METADATA_PROVENANCE=disabled", "EXPERIMENTAL_BUILDKIT_SOURCE_POLICY=" + filepath.Join(config.Output, "inputs/source-policy.json")}
}

// Check the external file pin and original domain-separated seal independently.
func readImageParent(pin toolPin) (buildManifest, []byte, error) {
	var parent buildManifest
	if err := physicalImagePath(pin.Path); err != nil {
		return parent, nil, err
	}
	raw, err := readBuildInput(pin.Path, 16*1024*1024)
	if err != nil {
		return parent, nil, err
	}
	hash := sha256.Sum256(raw)
	if pin.Sha256 != "sha256:"+hex.EncodeToString(hash[:]) {
		return parent, nil, errors.New("parent manifest file pin differs")
	}
	if err := decodeImageJson(raw, &parent, true); err != nil {
		return parent, nil, err
	}
	wanted := parent.ContentHash
	if parent.Schema != buildSchema || parent.Platform != "linux/amd64" || parent.SourceDateEpoch <= 0 {
		return parent, nil, errors.New("parent composition identity or platform differs")
	}
	if err := sealBuildManifest(&parent); err != nil {
		return parent, nil, err
	}
	if wanted != parent.ContentHash {
		return parent, nil, errors.New("parent composition content seal differs")
	}
	return parent, raw, nil
}

// All seven image inputs are rehashed against the parent before any build.
func verifyImageInputs(directory string, parent buildManifest) error {
	artifactKVs := map[string]buildArtifact{}
	for _, artifact := range parent.Artifacts {
		artifactKVs[artifact.Id] = artifact
	}
	for _, image := range parent.Images {
		name := strings.TrimPrefix(image.Id, "server-")
		contextPath := "contexts/" + name
		if image.ContextPath != contextPath || image.ContainerBinary != "/usr/local/sbin/bringyour-"+name {
			return errors.New("parent image context or container path differs")
		}
		for _, expected := range []struct{ id, path, kind string }{{image.Id, "binaries/" + image.Id, "binary"}, {"image-" + name + "-binary", contextPath + "/build/linux/amd64/" + name, "image-input"}, {"image-" + name + "-dockerfile", contextPath + "/Dockerfile", "image-input"}} {
			artifact, ok := artifactKVs[expected.id]
			if !ok || artifact.Path != expected.path || artifact.Kind != expected.kind {
				return errors.New("parent image input path or kind differs")
			}
			path := filepath.Join(directory, artifact.Path)
			if err := physicalImagePath(path); err != nil {
				return err
			}
			actual, err := buildFile(path)
			if err != nil || actual.Sha256 != artifact.Sha256 || actual.Bytes != artifact.Bytes {
				return fmt.Errorf("parent image input differs: %s", expected.id)
			}
		}
		if artifactKVs[image.Id].Bytes != artifactKVs["image-"+name+"-binary"].Bytes {
			return errors.New("parent image binary lengths differ")
		}
	}
	return nil
}
