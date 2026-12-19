package nixmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/stubbedev/phix/internal/version"
)

const (
	nixosAPI       = "https://search.nixos.org/backend"
	darwinURL      = "https://nix-darwin.github.io/nix-darwin/manual/index.html"
	flakehubAPI    = "https://api.flakehub.com"
	flakehubWeb    = "https://flakehub.com"
	wikiAPI        = "https://wiki.nixos.org/w/api.php"
	wikiPageBase   = "https://wiki.nixos.org/wiki/"
	nixdevBaseURL  = "https://nix.dev"
	nixdevIndexURL = nixdevBaseURL + "/searchindex.js"
	noogleAPI      = "https://noogle.dev/api/v1/data"
	nixhubAPI      = "https://search.devbox.sh"
	cacheNixosOrg  = "https://cache.nixos.org"
	githubCommits  = "https://api.github.com/repos/NixOS/nixpkgs/commits/"
	nixvimSearch   = "https://nix-community.github.io/nixvim/search/"

	headerAccept        = "Accept"
	headerUserAgent     = "User-Agent"
	headerContentType   = "Content-Type"
	headerAuthorization = "Authorization"
	mimeJSON            = "application/json"
	mimeGitHubJSON      = "application/vnd.github+json"

	maxBodyBytes = 64 << 20

	shortTimeout = 5 * time.Second
	apiTimeout   = 15 * time.Second
	pageTimeout  = 30 * time.Second
	bulkTimeout  = 60 * time.Second
)

type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

func NewHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
	}
}

var (
	userAgent    = serverName + "/" + version.Version
	plainHeader  = http.Header{headerUserAgent: {userAgent}}
	jsonHeader   = http.Header{headerUserAgent: {userAgent}, headerAccept: {mimeJSON}}
	githubHeader = http.Header{headerUserAgent: {userAgent}, headerAccept: {mimeGitHubJSON}}
)

type call struct {
	method  string
	url     string
	query   url.Values
	header  http.Header
	body    []byte
	timeout time.Duration
}

func get(rawURL string, query url.Values, header http.Header, timeout time.Duration) call {
	return call{method: http.MethodGet, url: rawURL, query: query, header: header, timeout: timeout}
}

func (c call) target() string {
	if len(c.query) == 0 {
		return c.url
	}
	return c.url + "?" + c.query.Encode()
}

func (s *Server) fetch(ctx context.Context, c call, read func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var body io.Reader
	if c.body != nil {
		body = bytes.NewReader(c.body)
	}
	req, err := http.NewRequestWithContext(ctx, c.method, c.target(), body)
	if err != nil {
		return fmt.Errorf("building the request to %s: %w", c.url, err)
	}
	req.Header = c.header
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return &statusError{status: resp.StatusCode}
	}
	return read(io.LimitReader(resp.Body, maxBodyBytes))
}

func (s *Server) fetchJSON(ctx context.Context, c call, out any) error {
	return s.fetch(ctx, c, func(r io.Reader) error {
		if err := json.NewDecoder(r).Decode(out); err != nil {
			return fmt.Errorf("decoding the response from %s: %w", c.url, err)
		}
		return nil
	})
}
