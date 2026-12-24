package proto

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/v2"
	"regexp"
)

type Secret string

var secretShape = regexp.MustCompile(`^hwa_[A-Za-z0-9_-]{43}$`)

func NewSecret(prefix string) string {
	random := make([]byte, 32)
	rand.Read(random)
	return prefix + base64.RawURLEncoding.EncodeToString(random)
}

func (s Secret) Valid() bool { return secretShape.MatchString(string(s)) }

func (s *Secret) UnmarshalJSON(data []byte) error {
	var text string
	err := json.Unmarshal(data, &text)
	*s = cmp.Or(Secret(text), "blank")
	return err
}
