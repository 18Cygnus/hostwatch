package secrets

import (
	"bytes"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"testing/cryptotest"
)

func testKey(seed byte) Key {
	raw := new([size]byte)
	for i := range raw {
		raw[i] = seed + byte(i)
	}
	return newKey(raw)
}

const (
	channelA = "chn_01AAAAAAAAAAAAAAAAAAAAAAAA"
	channelB = "chn_01BBBBBBBBBBBBBBBBBBBBBBBB"
)

var fields = map[string]Field{
	"notification_channels.config_enc." + channelA: ChannelConfig(channelA),
	"backup_settings.s3_secret_enc.1":              S3Secret(),
	"hub_settings.heartbeat_url_enc.1":             HeartbeatURL(),
}

func TestAC_SEC_16_F3_05_SealedFormatPerColumn(t *testing.T) {
	k := testKey(1)
	id, err := hex.DecodeString(k.ID())
	if err != nil || len(id) != 8 {
		t.Fatalf("key id %q: %v", k.ID(), err)
	}
	for aad, f := range fields {
		if f.aad != aad {
			t.Fatalf("aad %q, want %q", f.aad, aad)
		}
		for _, plain := range [][]byte{nil, []byte(`{"bot_token":"TESTTESTTEST"}`), bytes.Repeat([]byte{7}, 70000)} {
			blob := k.Seal(f, plain)
			if len(blob) != 1+8+24+len(plain)+16 || blob[0] != 1 || !bytes.Equal(blob[1:9], id) {
				t.Fatalf("%s: blob of %d bytes for %d, header %x", aad, len(blob), len(plain), blob[:9])
			}
			got, err := k.Open(f, blob)
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("%s: open: %v", aad, err)
			}
		}
	}
}

func TestNFR_14_F3_05_PublishedXChaCha20Poly1305Vector(t *testing.T) {
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	k := newKey((*[size]byte)(unhex("808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f")))
	id, _ := hex.DecodeString(k.ID())
	blob := append([]byte{1}, id...)
	blob = append(blob, unhex("404142434445464748494a4b4c4d4e4f5051525354555657")...)
	blob = append(blob, unhex("bd6d179d3e83d43b9576579493c0e939572a1700252bfaccbed2902c21396cbb731c7f1b0b4aa6440bf3a82f4eda7e39ae64c6708c54c216cb96b72e1213b4522f8c9ba40db5d945b11b69b982c1bb9e3f3fac2bc369488f76b2383565d3fff921f9664c97637da9768812f615c68b13b52e"+
		"c0875924c1c7987947deafd8780acf49")...)
	got, err := k.Open(Field{string(unhex("50515253c0c1c2c3c4c5c6c7"))}, blob)
	want := "Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it."
	if err != nil || string(got) != want {
		t.Fatalf("%q %v", got, err)
	}
}

func refused(t *testing.T, k Key, f Field, blob []byte, what string) {
	t.Helper()
	got, err := k.Open(f, blob)
	if err != ErrDecrypt || got != nil {
		t.Fatalf("%s: plaintext %q, error %v", what, got, err)
	}
}

func TestAC_SEC_16_F3_06_MovedOrDamagedCiphertextNeverOpens(t *testing.T) {
	k := testKey(1)
	f := ChannelConfig(channelA)
	blob := k.Seal(f, []byte("secret value"))
	for what, other := range map[string]Field{
		"another row":    ChannelConfig(channelB),
		"another column": {"notification_channels.summary." + channelA},
		"another table":  {"hub_settings.config_enc." + channelA},
		"s3 column":      S3Secret(),
		"zero field":     {},
	} {
		refused(t, k, other, blob, what)
	}
	refused(t, k, HeartbeatURL(), k.Seal(S3Secret(), []byte("x")), "s3 secret moved to heartbeat")
	refused(t, testKey(2), f, blob, "another key")
	for i := range len(blob) * 8 {
		damaged := bytes.Clone(blob)
		damaged[i/8] ^= 1 << (i % 8)
		refused(t, k, f, damaged, fmt.Sprintf("bit %d flipped", i))
	}
	for n := range len(blob) {
		refused(t, k, f, blob[:n], fmt.Sprintf("cut to %d bytes", n))
	}
	refused(t, k, f, nil, "nil")
	refused(t, k, f, append(bytes.Clone(blob), 0), "one byte longer")
	for _, v := range []byte{0, 2, 0xff} {
		refused(t, k, f, append([]byte{v}, blob[1:]...), "unknown version")
	}
}

