package proto

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"regexp"
)

type Secret string

const blankSecret Secret = "blank"

var secretShape = regexp.MustCompile(`^hwa_[A-Za-z0-9_-]{43}$`)

func NewSecret() Secret {
	random := make([]byte, 32)
	rand.Read(random)
	return Secret("hwa_" + base64.RawURLEncoding.EncodeToString(random))
}

func (s Secret) Valid() bool { return secretShape.MatchString(string(s)) }

func (s *Secret) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	var text string
	err := json.UnmarshalDecode(d, &text)
	*s = cmp.Or(Secret(text), blankSecret)
	return err
}
