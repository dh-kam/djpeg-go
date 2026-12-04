package djpegcli

import (
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
)

func TestUpstreamVersionMatchesLibrary(t *testing.T) {
	if UpstreamVersion != djpeg.UpstreamVersion {
		t.Fatalf("CLI UpstreamVersion %q != library %q", UpstreamVersion, djpeg.UpstreamVersion)
	}
}
