package blob

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultSTSEndpoint = "https://blob-sts.edgeone.site/"
	strongDomainSuffix = "blob-nocache.edgeone.site"
	credentialSkew     = 5 * time.Minute
)

var (
	ErrNotFound     = errors.New("edgeone blob: object not found")
	ErrPrecondition = errors.New("edgeone blob: precondition failed")
)

type Config struct {
	Token       string
	ProjectID   string
	StoreName   string
	STSEndpoint string
	HTTPClient  *http.Client
	Now         func() time.Time
}

type PutOptions struct {
	OnlyIfNew    bool
	IfMatch      string
	ContentType  string
	CacheControl *string
}

type ObjectInfo struct {
	Key          string
	ETag         string
	LastModified time.Time
	Size         int64
}

type Client struct {
	config Config
	sts    *http.Client

	mu         sync.Mutex
	credential *credential
	domain     string
	keyPrefix  string
}

type credential struct {
	SecretID       string     `json:"tmpSecretId"`
	SecretKey      string     `json:"tmpSecretKey"`
	SessionToken   string     `json:"sessionToken"`
	ExpiredTime    int64      `json:"expiredTime"`
	AppID          string     `json:"appId"`
	ZoneID         string     `json:"zoneId"`
	ProjectID      string     `json:"projectId"`
	ResourcePrefix string     `json:"resourcePrefix"`
	COSMainland    *cosTarget `json:"cosMainland"`
	COSOverseas    *cosTarget `json:"cosOverseas"`
	EdgeRegion     string     `json:"-"`
}

type cosTarget struct {
	Bucket string `json:"bucket"`
	Region string `json:"region"`
}

type Error struct {
	Operation  string
	StatusCode int
	Body       string
}

func (e *Error) Error() string {
	return fmt.Sprintf("edgeone blob %s failed with status %d: %s", e.Operation, e.StatusCode, e.Body)
}

