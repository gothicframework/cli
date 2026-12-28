package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/build"
	"github.com/docker/docker/api/types/image"
)

// mockDockerClient implements dockerClientIface for tests.
type mockDockerClient struct {
	pingErr error

	// build
	buildContext []byte // captured tar bytes
	buildBody    string // JSON stream returned by ImageBuild
	buildErr     error

	tagErr   error
	pushBody string
	pushErr  error
}

func (m *mockDockerClient) Ping(ctx context.Context) (types.Ping, error) {
	return types.Ping{}, m.pingErr
}

func (m *mockDockerClient) ImageBuild(ctx context.Context, buildContext io.Reader, _ build.ImageBuildOptions) (build.ImageBuildResponse, error) {
	if m.buildErr != nil {
		return build.ImageBuildResponse{}, m.buildErr
	}
	m.buildContext, _ = io.ReadAll(buildContext)
	body := m.buildBody
	if body == "" {
		body = `{"stream":"ok"}`
	}
	return build.ImageBuildResponse{Body: io.NopCloser(bytes.NewBufferString(body))}, nil
}

func (m *mockDockerClient) ImageTag(ctx context.Context, source, target string) error {
	return m.tagErr
}

func (m *mockDockerClient) ImagePush(ctx context.Context, ref string, _ image.PushOptions) (io.ReadCloser, error) {
	if m.pushErr != nil {
		return nil, m.pushErr
	}
	return io.NopCloser(bytes.NewBufferString(m.pushBody)), nil
}

func (m *mockDockerClient) Close() error { return nil }

// tarEntry returns the bytes of the named entry in a tar archive, or nil.
func tarEntry(t *testing.T, archive []byte, name string) []byte {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(archive))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			t.Fatalf("tar read: %v", err)
		}
		if hdr.Name == name {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatalf("read entry: %v", err)
			}
			return b
		}
	}
}

func TestBuildImageUsesEmbeddedDockerfileWhenPathEmpty(t *testing.T) {
	want, err := DockerfileFS.ReadFile("embedded/aws/Dockerfile")
	if err != nil {
		t.Fatalf("read embedded Dockerfile: %v", err)
	}

	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	m := &mockDockerClient{}
	e := &DockerEngine{cli: m}
	if err := e.BuildImage(context.Background(), projectRoot, "", "img", "tag", "aws"); err != nil {
		t.Fatalf("BuildImage: %v", err)
	}
	got := tarEntry(t, m.buildContext, "Dockerfile")
	if !bytes.Equal(got, want) {
		t.Errorf("injected Dockerfile does not match the embedded aws Dockerfile")
	}
}

func TestBuildImageUsesCustomDockerfileWhenPathSet(t *testing.T) {
	projectRoot := t.TempDir()
	custom := filepath.Join(t.TempDir(), "Dockerfile.custom")
	want := []byte("FROM scratch\nLABEL custom=yes\n")
	if err := os.WriteFile(custom, want, 0o644); err != nil {
		t.Fatalf("write custom: %v", err)
	}

	m := &mockDockerClient{}
	e := &DockerEngine{cli: m}
	if err := e.BuildImage(context.Background(), projectRoot, custom, "img", "tag", "aws"); err != nil {
		t.Fatalf("BuildImage: %v", err)
	}
	got := tarEntry(t, m.buildContext, "Dockerfile")
	if !bytes.Equal(got, want) {
		t.Errorf("injected Dockerfile = %q, want custom file bytes %q", got, want)
	}
}

func TestBuildImageSurfacesStreamError(t *testing.T) {
	projectRoot := t.TempDir()
	m := &mockDockerClient{buildBody: `{"error":"push denied"}`}
	e := &DockerEngine{cli: m}
	err := e.BuildImage(context.Background(), projectRoot, "", "img", "tag", "aws")
	if err == nil {
		t.Fatal("expected stream error")
	}
	if err.Error() != "push denied" {
		t.Errorf("error = %q, want %q", err.Error(), "push denied")
	}
}

func TestCheckDaemonErrorMentionsNotRunning(t *testing.T) {
	m := &mockDockerClient{pingErr: errors.New("connection refused")}
	e := &DockerEngine{cli: m}
	err := e.CheckDaemon(context.Background())
	if err == nil {
		t.Fatal("expected error from CheckDaemon")
	}
	if !bytes.Contains([]byte(err.Error()), []byte("Docker daemon is not running")) {
		t.Errorf("error = %q, want it to contain 'Docker daemon is not running'", err.Error())
	}
}

