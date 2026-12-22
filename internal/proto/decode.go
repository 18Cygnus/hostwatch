package proto

import (
	"compress/gzip"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	MaxBodyBytes = 256 << 10
	MaxGzipBytes = 64 << 10
)

var (
	ErrTooLarge  = errors.New("body too large")
	ErrMalformed = errors.New("malformed body")
)

var arrayLimits = json.WithUnmarshalers(json.JoinUnmarshalers(
	keepOnePast[Sample](MaxSamples),
	keepOnePast[Disk](MaxDisks),
	keepOnePast[string](MaxAddresses),
))

func Decode(body io.Reader, contentEncoding string, v any) error {
	data, err := read(body, contentEncoding)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v, arrayLimits); err != nil {
		if _, request := v.(interface{ Validate() error }); request && otherProtocol(data) {
			return ErrUnsupportedProtocol
		}
		return fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	return nil
}

func read(body io.Reader, contentEncoding string) ([]byte, error) {
	raw := &io.LimitedReader{R: body, N: MaxBodyBytes + 1}
	var plain io.Reader = raw
	var err error
	switch strings.ToLower(contentEncoding) {
	case "", "identity":
	case "gzip":
		raw.N = MaxGzipBytes + 1
		plain, err = gzip.NewReader(raw)
	default:
		err = fmt.Errorf("content encoding %q", contentEncoding)
	}
	var data []byte
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(plain, MaxBodyBytes+1))
	}
	switch {
	case len(data) > MaxBodyBytes || raw.N == 0:
		return nil, ErrTooLarge
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	return data, nil
}

func otherProtocol(data []byte) bool {
	var probe struct {
		Version jsontext.Value `json:"protocol_version"`
	}
	return json.Unmarshal(data, &probe) == nil && string(probe.Version) != strconv.Itoa(version.ProtocolVersion)
}

func keepOnePast[T any](limit int) *json.Unmarshalers {
	return json.UnmarshalFromFunc(func(d *jsontext.Decoder, out *[]T) error {
		if d.PeekKind() != '[' {
			return errors.ErrUnsupported
		}
		_, err := d.ReadToken()
		for *out = []T{}; err == nil && d.PeekKind() != ']'; {
			if len(*out) > limit {
				err = d.SkipValue()
				continue
			}
			var item T
			err = json.UnmarshalDecode(d, &item)
			*out = append(*out, item)
		}
		if err == nil {
			_, err = d.ReadToken()
		}
		return err
	})
}
