package quicktime

import (
	"bytes"
	"os"
	"testing"

	"github.com/teranos/QNTX/internal/quicktime/quicktimetest"
)

// "listen, if there's screenshot and photograph, there is also video, and other things,"
func TestAVideoSaysWhatMadeItAndHowLongItIs(t *testing.T) {
	movie := quicktimetest.Saying(
		"com.apple.quicktime.make", "Apple",
		"com.apple.quicktime.content.identifier", "A8353C26-AF03-4659-9434-5ED73A10DDC9",
	)
	keys, err := Of(bytes.NewReader(movie), int64(len(movie)))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"ftyp":                                   "qt",
		"duration":                               "2.000",
		"com.apple.quicktime.make":               "Apple",
		"com.apple.quicktime.content.identifier": "A8353C26-AF03-4659-9434-5ED73A10DDC9",
	} {
		if keys[name] != want {
			t.Errorf("%s = %q, want %q; all of it: %v", name, keys[name], want, keys)
		}
	}
}

// "it is always attest, regardless of the asset supplying its own metadata"
func TestAFileThatIsNoMovieHasNoKeys(t *testing.T) {
	logo, err := os.ReadFile("../../web/qntx.jpg")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := Of(bytes.NewReader(logo), int64(len(logo)))
	if err != nil {
		t.Fatalf("qntx.jpg is no movie, and reading it failed: %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("%d keys of a file that is no movie: %v", len(keys), keys)
	}
}