func TestCheckDaemonSucceedsWhenReachable(t *testing.T) {
	e := &DockerEngine{cli: &mockDockerClient{}}
	if err := e.CheckDaemon(context.Background()); err != nil {
		t.Errorf("CheckDaemon: %v", err)
	}
}

func TestBuildTarContextExcludesSkipDirsAndFiles(t *testing.T) {
	projectRoot := t.TempDir()

	// Files that should be EXCLUDED.
	if err := os.WriteFile(filepath.Join(projectRoot, ".env"), []byte("SECRET=leak"), 0o644); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(projectRoot, ".gothic-cache"), 0o755); err != nil {
		t.Fatalf("mkdir .gothic-cache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, ".gothic-cache", "x"), []byte("cache-data"), 0o644); err != nil {
		t.Fatalf("write .gothic-cache/x: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "gothic_outputs.json"), []byte(`{"key":"value"}`), 0o644); err != nil {
		t.Fatalf("write gothic_outputs.json: %v", err)
	}

	// Files that SHOULD be included.
	if err := os.WriteFile(filepath.Join(projectRoot, "keep.go"), []byte("package main"), 0o644); err != nil {
		t.Fatalf("write keep.go: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(projectRoot, "public"), 0o755); err != nil {
		t.Fatalf("mkdir public: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "public", "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("write public/a.txt: %v", err)
	}

	injectedDockerfile := []byte("FROM scratch\n")
	buf, err := buildTarContext(projectRoot, injectedDockerfile)
	if err != nil {
		t.Fatalf("buildTarContext: %v", err)
	}
	tarBytes := buf.Bytes()

	// Files that must be present.
	if got := tarEntry(t, tarBytes, "keep.go"); got == nil {
		t.Error("expected keep.go to be in the tar archive")
	}
	if got := tarEntry(t, tarBytes, "public/a.txt"); got == nil {
		t.Error("expected public/a.txt to be in the tar archive")
	}

	// Injected Dockerfile must be present.
	dockerfileEntry := tarEntry(t, tarBytes, "Dockerfile")
	if dockerfileEntry == nil {
		t.Fatal("expected injected Dockerfile to be in the tar archive")
	}
	if !bytes.Equal(dockerfileEntry, injectedDockerfile) {
		t.Errorf("injected Dockerfile content mismatch: got %q, want %q", dockerfileEntry, injectedDockerfile)
	}

	// Files that must NOT be present.
	if got := tarEntry(t, tarBytes, ".env"); got != nil {
		t.Error("expected .env to be excluded from the tar archive")
	}
	if got := tarEntry(t, tarBytes, ".gothic-cache/x"); got != nil {
		t.Error("expected .gothic-cache/x to be excluded from the tar archive")
	}
	if got := tarEntry(t, tarBytes, "gothic_outputs.json"); got != nil {
		t.Error("expected gothic_outputs.json to be excluded from the tar archive")
	}

	// The marker string from .env must not appear anywhere in the tar bytes.
	if bytes.Contains(tarBytes, []byte("SECRET=leak")) {
		t.Error("tar archive contains contents of excluded .env file")
	}
}

func TestBuildTarContextExcludesEnvVariants(t *testing.T) {
	projectRoot := t.TempDir()

	const marker = "ENV_VARIANT_SECRET=do-not-ship"
	if err := os.WriteFile(filepath.Join(projectRoot, ".env.local"), []byte(marker), 0o644); err != nil {
		t.Fatalf("write .env.local: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, ".env.production"), []byte("PROD_SECRET=also-hidden"), 0o644); err != nil {
		t.Fatalf("write .env.production: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "keep.go"), []byte("package main"), 0o644); err != nil {
		t.Fatalf("write keep.go: %v", err)
	}

	buf, err := buildTarContext(projectRoot, []byte("FROM scratch\n"))
	if err != nil {
		t.Fatalf("buildTarContext: %v", err)
	}
	tarBytes := buf.Bytes()

	if got := tarEntry(t, tarBytes, ".env.local"); got != nil {
		t.Errorf(".env.local must be excluded from the tar archive, got %q", got)
	}
	if got := tarEntry(t, tarBytes, ".env.production"); got != nil {
		t.Errorf(".env.production must be excluded from the tar archive, got %q", got)
	}
	if bytes.Contains(tarBytes, []byte(marker)) {
		t.Error("tar archive contains contents of excluded .env.local file")
	}
	if bytes.Contains(tarBytes, []byte("PROD_SECRET=also-hidden")) {
		t.Error("tar archive contains contents of excluded .env.production file")
	}
	if got := tarEntry(t, tarBytes, "keep.go"); got == nil {
		t.Error("expected keep.go to remain in the tar archive")
	}
}
