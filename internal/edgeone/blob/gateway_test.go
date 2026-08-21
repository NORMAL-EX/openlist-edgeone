package blob

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGatewayClientObjectOperations(t *testing.T) {
	var putBody string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("key") != "database/test.gob" {
			t.Errorf("key = %q", r.URL.Query().Get("key"))
		}
		if r.URL.Query().Get("eo_token") != "preview-token" {
			t.Errorf("eo_token = %q", r.URL.Query().Get("eo_token"))
		}
		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			putBody = string(body)
			w.Header().Set("ETag", "etag-1")
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			_, _ = w.Write([]byte("stored"))
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected method %s", r.Method)
		}
	}))
	defer server.Close()

	client, err := NewGateway(GatewayConfig{URL: server.URL + "?eo_token=preview-token", Secret: "test-secret", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	etag, err := client.Put(ctx, "database/test.gob", []byte("value"), PutOptions{ContentType: "application/octet-stream"})
	if err != nil || etag != "etag-1" || putBody != "value" {
		t.Fatalf("Put() = etag %q, body %q, err %v", etag, putBody, err)
	}
	body, _, err := client.Get(ctx, "database/test.gob")
	if err != nil || string(body) != "stored" {
		t.Fatalf("Get() = %q, %v", body, err)
	}
	if err := client.Delete(ctx, "database/test.gob"); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayClientList(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/__openlist_blob/list" || r.URL.Query().Get("prefix") != "database/write-queue/" {
			t.Fatalf("unexpected request %s", r.URL.String())
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"serverTime": now.Format(time.RFC3339Nano),
			"objects": []map[string]any{{
				"key":          "database/write-queue/a.lock",
				"etag":         "etag-a",
				"lastModified": now.Add(-time.Second).Format(time.RFC3339Nano),
				"size":         12,
			}},
		})
	}))
	defer server.Close()

	client, err := NewGateway(GatewayConfig{URL: server.URL, Secret: "test-secret", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	objects, serverTime, err := client.List(context.Background(), "database/write-queue/")
	if err != nil {
		t.Fatal(err)
	}
	if !serverTime.Equal(now) || len(objects) != 1 || objects[0].Size != 12 || objects[0].ETag != "etag-a" {
		t.Fatalf("List() = %#v, %v", objects, serverTime)
	}
}

func TestNewGatewayRejectsInsecureURL(t *testing.T) {
	if _, err := NewGateway(GatewayConfig{URL: "http://example.com", Secret: "secret"}); err == nil {
		t.Fatal("NewGateway accepted an insecure URL")
	}
}

type gatewayRoundTripFunc func(*http.Request) (*http.Response, error)

func (f gatewayRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestGatewayClientRetriesNetworkError(t *testing.T) {
	attempts := 0
	client, err := NewGateway(GatewayConfig{
		URL:    "https://example.com",
		Secret: "test-secret",
		HTTPClient: &http.Client{Transport: gatewayRoundTripFunc(func(*http.Request) (*http.Response, error) {
			attempts++
			if attempts == 1 {
				return nil, io.ErrUnexpectedEOF
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("stored")),
			}, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _, err := client.Get(context.Background(), "database/test.gob")
	if err != nil || string(body) != "stored" || attempts != 2 {
		t.Fatalf("Get() = %q, attempts %d, err %v", body, attempts, err)
	}
}
