package messagecontent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The text parts a view may show that came without content are fetched on
// their own; a file, and a forwarded message's text, are not.
func TestSeparateTexts(t *testing.T) {
	root := multipart("multipart/mixed", "",
		multipart(mediaAlternative, "0", plainPart("0.0"), htmlPart("0.1")),
		filePart("1"),
		Part{ID: "2", MediaType: "message/rfc822", Kind: KindAttachment, Parts: []Part{plainPart("2.0")}},
		plainPart("3"),
	)
	for name, c := range map[string]struct {
		have []Text
		want []string
	}{
		"none came":  {nil, []string{"0.0", "0.1", "3"}},
		"some came":  {[]Text{{PartID: "0.0"}, {PartID: "3"}}, []string{"0.1"}},
		"all came":   {[]Text{{PartID: "0.0"}, {PartID: "0.1"}, {PartID: "3"}}, nil},
		"empty came": {[]Text{{PartID: "0.0", Content: []byte{}}, {PartID: "0.1"}}, []string{"3"}},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, c.want, ids(separateTexts(root, c.have))) })
	}
}
