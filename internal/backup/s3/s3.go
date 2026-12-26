package s3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
)

const (
	quickly    = 30 * time.Second
	atAll      = 12 * time.Hour
	pageSize   = 200
	mostPages  = 1000
	mostAnswer = 64 << 10
	mostPage   = 2 << 20
)

var stall = 2 * time.Minute

type Client interface {
	Do(*http.Request, netguard.Options) (*http.Response, error)
}

type Bucket struct {
	Endpoint, Name, Region, AccessKey, SecretKey string
	PathStyle                                    bool

	Client Client
	Clock  clock.Clock
}

type Error struct {
	Code       string
	RetryAfter time.Duration
}

func (e *Error) Error() string { return "s3: " + e.Code }

func Code(err error) string {
	var own *Error
	var guard *netguard.Error
	switch {
	case errors.As(err, &own):
		return own.Code
	case errors.Is(err, context.Canceled):
		return "interrupted"
	case errors.Is(err, context.DeadlineExceeded):
		return string(netguard.Timeout)
	case errors.As(err, &guard):
		return string(guard.Code)
	}
	return "failed"
}

func ParseEndpoint(endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	switch {
	case err != nil:
		return nil, netguard.ErrInvalidTarget
	case u.User != nil:
		return nil, netguard.ErrCredentials
	case u.Scheme != "http" && u.Scheme != "https", u.Hostname() == "", u.Path != "" && u.Path != "/", u.RawQuery != "", u.ForceQuery, u.Fragment != "":
		return nil, netguard.ErrInvalidTarget
	}
	return u, nil
}

type counted struct {
	r io.Reader
	n *atomic.Int64
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

type request struct {
	method, key, hash string
	query             url.Values
	body              io.Reader
	size, mostBody    int64
	limit             time.Duration
}

func (b Bucket) call(ctx context.Context, r request, use func(*http.Response, *atomic.Int64) error) (err error) {
	endpoint, err := ParseEndpoint(b.Endpoint)
	if err != nil {
		return &Error{Code: "bad_endpoint"}
	}
	host, path := endpoint.Host, "/"+r.key
	switch {
	case !b.PathStyle:
		host = b.Name + "." + host
	case r.key == "":
		path = "/" + b.Name
	default:
		path = "/" + b.Name + path
	}
	ctx, cancel := context.WithTimeout(ctx, r.limit)
	defer cancel()
	var moved atomic.Int64
	var stalled atomic.Bool
	over, patience := make(chan struct{}), stall
	defer close(over)
	go func() {
		for last := int64(-1); ; {
			select {
			case <-over:
				return
			case <-clock.After(patience):
			}
			if now := moved.Load(); now != last {
				last = now
				continue
			}
			stalled.Store(true)
			cancel()
			return
		}
	}()
	defer func() {
		if err != nil && stalled.Load() {
			err = &Error{Code: string(netguard.Timeout)}
		}
	}()
	address := endpoint.Scheme + "://" + host + encode(path, true)
	if len(r.query) > 0 {
		address += "?" + canonicalQuery(r.query)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, address, nil)
	if err != nil {
		return &Error{Code: "bad_endpoint"}
	}
	if r.size > 0 {
		req.Body, req.ContentLength = io.NopCloser(counted{r.body, &moved}), r.size
	}
	if r.hash == "" {
		r.hash = hashed(nil)
	}
	region := b.Region
	if region == "" {
		region = "us-east-1"
	}
	req.Header.Set("X-Amz-Content-Sha256", r.hash)
	sign(req, r.hash, b.AccessKey, b.SecretKey, region, "s3", b.Clock.Now())
	resp, err := b.Client.Do(req, netguard.Options{MaxBody: max(r.mostBody, mostAnswer)})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && (r.method != http.MethodDelete || resp.StatusCode != http.StatusNoContent) {
		return b.refusal(resp)
	}
	return use(resp, &moved)
}

func (b Bucket) refusal(resp *http.Response) error {
	var said struct {
		Code string `xml:"Code"`
	}
	_ = xml.NewDecoder(io.LimitReader(resp.Body, mostAnswer)).Decode(&said)
	out := &Error{}
	switch said.Code {
	case "RequestTimeTooSkewed":
		out.Code = "clock_skew"
	case "AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch":
		out.Code = "access_denied"
	case "NoSuchBucket":
		out.Code = "bucket_not_found"
	case "NoSuchKey":
		out.Code = "object_not_found"
	case "AuthorizationHeaderMalformed":
		out.Code = "wrong_region"
	default:
		out.Code = Code(netguard.StatusError(resp.StatusCode))
		if resp.StatusCode == http.StatusForbidden {
			out.Code = "access_denied"
		}
		if resp.StatusCode < 300 {
			out.Code = "bad_response"
		}
	}
	after := resp.Header.Get("Retry-After")
	if seconds, err := strconv.ParseUint(after, 10, 32); err == nil {
		out.RetryAfter = time.Duration(seconds) * time.Second
	} else if at, err := http.ParseTime(after); err == nil {
		out.RetryAfter = at.Sub(b.Clock.Now())
	}
	out.RetryAfter = min(max(out.RetryAfter, 0), time.Hour)
	return out
}

func (b Bucket) Put(ctx context.Context, key string, body io.ReadSeeker) error {
	hash := sha256.New()
	size, err := io.Copy(hash, body)
	if err != nil {
		return err
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return b.call(ctx, request{method: http.MethodPut, key: key, body: body, size: size, hash: hex.EncodeToString(hash.Sum(nil)), limit: atAll},
		func(*http.Response, *atomic.Int64) error { return nil })
}

func (b Bucket) Get(ctx context.Context, key string, to io.Writer, most int64) error {
	return b.call(ctx, request{method: http.MethodGet, key: key, mostBody: most, limit: atAll},
		func(resp *http.Response, moved *atomic.Int64) error {
			if resp.ContentLength > most {
				return &Error{Code: "too_large"}
			}
			n, err := io.Copy(to, counted{resp.Body, moved})
			if err == nil && n != resp.ContentLength {
				err = &Error{Code: "incomplete"}
			}
			return err
		})
}

func (b Bucket) Delete(ctx context.Context, key string) error {
	return b.call(ctx, request{method: http.MethodDelete, key: key, limit: quickly},
		func(*http.Response, *atomic.Int64) error { return nil })
}

func (b Bucket) List(ctx context.Context, prefix string) (map[string]int64, error) {
	found := map[string]int64{}
	query := url.Values{"list-type": {"2"}, "prefix": {prefix}, "delimiter": {"/"}, "max-keys": {strconv.Itoa(pageSize)}}
	for range mostPages {
		var page struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []struct {
				Key  string
				Size int64
			}
			IsTruncated           bool
			NextContinuationToken string
		}
		if err := b.call(ctx, request{method: http.MethodGet, query: query, mostBody: mostPage, limit: quickly},
			func(resp *http.Response, _ *atomic.Int64) error {
				if err := xml.NewDecoder(resp.Body).Decode(&page); err != nil {
					return &Error{Code: "bad_response"}
				}
				return nil
			}); err != nil {
			return nil, err
		}
		for _, object := range page.Contents {
			found[object.Key] = object.Size
		}
		if !page.IsTruncated {
			return found, nil
		}
		if page.NextContinuationToken == "" || page.NextContinuationToken == query.Get("continuation-token") {
			break
		}
		query.Set("continuation-token", page.NextContinuationToken)
	}
	return nil, &Error{Code: "bad_response"}
}