func New(config Config) (*Client, error) {
	if config.Token == "" {
		return nil, errors.New("edgeone blob: token is required")
	}
	if config.ProjectID == "" {
		return nil, errors.New("edgeone blob: project ID is required")
	}
	if config.StoreName == "" {
		config.StoreName = "openlist"
	}
	if err := validateStoreName(config.StoreName); err != nil {
		return nil, err
	}
	if config.STSEndpoint == "" {
		config.STSEndpoint = defaultSTSEndpoint
	}
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	stsClient := config.HTTPClient
	if config.HTTPClient.Transport == nil {
		// The China STS endpoint intermittently closes negotiated HTTP/2
		// connections with EOF. Its HTTP/1.1 path is stable.
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.ForceAttemptHTTP2 = false
		stsClient = &http.Client{Timeout: config.HTTPClient.Timeout, Transport: transport}
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Client{config: config, sts: stsClient}, nil
}

func NewFromEnv() (*Client, error) {
	token := firstNonEmpty(os.Getenv("EDGEONE_BLOB_TOKEN"), os.Getenv("PAGES_BLOB_DEPLOY_CREDENTIAL"))
	projectID := firstNonEmpty(os.Getenv("EDGEONE_PROJECT_ID"), os.Getenv("PAGES_PROJECT_ID"))
	return New(Config{
		Token:     token,
		ProjectID: projectID,
		StoreName: firstNonEmpty(os.Getenv("EDGEONE_BLOB_STORE"), "openlist"),
	})
}

func (c *Client) Put(ctx context.Context, key string, value []byte, options PutOptions) (string, error) {
	if err := validateKey(key); err != nil {
		return "", err
	}
	if options.OnlyIfNew && options.IfMatch != "" {
		return "", errors.New("edgeone blob: OnlyIfNew and IfMatch are mutually exclusive")
	}
	headers := make(http.Header)
	if options.OnlyIfNew {
		headers.Set("If-None-Match", "*")
		// EdgeOne's current COS gateway accepts If-None-Match but may ignore it
		// for PUT. The COS-native overwrite guard provides the same create-only
		// semantic and is included alongside it for compatibility.
		headers.Set("x-cos-forbid-overwrite", "true")
	}
	if options.IfMatch != "" {
		headers.Set("If-Match", options.IfMatch)
	}
	if options.ContentType != "" {
		headers.Set("Content-Type", options.ContentType)
	}
	if options.CacheControl == nil {
		headers.Set("Cache-Control", "max-age=0, stale-while-revalidate=60")
	} else if *options.CacheControl != "" {
		headers.Set("Cache-Control", *options.CacheControl)
	}
	resp, err := c.do(ctx, http.MethodPut, key, nil, headers, bytes.NewReader(value))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed || (options.OnlyIfNew && resp.StatusCode == http.StatusConflict) {
		_, _ = io.Copy(io.Discard, resp.Body)
		return "", ErrPrecondition
	}
	if !isSuccessful(resp.StatusCode) {
		return "", responseError("PUT", resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.Header.Get("ETag"), nil
}

func (c *Client) Get(ctx context.Context, key string) ([]byte, http.Header, error) {
	if err := validateKey(key); err != nil {
		return nil, nil, err
	}
	resp, err := c.do(ctx, http.MethodGet, key, nil, nil, nil)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, resp.Header.Clone(), ErrNotFound
	}
	if !isSuccessful(resp.StatusCode) {
		return nil, nil, responseError("GET", resp)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("edgeone blob: read object: %w", err)
	}
	return body, resp.Header.Clone(), nil
}

func (c *Client) Delete(ctx context.Context, key string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodDelete, key, nil, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || isSuccessful(resp.StatusCode) {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return responseError("DELETE", resp)
}

func (c *Client) List(ctx context.Context, prefix string) ([]ObjectInfo, time.Time, error) {
	if err := validateKey(prefix); err != nil {
		return nil, time.Time{}, err
	}
	_, _, objectPrefix, err := c.requestContext(ctx, prefix)
	if err != nil {
		return nil, time.Time{}, err
	}
	storePrefix := strings.TrimSuffix(objectPrefix, prefix)
	marker := ""
	var result []ObjectInfo
	var serverTime time.Time
	for {
		query := url.Values{"prefix": {objectPrefix}, "max-keys": {"1000"}}
		if marker != "" {
			query.Set("marker", marker)
		}
		resp, err := c.doBucket(ctx, http.MethodGet, query)
		if err != nil {
			return nil, time.Time{}, err
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, time.Time{}, fmt.Errorf("edgeone blob: read list response: %w", readErr)
		}
		if !isSuccessful(resp.StatusCode) {
			return nil, time.Time{}, &Error{Operation: "LIST", StatusCode: resp.StatusCode, Body: string(body)}
		}
		if parsed, parseErr := http.ParseTime(resp.Header.Get("Date")); parseErr == nil {
			serverTime = parsed
		}
		var page struct {
			IsTruncated bool   `xml:"IsTruncated"`
			NextMarker  string `xml:"NextMarker"`
			Contents    []struct {
				Key          string    `xml:"Key"`
				ETag         string    `xml:"ETag"`
				LastModified time.Time `xml:"LastModified"`
				Size         int64     `xml:"Size"`
			} `xml:"Contents"`
		}
		if err := xml.Unmarshal(body, &page); err != nil {
			return nil, time.Time{}, fmt.Errorf("edgeone blob: decode list response: %w", err)
		}
		for _, object := range page.Contents {
			key := strings.TrimPrefix(object.Key, storePrefix)
			result = append(result, ObjectInfo{Key: key, ETag: object.ETag, LastModified: object.LastModified, Size: object.Size})
		}
		if !page.IsTruncated {
			break
		}
		marker = page.NextMarker
		if marker == "" && len(page.Contents) > 0 {
			marker = page.Contents[len(page.Contents)-1].Key
		}
		if marker == "" {
			return nil, time.Time{}, errors.New("edgeone blob: truncated list response has no next marker")
		}
	}
	if serverTime.IsZero() {
		serverTime = c.config.Now().UTC()
	}
	return result, serverTime, nil
}

func (c *Client) doBucket(ctx context.Context, method string, query url.Values) (*http.Response, error) {
	cred, domain, _, err := c.requestContext(ctx, "_")
	if err != nil {
		return nil, err
	}
	headers := make(http.Header)
	headers.Set("Authorization", sign(signInput{
		Method: method, Path: "/", Query: query, Headers: headers,
		SecretID: cred.SecretID, SecretKey: cred.SecretKey, Now: c.config.Now(),
	}))
	if cred.SessionToken != "" {
		headers.Set("x-cos-security-token", cred.SessionToken)
	}
	requestURL := domain + "/"
	if len(query) > 0 {
		requestURL += "?" + canonicalQuery(query)
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("edgeone blob: create bucket request: %w", err)
	}
	req.Header = headers
	resp, err := c.config.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("edgeone blob: %s bucket request: %w", method, err)
	}
	return resp, nil
}

func (c *Client) do(ctx context.Context, method, key string, query url.Values, headers http.Header, body io.Reader) (*http.Response, error) {
	cred, domain, objectKey, err := c.requestContext(ctx, key)
	if err != nil {
		return nil, err
	}
	requestURL := domain + "/" + encodePath(objectKey)
	if len(query) > 0 {
		requestURL += "?" + canonicalQuery(query)
	}
	if headers == nil {
		headers = make(http.Header)
	} else {
		headers = headers.Clone()
	}
	authorization := sign(signInput{
		Method:    method,
		Path:      "/" + objectKey,
		Query:     query,
		Headers:   headers,
		SecretID:  cred.SecretID,
		SecretKey: cred.SecretKey,
		Now:       c.config.Now(),
	})
	headers.Set("Authorization", authorization)
	if cred.SessionToken != "" {
		headers.Set("x-cos-security-token", cred.SessionToken)
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, body)
	if err != nil {
		return nil, fmt.Errorf("edgeone blob: create request: %w", err)
	}
	req.Header = headers
	resp, err := c.config.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("edgeone blob: %s request: %w", method, err)
	}
	return resp, nil
}

func (c *Client) requestContext(ctx context.Context, key string) (credential, string, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.credential == nil || time.Unix(c.credential.ExpiredTime, 0).Sub(c.config.Now()) < credentialSkew {
		cred, err := c.fetchCredential(ctx)
		if err != nil {
			return credential{}, "", "", err
		}
		c.credential = &cred
		if err := c.initializeTarget(cred); err != nil {
			c.credential = nil
			return credential{}, "", "", err
		}
	}
	objectKey := strings.Trim(c.keyPrefix, "/") + "/" + c.config.StoreName + "/" + strings.TrimLeft(key, "/")
	return *c.credential, c.domain, objectKey, nil
}

func (c *Client) fetchCredential(ctx context.Context) (credential, error) {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		cred, err := c.fetchCredentialOnce(ctx)
		if err == nil {
			return cred, nil
		}
		lastErr = err
		var responseErr *Error
		if errors.As(err, &responseErr) && responseErr.StatusCode < 500 && responseErr.StatusCode != http.StatusTooManyRequests {
			break
		}
		if attempt < 3 {
			timer := time.NewTimer(time.Duration(attempt) * 500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return credential{}, fmt.Errorf("edgeone blob: obtain credential: %w", ctx.Err())
			case <-timer.C:
			}
		}
	}
	return credential{}, lastErr
}

