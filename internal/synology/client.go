package synology

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const maxResponseSize = 8 << 20

// Client is owned by a single polling goroutine. Logout must follow polling.
type Client struct {
	endpoint   string
	http       *http.Client
	username   string
	password   string
	sid        string
	nextLogin  time.Time
	loginDelay time.Duration
}

func New(origin *url.URL, username, password, caFile string, timeout time.Duration) (*Client, error) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("DSM_CA_FILE must point to a readable PEM file")
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("cannot load the system trust store")
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("DSM_CA_FILE contains no valid PEM certificates")
		}
		tlsConfig.RootCAs = roots
	}
	endpoint := *origin
	endpoint.Path = "/webapi/entry.cgi"
	return &Client{
		endpoint: endpoint.String(),
		username: username,
		password: password,
		http: &http.Client{
			Timeout: timeout,
			// Use a direct connection to DSM and decline all redirects.
			Transport: &http.Transport{
				TLSClientConfig: tlsConfig,
				IdleConnTimeout: 90 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// requestError contains only method names and safe diagnostics, never the URL,
// form values, raw response or errors that may include connection details.
type requestError struct {
	method    string
	reason    string
	httpCode  int
	dsmCode   int
	retryable bool
}

func (e *requestError) Error() string {
	switch {
	case e.httpCode != 0:
		return fmt.Sprintf("%s: HTTP %d", e.method, e.httpCode)
	case e.dsmCode != 0:
		return fmt.Sprintf("%s: DSM error %d", e.method, e.dsmCode)
	default:
		return e.method + ": " + e.reason
	}
}

func (c *Client) call(ctx context.Context, api, method, version string, form url.Values) (json.RawMessage, error) {
	form.Set("api", api)
	form.Set("method", method)
	form.Set("version", version)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, &requestError{method: method, reason: "cannot construct request"}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, safeTransportError(method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &requestError{
			method: method, httpCode: resp.StatusCode,
			retryable: resp.StatusCode == 408 || resp.StatusCode >= 500,
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return nil, safeTransportError(method, err)
	}
	if len(body) > maxResponseSize {
		return nil, &requestError{method: method, reason: "response too large"}
	}
	var out struct {
		Success *bool
		Data    json.RawMessage
		Error   struct{ Code int }
	}
	if json.Unmarshal(body, &out) != nil || out.Success == nil {
		return nil, &requestError{method: method, reason: "invalid DSM response"}
	}
	if !*out.Success {
		return nil, &requestError{method: method, dsmCode: out.Error.Code, reason: "DSM rejected the request"}
	}
	return out.Data, nil
}

func safeTransportError(method string, err error) error {
	var certErr *tls.CertificateVerificationError
	var netErr net.Error
	switch {
	case errors.As(err, &certErr):
		return &requestError{method: method, reason: "TLS certificate verification failed"}
	case errors.Is(err, context.Canceled):
		return &requestError{method: method, reason: "request canceled"}
	case errors.As(err, &netErr) && netErr.Timeout():
		return &requestError{method: method, reason: "request timed out", retryable: true}
	default:
		return &requestError{method: method, reason: "connection or response read failed", retryable: true}
	}
}
