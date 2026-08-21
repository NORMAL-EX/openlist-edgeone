package blob

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPercentEncodeMatchesEdgeOneSDK(t *testing.T) {
	got := percentEncode("a b/中文!~*'()")
	want := "a%20b%2F%E4%B8%AD%E6%96%87%21~%2A%27%28%29"
	if got != want {
		t.Fatalf("percentEncode() = %q, want %q", got, want)
	}
}

func TestSignUsesCOSCanonicalOrdering(t *testing.T) {
	headers := make(http.Header)
	headers.Set("If-None-Match", "*")
	headers.Set("Content-Type", "application/json")
	headers.Set("X-Cos-Security-Token", "not-signed")
	query := url.Values{"prefix": {"users/"}, "max-keys": {"1000"}}

	got := sign(signInput{
		Method:    http.MethodPut,
		Path:      "/tenant/openlist/state.json",
		Query:     query,
		Headers:   headers,
		SecretID:  "AKIDEXAMPLE",
		SecretKey: "secret",
		Now:       time.Unix(1_700_000_000, 0),
	})

	for _, part := range []string{
		"q-sign-algorithm=sha1",
		"q-ak=AKIDEXAMPLE",
		"q-sign-time=1700000000;1700003600",
		"q-header-list=content-type;if-none-match",
		"q-url-param-list=max-keys;prefix",
		"q-signature=",
	} {
		if !strings.Contains(got, part) {
			t.Fatalf("signature %q does not contain %q", got, part)
		}
	}
}

func TestValidation(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("New() accepted empty credentials")
	}
	if err := validateStoreName("bad/name"); err == nil {
		t.Fatal("validateStoreName() accepted slash")
	}
	if err := validateKey("/absolute"); err == nil {
		t.Fatal("validateKey() accepted leading slash")
	}
}

func TestPutRejectsConflictingConditions(t *testing.T) {
	client, err := New(Config{Token: "token", ProjectID: "project", StoreName: "store"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Put(context.Background(), "key", nil, PutOptions{OnlyIfNew: true, IfMatch: "etag"})
	if err == nil {
		t.Fatal("Put() accepted mutually exclusive conditions")
	}
}
