package exif

import (
	"os"
	"testing"

	"github.com/teranos/QNTX/internal/exif/exiftest"
)

// "it is always attest, regardless of the asset supplying its own metadata"
func TestAnAssetWithoutEXIFHasNoTags(t *testing.T) {
	content, err := os.ReadFile("../../web/qntx.jpg")
	if err != nil {
		t.Fatal(err)
	}
	tags, err := Of(content)
	if err != nil {
		t.Fatalf("qntx.jpg carries no EXIF, and reading it failed: %v", err)
	}
	if len(tags) != 0 {
		t.Errorf("%d tags of a file that carries none: %v", len(tags), tags)
	}
}

// "we know when somthing is screenshor, and we know when it is not"
func TestAScreenshotSaysItIsOne(t *testing.T) {
	logo, err := os.ReadFile("../../web/qntx.jpg")
	if err != nil {
		t.Fatal(err)
	}
	tags, err := Of(exiftest.Describing(logo, "Screenshot"))
	if err != nil {
		t.Fatal(err)
	}
	if said := tags["IFD/ImageDescription"]; said != "Screenshot" {
		t.Errorf("IFD/ImageDescription = %q, want Screenshot, as a phone writes it; all of it: %v", said, tags)
	}
}

// "we know when something is a something of a something,"
func TestAPhotographSaysItIsOneAndWhatKindOfCapture(t *testing.T) {
	logo, err := os.ReadFile("../../web/qntx.jpg")
	if err != nil {
		t.Fatal(err)
	}
	tags, err := Of(exiftest.Photographed(logo, 2))
	if err != nil {
		t.Fatal(err)
	}
	if said := tags["IFD/Exif/SceneType"]; said != "1" {
		t.Errorf("IFD/Exif/SceneType = %q, want 1, directly photographed; all of it: %v", said, tags)
	}
	if said := tags["IFD/Exif/MakerNote/Apple/ImageCaptureType"]; said != "2" {
		t.Errorf("Apple's ImageCaptureType = %q, want 2, a portrait; all of it: %v", said, tags)
	}
}