func (c *Client) fetchCredentialOnce(ctx context.Context) (credential, error) {
	payload, err := json.Marshal(map[string]string{"ProjectId": c.config.ProjectID})
	if err != nil {
		return credential{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.STSEndpoint, bytes.NewReader(payload))
	if err != nil {
		return credential{}, fmt.Errorf("edgeone blob: create credential request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.config.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Env", "prod")
	resp, err := c.sts.Do(req)
	if err != nil {
		return credential{}, fmt.Errorf("edgeone blob: obtain credential: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return credential{}, fmt.Errorf("edgeone blob: read credential response: %w", err)
	}
	if !isSuccessful(resp.StatusCode) {
		return credential{}, &Error{Operation: "STS", StatusCode: resp.StatusCode, Body: string(body)}
	}
	var envelope struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return credential{}, fmt.Errorf("edgeone blob: decode credential envelope: %w", err)
	}
	if envelope.Code != 0 {
		return credential{}, fmt.Errorf("edgeone blob: credential exchange failed (%d): %s", envelope.Code, envelope.Msg)
	}
	raw := body
	if len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		raw = envelope.Data
	}
	var cred credential
	if err := json.Unmarshal(raw, &cred); err != nil {
		return credential{}, fmt.Errorf("edgeone blob: decode credential: %w", err)
	}
	cred.EdgeRegion = resp.Header.Get("X-Edge-Region")
	if cred.SecretID == "" || cred.SecretKey == "" || cred.SessionToken == "" || cred.ExpiredTime == 0 {
		return credential{}, errors.New("edgeone blob: incomplete STS credential")
	}
	return cred, nil
}

func (c *Client) initializeTarget(cred credential) error {
	// EdgeOne's public Blob gateway currently strips or ignores conditional PUT
	// headers in the China service. STS also provides the underlying COS target;
	// using that origin keeps the same short-lived, prefix-scoped credentials and
	// storage quota while preserving COS ETag/precondition semantics.
	target := cred.COSMainland
	if cred.EdgeRegion != "CN" && cred.COSOverseas != nil {
		target = cred.COSOverseas
	}
	if target == nil {
		target = cred.COSOverseas
	}
	if target != nil && target.Bucket != "" && target.Region != "" {
		c.domain = "https://" + target.Bucket + ".cos." + target.Region + ".myqcloud.com"
		c.keyPrefix = strings.TrimSuffix(strings.TrimSuffix(cred.ResourcePrefix, "*"), "/")
		if c.keyPrefix == "" {
			return errors.New("edgeone blob: STS credential does not contain a resource prefix")
		}
		return nil
	}

	parts := make([]string, 0, 3)
	for _, part := range []string{cred.AppID, cred.ZoneID, cred.ProjectID} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) < 2 && cred.ResourcePrefix != "" {
		prefixParts := strings.FieldsFunc(strings.TrimSuffix(strings.TrimSuffix(cred.ResourcePrefix, "*"), "/"), func(r rune) bool { return r == '/' })
		if len(prefixParts) >= 2 {
			parts = prefixParts[:min(3, len(prefixParts))]
		}
	}
	if len(parts) < 2 {
		return errors.New("edgeone blob: STS credential does not contain a tenant subdomain")
	}
	c.domain = "https://" + strings.Join(parts, "-") + "." + strongDomainSuffix
	c.keyPrefix = strings.TrimSuffix(strings.TrimSuffix(cred.ResourcePrefix, "*"), "/")
	if c.keyPrefix == "" {
		return errors.New("edgeone blob: STS credential does not contain a resource prefix")
	}
	return nil
}

