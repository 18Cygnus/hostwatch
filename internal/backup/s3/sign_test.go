package s3

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func TestFR_BACKUP_05_SigV4TestSuiteVectorsFromAWS(t *testing.T) {
	const access, secret = "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"
	at := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	for name, tt := range map[string]struct{ method, url, signature string }{
		"get-vanilla":                      {"GET", "https://example.amazonaws.com/", "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"},
		"post-vanilla":                     {"POST", "https://example.amazonaws.com/", "5da7c1a2acd57cee7505fc6676e4e544621c30862966e37dddb68e92efbe5d6b"},
		"get-vanilla-query-order-key-case": {"GET", "https://example.amazonaws.com/?Param2=value2&Param1=value1", "b97d918cfa904a5beff61c982a1b6f458b799221646efd99d3219ec94cdf2500"},
		"get-vanilla-empty-query-key":      {"GET", "https://example.amazonaws.com/?Param1=value1", "a67d582fa61cc504c4bae71f336f98b97f1ea3c7a6bfe1b6e45aec72011b9aeb"},
	} {
		req, err := http.NewRequest(tt.method, tt.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		sign(req, emptyHash, access, secret, "us-east-1", "service", at)
		want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=" + tt.signature
		if got := req.Header.Get("Authorization"); got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
}

func TestFR_BACKUP_05_SigV4ExamplesFromTheS3Documentation(t *testing.T) {
	const access, secret = "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	const put = "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072"
	for name, tt := range map[string]struct {
		method, url, payload, signed, signature string
		headers                                 map[string]string
	}{
		"get an object with a range": {"GET", "https://examplebucket.s3.amazonaws.com/test.txt", emptyHash,
			"host;range;x-amz-content-sha256;x-amz-date", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41",
			map[string]string{"Range": "bytes=0-9"}},
		"put an object": {"PUT", "https://examplebucket.s3.amazonaws.com/test%24file.text", put,
			"date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class", "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd",
			map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"}},
		"get the lifecycle of a bucket": {"GET", "https://examplebucket.s3.amazonaws.com/?lifecycle=", emptyHash,
			"host;x-amz-content-sha256;x-amz-date", "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543", nil},
		"list objects": {"GET", "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", emptyHash,
			"host;x-amz-content-sha256;x-amz-date", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7", nil},
	} {
		req, err := http.NewRequest(tt.method, tt.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		for header, value := range tt.headers {
			req.Header.Set(header, value)
		}
		req.Header.Set("X-Amz-Content-Sha256", tt.payload)
		sign(req, tt.payload, access, secret, "us-east-1", "s3", at)
		got := req.Header.Get("Authorization")
		if !strings.Contains(got, "SignedHeaders="+tt.signed+", ") || !strings.HasSuffix(got, "Signature="+tt.signature) {
			t.Errorf("%s:\n got %s\nwant %s %s", name, got, tt.signed, tt.signature)
		}
	}
}

func TestFR_BACKUP_05_ObjectKeysAndQueriesAreEncodedTheWayS3SignsThem(t *testing.T) {
	for in, want := range map[string]string{"a b+c$d/e~f_g.h-i": "a%20b%2Bc%24d/e~f_g.h-i", "bä": "b%C3%A4", "x?y#z%": "x%3Fy%23z%25"} {
		if got := encode(in, true); got != want {
			t.Errorf("encode(%q) = %q, want %q", in, got, want)
		}
	}
	if got := encode("a/b", false); got != "a%2Fb" {
		t.Errorf("a slash in a query value: %q", got)
	}
}
