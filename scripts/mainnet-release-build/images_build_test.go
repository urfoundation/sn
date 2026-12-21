// Exercise parent custody, offline authority and failure retention without Docker.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// encoding/json accepts case-folded field aliases, so exact-key duplicates alone
// do not establish an unambiguous config boundary. Unicode aliases fail too.
func TestImageJsonRejectsCaseAliasKeys(t *testing.T) {
	for _, raw := range []string{`{"schema":"first","Schema":"second"}`, `{"candidate_manifest":{"path":"first","PATH":"second"}}`, `{"schema":"first","ſchema":"second"}`} {
		var config packageImageConfig
		if err := decodeImageJson([]byte(raw), &config, true); err == nil || !strings.Contains(err.Error(), "duplicate JSON member") {
			t.Fatalf("accepted configuration alias: %s: %v", raw, err)
		}
		if err := validateBuildJsonKeys([]byte(raw), true); err == nil {
			t.Fatalf("source-build config also accepted alias: %s", raw)
		}
	}
}

// Parent fixtures preserve the full census while using only synthetic identities.
func imageTestParent(t *testing.T) (toolPin, buildManifest) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "candidate")
	parent := buildFixtureManifest()
	parent.Schema, parent.CandidateId, parent.Platform, parent.SourceDateEpoch = buildSchema, "synthetic-candidate", "linux/amd64", 1
	for i := range parent.Artifacts {
		artifact := &parent.Artifacts[i]
		var raw []byte
		if artifact.Kind == "binary" {
			raw = []byte("synthetic binary " + artifact.Id)
		} else if artifact.Kind == "image-input" {
			name := strings.TrimPrefix(artifact.Id, "image-")
			if strings.HasSuffix(name, "-binary") {
				name = strings.TrimSuffix(name, "-binary")
				artifact.Path = "contexts/" + name + "/build/linux/amd64/" + name
				raw = []byte("synthetic binary server-" + name)
			} else {
				raw = []byte("FROM synthetic.example/runtime\n")
			}
		} else {
			continue
		}
		artifact.Sha256, artifact.Bytes = buildFixtureDigest(string(raw)), int64(len(raw))
		path := filepath.Join(root, artifact.Path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for i := range parent.Images {
		image := &parent.Images[i]
		name := strings.TrimPrefix(image.Id, "server-")
		image.ContextPath, image.ContainerBinary = "contexts/"+name, "/usr/local/sbin/bringyour-"+name
		for _, artifact := range parent.Artifacts {
			if artifact.Id == image.Id {
				image.BinarySha256 = artifact.Sha256
			}
			if artifact.Id == "image-"+name+"-dockerfile" {
				image.DockerfileSha256 = artifact.Sha256
			}
		}
	}
	if err := sealBuildManifest(&parent); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "manifest.json")
	if err := writeBuildJson(path, parent); err != nil {
		t.Fatal(err)
	}
	artifact, err := buildFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return toolPin{Path: path, Sha256: artifact.Sha256}, parent
}

// Both the supplied file pin and the original domain-separated seal must hold.
func TestImageBuildRejectsParentPinAndSealSubstitution(t *testing.T) {
	pin, _ := imageTestParent(t)
	if _, _, err := readImageParent(pin); err != nil {
		t.Fatal(err)
	}
	wrong := pin
	wrong.Sha256 = buildFixtureDigest("other parent")
	if _, _, err := readImageParent(wrong); err == nil {
		t.Fatal("accepted wrong external parent pin")
	}
	raw, err := os.ReadFile(pin.Path)
	if err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.Replace(string(raw), "synthetic-candidate", "changed-candidate", 1))
	if err := os.WriteFile(pin.Path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	pin.Sha256 = buildFixtureDigest(string(raw))
	if _, _, err := readImageParent(pin); err == nil || !strings.Contains(err.Error(), "content seal") {
		t.Fatalf("accepted resealed file with stale parent content seal: %v", err)
	}
}