type signInput struct {
	Method    string
	Path      string
	Query     url.Values
	Headers   http.Header
	SecretID  string
	SecretKey string
	Now       time.Time
}

func sign(input signInput) string {
	start := input.Now.Unix()
	keyTime := strconv.FormatInt(start, 10) + ";" + strconv.FormatInt(start+3600, 10)
	headerPairs := canonicalHeaderPairs(input.Headers)
	queryPairs := canonicalQueryPairs(input.Query)
	formatString := strings.ToLower(input.Method) + "\n" + input.Path + "\n" + joinPairs(queryPairs) + "\n" + joinPairs(headerPairs) + "\n"
	stringToSign := "sha1\n" + keyTime + "\n" + sha1Hex([]byte(formatString)) + "\n"
	signingKey := hmacSHA1Hex([]byte(input.SecretKey), []byte(keyTime))
	signature := hmacSHA1Hex([]byte(signingKey), []byte(stringToSign))
	return strings.Join([]string{
		"q-sign-algorithm=sha1",
		"q-ak=" + input.SecretID,
		"q-sign-time=" + keyTime,
		"q-key-time=" + keyTime,
		"q-header-list=" + joinNames(headerPairs),
		"q-url-param-list=" + joinNames(queryPairs),
		"q-signature=" + signature,
	}, "&")
}

