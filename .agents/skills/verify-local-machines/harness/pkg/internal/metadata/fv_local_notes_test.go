package metadata

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"testing"

	"deedles.dev/trayscale"
)

// fvMetainfo is the part of the shipped metainfo that ReleaseNotes
// reads, decoded by encoding/xml's struct mapping instead of the token
// loop in ReleaseNotes.
type fvMetainfo struct {
	Releases []struct {
		Version     string `xml:"version,attr"`
		Description struct {
			Inner []byte `xml:",innerxml"`
		} `xml:"description"`
	} `xml:"releases>release"`
}

// fvTokens lists the elements, attributes, and non-blank text of an XML
// fragment, so two renderings compare equal when they differ only in
// whitespace between elements.
func fvTokens(t *testing.T, frag []byte) []string {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(append(append([]byte("<x>"), frag...), "</x>"...)))
	var out []string
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return out[1 : len(out)-1]
		}
		if err != nil {
			t.Fatalf("parse %q: %v", frag, err)
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			s := "<" + tok.Name.Local
			for _, a := range tok.Attr {
				s += fmt.Sprintf(" %v=%q", a.Name.Local, a.Value)
			}
			out = append(out, s+">")
		case xml.EndElement:
			out = append(out, "</"+tok.Name.Local+">")
		case xml.CharData:
			if s := string(bytes.TrimSpace(tok)); s != "" {
				out = append(out, s)
			}
		}
	}
}

// TestFVReleaseNotes checks ReleaseNotes on the metainfo file this
// build embeds, the only input it ever gets.
func TestFVReleaseNotes(t *testing.T) {
	p := fvNewProps(t, []string{"NewestReleaseVersion", "NewestReleaseNotes"})
	raw, err := fvReadAsset(AppID + ".metainfo.xml")
	if err != nil {
		t.Fatal(err)
	}
	var mi fvMetainfo
	if err := xml.Unmarshal(raw, &mi); err != nil {
		t.Fatal(err)
	}
	if len(mi.Releases) == 0 {
		t.Fatal("the metainfo lists no releases")
	}
	newest := mi.Releases[0]

	version, notes := ReleaseNotes()
	p.check("NewestReleaseVersion", version == newest.Version,
		"ReleaseNotes returned version %q, but the first <release> in the metainfo is %q", version, newest.Version)

	got, want := fvTokens(t, []byte(notes)), fvTokens(t, newest.Description.Inner)
	p.check("NewestReleaseNotes", slices.Equal(got, want),
		"ReleaseNotes returned notes\n%q\nbut the description of release %v is\n%q", got, newest.Version, want)
	fmt.Printf("checked the embedded %v.metainfo.xml: %d releases, newest %v\n", AppID, len(mi.Releases), newest.Version)
	p.report()
}

func fvReadAsset(name string) ([]byte, error) {
	f, err := trayscale.Assets().Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
