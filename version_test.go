package djpeg_test

import (
	"strings"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
)

func TestVersionAndUpstream(t *testing.T) {
	if v := djpeg.Version(); v == "" {
		t.Fatal("Version() is empty")
	}
	if djpeg.UpstreamVersion != "9f" {
		t.Fatalf("UpstreamVersion = %q", djpeg.UpstreamVersion)
	}
	if !strings.HasPrefix(djpeg.ModulePath, "github.com/") {
		t.Fatalf("ModulePath = %q", djpeg.ModulePath)
	}
}