type pair struct{ key, value string }

func canonicalHeaderPairs(headers http.Header) []pair {
	pairs := make([]pair, 0, len(headers))
	for key, values := range headers {
		key = strings.ToLower(key)
		if !signableHeader(key) || len(values) == 0 {
			continue
		}
		pairs = append(pairs, pair{key: key, value: values[0]})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].key < pairs[j].key })
	return pairs
}

func canonicalQueryPairs(values url.Values) []pair {
	pairs := make([]pair, 0, len(values))
	for key, entries := range values {
		if len(entries) == 0 {
			pairs = append(pairs, pair{key: key})
			continue
		}
		for _, value := range entries {
			pairs = append(pairs, pair{key: key, value: value})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].key == pairs[j].key {
			return pairs[i].value < pairs[j].value
		}
		return pairs[i].key < pairs[j].key
	})
	return pairs
}

func signableHeader(key string) bool {
	if key == "host" || key == "x-cos-security-token" {
		return false
	}
	if strings.HasPrefix(key, "x-cos-") {
		return true
	}
	switch key {
	case "cache-control", "content-disposition", "content-encoding", "content-length", "content-md5", "content-type", "expect", "expires", "if-match", "if-modified-since", "if-none-match", "if-unmodified-since", "origin", "range", "transfer-encoding":
		return true
	default:
		return false
	}
}

func joinPairs(pairs []pair) string {
	parts := make([]string, len(pairs))
	for i, item := range pairs {
		parts[i] = percentEncode(item.key) + "=" + percentEncode(item.value)
	}
	return strings.Join(parts, "&")
}

func joinNames(pairs []pair) string {
	names := make([]string, len(pairs))
	for i, item := range pairs {
		names[i] = percentEncode(item.key)
	}
	return strings.Join(names, ";")
}

func canonicalQuery(values url.Values) string { return joinPairs(canonicalQueryPairs(values)) }

func encodePath(value string) string {
	parts := strings.Split(value, "/")
	for i := range parts {
		parts[i] = percentEncode(parts[i])
	}
	return strings.Join(parts, "/")
}

func percentEncode(value string) string {
	const hexChars = "0123456789ABCDEF"
	var builder strings.Builder
	for _, b := range []byte(value) {
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' || b == '.' || b == '~' {
			builder.WriteByte(b)
		} else {
			builder.WriteByte('%')
			builder.WriteByte(hexChars[b>>4])
			builder.WriteByte(hexChars[b&15])
		}
	}
	return builder.String()
}

func sha1Hex(value []byte) string {
	sum := sha1.Sum(value)
	return hex.EncodeToString(sum[:])
}

func hmacSHA1Hex(key, value []byte) string {
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(value)
	return hex.EncodeToString(mac.Sum(nil))
}

func responseError(operation string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return &Error{Operation: operation, StatusCode: resp.StatusCode, Body: string(body)}
}

func isSuccessful(status int) bool { return status >= 200 && status < 300 }

func validateStoreName(name string) error {
	if name == "" || len([]byte(name)) > 64 {
		return errors.New("edgeone blob: store name must contain 1-64 bytes")
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return errors.New("edgeone blob: store name contains an invalid character")
		}
	}
	return nil
}

func validateKey(key string) error {
	if key == "" || strings.HasPrefix(key, "/") || len([]byte(key)) > 600 {
		return errors.New("edgeone blob: key must contain 1-600 bytes and must not start with a slash")
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
