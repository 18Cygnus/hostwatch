package secrets

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/18cygnus/hostwatch/internal/ids"
)

const (
	size           = chacha20poly1305.KeySize
	version        = 1
	idSize         = 8
	headerSize     = 1 + idSize + chacha20poly1305.NonceSizeX
	recoveryLength = 52
)

var ErrDecrypt = errors.New("secrets: cannot decrypt")

var recoveryEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

type Key struct{ raw func() *[size]byte }

func newKey(raw *[size]byte) Key { return Key{func() *[size]byte { return raw }} }

func (k Key) fingerprint() []byte {
	sum := sha256.Sum256(append(k.raw()[:], "hostwatch-key-id"...))
	return sum[:idSize]
}

func (k Key) ID() string { return hex.EncodeToString(k.fingerprint()) }

func (k Key) Recovery() string {
	raw := k.raw()
	sum := sha256.Sum256(raw[:])
	text := recoveryEncoding.EncodeToString(append(raw[:], sum[0]))[:recoveryLength]
	var groups []string
	for i := 0; i < len(text); i += 4 {
		groups = append(groups, text[i:i+4])
	}
	return strings.Join(groups, "-")
}

func ParseRecovery(s string) (Key, error) {
	text := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case strings.ContainsRune("- \t\r\n\v\f", r):
			return -1
		}
		return r
	}, s)
	data, err := recoveryEncoding.DecodeString(text + "A")
	if len(text) != recoveryLength || err != nil {
		return Key{}, errors.New("a recovery key is 52 characters from A-Z and 2-7")
	}
	if sum := sha256.Sum256(data[:size]); sum[0]&0xf0 != data[size]&0xf0 {
		return Key{}, errors.New("the recovery key is mistyped: its checksum does not match")
	}
	return newKey((*[size]byte)(data)), nil
}

type Field struct{ aad string }

func ChannelConfig(channelID string) Field {
	if !ids.Valid(ids.Channel, channelID) {
		panic("secrets: not a channel id")
	}
	return Field{"notification_channels.config_enc." + channelID}
}

func S3Secret() Field { return Field{"backup_settings.s3_secret_enc.1"} }

func HeartbeatURL() Field { return Field{"hub_settings.heartbeat_url_enc.1"} }

func (k Key) Seal(f Field, plaintext []byte) []byte {
	if f.aad == "" {
		panic("secrets: no field")
	}
	blob := append([]byte{version}, k.fingerprint()...)
	blob = append(blob, make([]byte, chacha20poly1305.NonceSizeX)...)
	nonce := blob[1+idSize:]
	rand.Read(nonce)
	aead, _ := chacha20poly1305.NewX(k.raw()[:])
	return aead.Seal(blob, nonce, plaintext, []byte(f.aad))
}

func (k Key) Open(f Field, blob []byte) ([]byte, error) {
	if len(blob) < headerSize || blob[0] != version || !bytes.Equal(blob[1:1+idSize], k.fingerprint()) {
		return nil, ErrDecrypt
	}
	aead, _ := chacha20poly1305.NewX(k.raw()[:])
	plaintext, err := aead.Open(nil, blob[1+idSize:headerSize], blob[headerSize:], []byte(f.aad))
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}