func TestNFR_14_F3_07_NoncesDoNotRepeat(t *testing.T) {
	k := testKey(1)
	seen := map[[24]byte]bool{}
	for range 100_000 {
		seen[[24]byte(k.Seal(S3Secret(), nil)[9:33])] = true
	}
	if len(seen) != 100_000 {
		t.Fatalf("%d distinct nonces", len(seen))
	}
}

func TestNFR_14_F3_07_NoncesComeFromCryptoRand(t *testing.T) {
	seal := func(seed uint64) []byte {
		cryptotest.SetGlobalRandom(t, seed)
		return testKey(1).Seal(S3Secret(), []byte("x"))
	}
	if !bytes.Equal(seal(1), seal(1)) || bytes.Equal(seal(1), seal(2)) {
		t.Fatal("the nonce does not follow crypto/rand")
	}
}

func TestFR_SETUP_03_F3_04_RecoveryRoundTripAndForm(t *testing.T) {
	for seed := range 256 {
		k := testKey(byte(seed))
		text := k.Recovery()
		groups := strings.Split(text, "-")
		if len(groups) != 13 || len(text) != 64 {
			t.Fatalf("%q", text)
		}
		for _, g := range groups {
			if len(g) != 4 || strings.Trim(g, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
				t.Fatalf("group %q in %q", g, text)
			}
		}
		for _, form := range []string{
			text,
			strings.ToLower(text),
			strings.ReplaceAll(text, "-", ""),
			strings.ReplaceAll(text, "-", " "),
			"  " + strings.ReplaceAll(text, "-", "\r\n\t") + "\n",
			strings.ReplaceAll(text, "-", " - "),
		} {
			got, err := ParseRecovery(form)
			if err != nil || *got.raw() != *k.raw() {
				t.Fatalf("%q: %v", form, err)
			}
		}
	}
}

func TestFR_SETUP_03_F3_04_ChecksumIsTheFirstFourBitsOfSHA256(t *testing.T) {
	const want = "AAAQ-EAYE-AUDA-OCAJ-BIFQ-YDIO-B4IB-CEQT-CQKR-MFYY-DENB-WHA5-DYPW"
	k := testKey(0)
	if got := k.Recovery(); got != want {
		t.Fatalf("recovery %s, want %s", got, want)
	}
}

func TestFR_SETUP_03_F3_04_RejectedForms(t *testing.T) {
	text := strings.ReplaceAll(testKey(3).Recovery(), "-", "")
	cases := map[string]string{
		"empty":                   "",
		"one character short":     text[:51],
		"one character long":      text + "A",
		"two keys":                text + text,
		"zero for O":              "0" + text[1:],
		"one for I":               "1" + text[1:],
		"eight":                   "8" + text[1:],
		"nine":                    "9" + text[1:],
		"padding":                 text[:51] + "=",
		"underscore separators":   text[:4] + "_" + text[4:],
		"unicode look-alike":      "ſ" + text[1:],
		"hex key":                 hex.EncodeToString(testKey(3).raw()[:]),
		"base64 key":              base64.StdEncoding.EncodeToString(testKey(3).raw()[:]),
		"standard base32 padding": base32.StdEncoding.EncodeToString(testKey(3).raw()[:]),
	}
	for name, input := range cases {
		k, err := ParseRecovery(input)
		if err == nil || k.raw != nil {
			t.Fatalf("%s: accepted %q", name, input)
		}
		if len(input) > 8 && strings.Contains(err.Error(), input[1:9]) {
			t.Fatalf("%s: error repeats the input: %v", name, err)
		}
	}
}

func TestFR_SETUP_03_F3_04_SingleTyposAreMostlyCaughtAndNeverDecodeToTheSameKey(t *testing.T) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	k := testKey(9)
	text := []byte(strings.ReplaceAll(k.Recovery(), "-", ""))
	total, caught := 0, 0
	for i := range text {
		for _, c := range []byte(alphabet) {
			if c == text[i] {
				continue
			}
			typo := bytes.Clone(text)
			typo[i] = c
			total++
			got, err := ParseRecovery(string(typo))
			switch {
			case err != nil:
				caught++
				if !strings.Contains(err.Error(), "mistyped") {
					t.Fatalf("error %v", err)
				}
			case *got.raw() == *k.raw():
				t.Fatalf("typo at %d decodes to the same key", i)
			}
		}
	}
	rate := float64(caught) / float64(total)
	t.Logf("%d of %d single substitutions caught (%.2f%%)", caught, total, 100*rate)
	if total != 52*31 || rate < 0.90 {
		t.Fatalf("%d of %d caught", caught, total)
	}
}