// Every prepared image input is rehashed before any image build starts.
func TestImageBuildChecksAllSevenPreparedInputs(t *testing.T) {
	for _, role := range releaseRoles() {
		if !role.Image {
			continue
		}
		pin, parent := imageTestParent(t)
		root := filepath.Dir(pin.Path)
		if err := verifyImageInputs(root, parent); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, "contexts", strings.TrimPrefix(role.Id, "server-"), "Dockerfile")
		if err := os.WriteFile(path, []byte("changed synthetic recipe"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := verifyImageInputs(root, parent); err == nil {
			t.Fatalf("accepted mutated %s input", role.Id)
		}
	}
}

// Files reached through a directory alias must not impersonate frozen artifacts.
func TestImageBuildRejectsSymlinkedContextDirectory(t *testing.T) {
	pin, parent := imageTestParent(t)
	root := filepath.Dir(pin.Path)
	path := filepath.Join(root, "contexts", "api")
	other := filepath.Join(root, "moved-context")
	if err := os.Rename(path, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	if err := verifyImageInputs(root, parent); err == nil || !strings.Contains(err.Error(), "physical") {
		t.Fatalf("accepted aliased input: %v", err)
	}
}

// Commands run with no inherited daemon, frontend, proxy or credentials.
func TestImageBuildEnvironmentStaysOffline(t *testing.T) {
	for key, value := range map[string]string{"DOCKER_HOST": "tcp://daemon.example:2376", "BUILDX_BUILDER": "remote", "DOCKER_CONFIG": "/synthetic/credentials", "HTTP_PROXY": "https://proxy.example", "EXPERIMENTAL_BUILDKIT_SOURCE_POLICY": "/synthetic/allow.json", "LD_PRELOAD": "/synthetic/inject.so"} {
		t.Setenv(key, value)
	}
	config := imageBuildConfig{Output: "/synthetic/output", DockerSocket: "/synthetic/daemon.sock"}
	environment := imageBuildEnvironment(config)
	values := map[string]string{}
	for _, entry := range environment {
		key, value, _ := strings.Cut(entry, "=")
		if _, ok := values[key]; ok {
			t.Fatalf("duplicate environment %s", key)
		}
		values[key] = value
	}
	if values["DOCKER_HOST"] != "unix:///synthetic/daemon.sock" || values["BUILDX_BUILDER"] != "default" || values["DOCKER_CONFIG"] != "/synthetic/output/docker-config" || values["EXPERIMENTAL_BUILDKIT_SOURCE_POLICY"] != "/synthetic/output/inputs/source-policy.json" {
		t.Fatal("ambient Docker authority survived")
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "LD_PRELOAD", "DOCKER_CONTEXT", "BUILDKIT_HOST"} {
		if _, ok := values[key]; ok {
			t.Fatalf("ambient %s survived", key)
		}
	}
}

// A real child that exits nonzero leaves its command and exit behind, and the
// same command id cannot run again over that evidence.
func TestBuildCommandFailureRetainsCommandAndExit(t *testing.T) {
	output := t.TempDir()
	if err := os.Mkdir(filepath.Join(output, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	tool, err := exec.LookPath("false")
	if err != nil {
		t.Fatal(err)
	}
	tool, err = filepath.EvalSymlinks(tool)
	if err != nil {
		t.Fatal(err)
	}
	if err := runBuildCommand(t.Context(), output, "buildx-version", output, tool, []string{"PATH=/usr/bin:/bin"}, "version"); err == nil {
		t.Fatal("accepted failed builder")
	}
	exit, err := os.ReadFile(filepath.Join(output, "logs/buildx-version.exit"))
	if err != nil || string(exit) != "1\n" {
		t.Fatalf("missing failed command exit: %q %v", exit, err)
	}
	if _, err := os.Stat(filepath.Join(output, "logs/buildx-version.command.json")); err != nil {
		t.Fatal(err)
	}
	if err := runBuildCommand(t.Context(), output, "buildx-version", output, tool, []string{"PATH=/usr/bin:/bin"}, "version"); err == nil {
		t.Fatal("failed evidence overwritten")
	}
	if exit, err := os.ReadFile(filepath.Join(output, "logs/buildx-version.exit")); err != nil || string(exit) != "1\n" {
		t.Fatalf("retained exit changed: %q %v", exit, err)
	}
}
