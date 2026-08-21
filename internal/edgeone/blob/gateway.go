package blob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const gatewayBodyLimit = 6 << 20

type GatewayConfig struct {
	URL        string
	Secret     string
	HTTPClient *http.Client
}

// GatewayClient accesses the project-scoped Pages Blob credential through a
// private Node function in the same EdgeOne deployment. This avoids embedding
// an account API token in the Go framework binary.
type GatewayClient struct {
	baseURL *url.URL
	secret  string
	http    *http.Client
}

func NewGateway(config GatewayConfig) (*GatewayClient, error) {
	if config.URL == "" {
		return nil, errors.New("edgeone blob gateway: URL is required")
	}
	parsed, err := url.Parse(config.URL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, errors.New("edgeone blob gateway: URL must be an absolute HTTPS URL")
	}
	if config.Secret == "" {
		return nil, errors.New("edgeone blob gateway: secret is required")
	}
	if config.HTTPClient == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSHandshakeTimeout = 30 * time.Second
		config.HTTPClient = &http.Client{Timeout: 120 * time.Second, Transport: transport}
	}
	return &GatewayClient{
		baseURL: parsed,
		secret:  config.Secret,
		http:    config.HTTPClient,
	}, nil
}

func (c *GatewayClient) Put(ctx context.Context, key string, value []byte, options PutOptions) (string, error) {
	if err := validateKey(key); err != nil {
		return "", err
	}
	if len(value) > gatewayBodyLimit {
		return "", fmt.Errorf("edgeone blob gateway: object size %d exceeds request limit %d", len(value), gatewayBodyLimit)
	}
	query := url.Values{"key": {key}}
	if options.OnlyIfNew {
		query.Set("only_if_new", "1")
	}
	if options.IfMatch != "" {
		query.Set("if_match", options.IfMatch)
	}
	headers := make(http.Header)
	if options.ContentType != "" {
		headers.Set("Content-Type", options.ContentType)
	}
	resp, err := c.doRetry(ctx, http.MethodPut, "/object", query, headers, value)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		_, _ = io.Copy(io.Discard, resp.Body)
		return "", ErrPrecondition
	}
	if !isSuccessful(resp.StatusCode) {
		return "", gatewayResponseError("PUT", resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.Header.Get("ETag"), nil
}

func (c *GatewayClient) Get(ctx context.Context, key string) ([]byte, http.Header, error) {
	if err := validateKey(key); err != nil {
		return nil, nil, err
	}
	resp, err := c.doRetry(ctx, http.MethodGet, "/object", url.Values{"key": {key}}, nil, nil)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, resp.Header.Clone(), ErrNotFound
	}
	if !isSuccessful(resp.StatusCode) {
		return nil, nil, gatewayResponseError("GET", resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, gatewayBodyLimit+1))
	if err != nil {
		return nil, nil, fmt.Errorf("edgeone blob gateway: read object: %w", err)
	}
	if len(body) > gatewayBodyLimit {
		return nil, nil, fmt.Errorf("edgeone blob gateway: response exceeds limit %d", gatewayBodyLimit)
	}
	return body, resp.Header.Clone(), nil
}

func (c *GatewayClient) Delete(ctx context.Context, key string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	resp, err := c.doRetry(ctx, http.MethodDelete, "/object", url.Values{"key": {key}}, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || isSuccessful(resp.StatusCode) {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return gatewayResponseError("DELETE", resp)
}

func (c *GatewayClient) List(ctx context.Context, prefix string) ([]ObjectInfo, time.Time, error) {
	if err := validateKey(prefix); err != nil {
		return nil, time.Time{}, err
	}
	resp, err := c.doRetry(ctx, http.MethodGet, "/list", url.Values{"prefix": {prefix}}, nil, nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer resp.Body.Close()
	if !isSuccessful(resp.StatusCode) {
		return nil, time.Time{}, gatewayResponseError("LIST", resp)
	}
	var payload struct {
		ServerTime string `json:"serverTime"`
		Objects    []struct {
			Key          string `json:"key"`
			ETag         string `json:"etag"`
			LastModified string `json:"lastModified"`
			Size         int64  `json:"size"`
		} `json:"objects"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return nil, time.Time{}, fmt.Errorf("edgeone blob gateway: decode list response: %w", err)
	}
	serverTime, err := time.Parse(time.RFC3339Nano, payload.ServerTime)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("edgeone blob gateway: invalid server time: %w", err)
	}
	objects := make([]ObjectInfo, 0, len(payload.Objects))
	for _, item := range payload.Objects {
		modified, parseErr := time.Parse(time.RFC3339Nano, item.LastModified)
		if parseErr != nil {
			return nil, time.Time{}, fmt.Errorf("edgeone blob gateway: invalid modification time for %s: %w", item.Key, parseErr)
		}
		objects = append(objects, ObjectInfo{Key: item.Key, ETag: item.ETag, LastModified: modified, Size: item.Size})
	}
	return objects, serverTime, nil
}

func (c *GatewayClient) doRetry(ctx context.Context, method, path string, query url.Values, headers http.Header, body []byte) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		resp, err := c.do(ctx, method, path, query, headers, reader)
		if err == nil && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
			return resp, nil
		}
		if err == nil && attempt == 2 {
			return resp, nil
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		lastErr = err
		if waitErr := waitGatewayRetry(ctx, time.Duration(attempt+1)*500*time.Millisecond); waitErr != nil {
			return nil, waitErr
		}
	}
	return nil, lastErr
}

func waitGatewayRetry(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *GatewayClient) do(ctx context.Context, method, path string, query url.Values, headers http.Header, body io.Reader) (*http.Response, error) {
	requestURL := *c.baseURL
	requestURL.Path = strings.TrimRight(requestURL.Path, "/") + "/__openlist_blob" + path
	mergedQuery := requestURL.Query()
	for key, values := range query {
		mergedQuery.Del(key)
		for _, value := range values {
			mergedQuery.Add(key, value)
		}
	}
	requestURL.RawQuery = mergedQuery.Encode()
	req, err := http.NewRequestWithContext(ctx, method, requestURL.String(), body)
	if err != nil {
		return nil, fmt.Errorf("edgeone blob gateway: create %s request: %w", method, err)
	}
	if headers != nil {
		req.Header = headers.Clone()
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("edgeone blob gateway: %s request: %w", method, err)
	}
	return resp, nil
}

func gatewayResponseError(operation string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return &Error{Operation: "GATEWAY " + operation, StatusCode: resp.StatusCode, Body: string(body)}
}
