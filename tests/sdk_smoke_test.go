package djpeggo_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// These tests consume the module the way an SDK user does: from a separate
// module that pulls it in through a replace directive. They need the go tool
// and the module cache (no network); they are skipped with -short.

const smokeMain = `package main

import (
	"bytes"
	"context"
	"fmt"
	"os"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/codec"
)

func main() {
	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}

	// Root facade.
	img, err := djpeg.Decode(bytes.NewReader(data))
	if err != nil {
		panic(err)
	}

	// codec facade with a fallback chain.
	dec, err := codec.NewDecoder(codec.Config{
		Backends:      []codec.Backend{codec.BackendStdlib, codec.BackendDjpeg},
		MaxInputBytes: 1 << 20,
	})
	if err != nil {
		panic(err)
	}
	res, err := dec.DecodeRasterContext(context.Background(), bytes.NewReader(data), djpeg.WithScale(1, 2))
	if err != nil {
		panic(err)
	}
	fmt.Println(img.Bounds().Dx(), res.Backend, res.Raster.Rect.Dx(), djpeg.UpstreamVersion, djpeg.Version() != "")
}
`

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test source")
	}
	return filepath.Dir(filepath.Dir(file))
}

// externalModule creates a throwaway module that depends on this repository.
func externalModule(t *testing.T, mainSrc string) (dir string, run func(args ...string) (string, error)) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping external module test in -short mode")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not found")
	}
	root := repoRoot(t)
	dir = t.TempDir()
	gomod := "module example.com/smoke\n\ngo 1.25.7\n\n" +
		"require github.com/dh-kam/djpeg-go v0.0.0\n\n" +
		"replace github.com/dh-kam/djpeg-go => " + root + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	run = func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, goBin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOSUMDB=off", "GOWORK=off")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	return dir, run
}

func TestExternalModuleCanUseSDK(t *testing.T) {
	_, run := externalModule(t, smokeMain)
	sample := filepath.Join(repoRoot(t), "tests", "testdata", "gray_8x8.jpg")
	out, err := run("run", ".", sample)
	if err != nil {
		t.Fatalf("go run failed: %v\n%s", err, out)
	}
	// 8px wide image, scaled by the djpeg fallback to 4px; stdlib cannot scale.
	if got := strings.TrimSpace(out); got != "8 djpeg 4 9f true" {
		t.Fatalf("output = %q", got)
	}
}

func TestExternalModuleCannotImportInternal(t *testing.T) {
	src := `package main

import (
	"fmt"

	_ "github.com/dh-kam/djpeg-go/internal/magick"
)

func main() { fmt.Println("should not build") }
`
	_, run := externalModule(t, src)
	out, err := run("build", "./...")
	if err == nil {
		t.Fatal("expected build failure when importing an internal package")
	}
	if !strings.Contains(out, "use of internal package") {
		t.Fatalf("unexpected build error: %s", out)
	}
}

func TestExternalModuleCannotImportMagickViaCodec(t *testing.T) {
	// The public codec package must not offer an ImageMagick backend.
	src := `package main

import "github.com/dh-kam/djpeg-go/codec"

func main() { _ = codec.Backend("imagemagick"); _ = codec.BackendImageMagick }
`
	_, run := externalModule(t, src)
	out, err := run("build", "./...")
	if err == nil || !strings.Contains(out, "BackendImageMagick") {
		t.Fatalf("expected undefined BackendImageMagick, got err=%v out=%s", err, out)
	}
}