func FuzzFR_SETUP_03_F3_04_ParseRecovery(f *testing.F) {
	f.Add(testKey(0).Recovery())
	f.Add(strings.ToLower(testKey(200).Recovery()))
	f.Add("AAAA-BBBB")
	f.Add(strings.Repeat("7", 52))
	f.Fuzz(func(t *testing.T, s string) {
		k, err := ParseRecovery(s)
		if err != nil {
			if k.raw != nil {
				t.Fatal("key returned with an error")
			}
			return
		}
		canonical := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z':
				return r - 'a' + 'A'
			case strings.ContainsRune("- \t\r\n\v\f", r):
				return -1
			}
			return r
		}, s)
		if got := strings.ReplaceAll(k.Recovery(), "-", ""); got != canonical {
			t.Fatalf("%q accepted but the key prints as %q", s, got)
		}
	})
}

func leaks(k Key) map[string]string {
	return map[string]string{
		"raw":       string(k.raw()[:]),
		"hex":       hex.EncodeToString(k.raw()[:]),
		"HEX":       strings.ToUpper(hex.EncodeToString(k.raw()[:])),
		"base32":    base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(k.raw()[:])[:40],
		"recovery":  k.Recovery()[:19],
		"base64":    base64.RawStdEncoding.EncodeToString(k.raw()[:])[:40],
		"base64url": base64.RawURLEncoding.EncodeToString(k.raw()[:])[:40],
		"decimal":   strings.Trim(fmt.Sprint(k.raw()[:8]), "[]"),
		"go bytes":  fmt.Sprintf("%#v", k.raw()[:4])[len("[]byte{"):][:20],
	}
}

func TestNFR_14_F3_12_FormattingAKeyNeverShowsIt(t *testing.T) {
	k := testKey(200)
	holder := struct {
		K  Key
		P  *Key
		kk Key
	}{k, &k, k}
	var log bytes.Buffer
	for _, h := range []slog.Handler{slog.NewTextHandler(&log, nil), slog.NewJSONHandler(&log, nil)} {
		slog.New(h).Info("key", "key", k, "pointer", &k, "holder", holder)
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%X", "%q", "%d"} {
		fmt.Fprintf(&log, verb+" "+verb+" "+verb+"\n", k, &k, holder)
	}
	j, err := json.Marshal(holder)
	if err != nil {
		t.Fatal(err)
	}
	log.Write(j)
	for name, secret := range leaks(k) {
		if strings.Contains(log.String(), secret) {
			t.Fatalf("%s form of the key in %s", name, log.String())
		}
	}
	for i := range 29 {
		var word [4]byte
		binary.BigEndian.PutUint32(word[:], binary.BigEndian.Uint32(k.raw()[i:]))
		if bytes.Contains(log.Bytes(), []byte(hex.EncodeToString(word[:]))) {
			t.Fatal("key bytes in hex")
		}
	}
}

func panics(f func()) (did bool) {
	defer func() { did = recover() != nil }()
	f()
	return false
}

func TestAC_SEC_16_F3_06_OnlyAChannelIDNamesAChannelField(t *testing.T) {
	for _, id := range []string{
		"", "chn_", "My ntfy channel", "chn_A", "1",
		"01AAAAAAAAAAAAAAAAAAAAAAAA",
		"hst_01AAAAAAAAAAAAAAAAAAAAAAAA",
		"chn_01aaaaaaaaaaaaaaaaaaaaaaaa",
		channelA + "A",
		channelA[:29],
	} {
		if !panics(func() { ChannelConfig(id) }) {
			t.Errorf("accepted %q", id)
		}
	}
}

func TestAC_SEC_16_F3_06_NothingIsSealedWithoutAField(t *testing.T) {
	var none Field
	if !panics(func() { testKey(1).Seal(none, []byte("x")) }) {
		t.Fatal("sealed without a field")
	}
}
