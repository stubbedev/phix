package nixmcp

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	fileScheme       = "file"
	rootsTimeout     = 5 * time.Second
	rootsRemovedFrom = "2026-07-28"
	currentDir       = "."
)

type mcpRoot struct{ URI string }

func (r mcpRoot) path() string {
	if u, err := url.Parse(r.URI); err == nil && u.Scheme == fileScheme && u.Path != "" {
		return u.Path
	}
	return r.URI
}

var rootHeaders = []string{"X-Repo-Root", "X-Mcp-Roots", "X-Mcp-Root", "Mcp-Roots", "Mcp-Root"}

func parseRootHeaders(h http.Header) []mcpRoot {
	var roots []mcpRoot
	for _, name := range rootHeaders {
		for _, v := range h.Values(name) {
			for part := range strings.SplitSeq(v, ",") {
				if uri := strings.TrimSpace(part); uri != "" {
					roots = append(roots, mcpRoot{URI: uri})
				}
			}
		}
	}
	return roots
}

type rootLister interface {
	roots(ctx context.Context) []mcpRoot
}

type requestRoots struct{ req *mcp.CallToolRequest }

func (r requestRoots) roots(ctx context.Context) []mcpRoot {
	if r.req.Extra != nil && r.req.Extra.Header != nil {
		if roots := parseRootHeaders(r.req.Extra.Header); len(roots) > 0 {
			return roots
		}
	}
	if r.req.Session == nil || !rootsAllowed(r.req.Session.InitializeParams()) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, rootsTimeout)
	defer cancel()
	res, err := r.req.Session.ListRoots(ctx, &mcp.ListRootsParams{}) //nolint:staticcheck
	if err != nil {
		logf("listing the client's roots: %v", err)
		return nil
	}
	out := make([]mcpRoot, 0, len(res.Roots))
	for _, root := range res.Roots {
		out = append(out, mcpRoot{URI: root.URI})
	}
	return out
}

func rootDir(ctx context.Context, roots rootLister, explicit string) string {
	if explicit != "" {
		return explicit
	}
	for _, r := range roots.roots(ctx) {
		if p := r.path(); p != "" {
			return p
		}
	}
	return currentDir
}

func rootsAllowed(ip *mcp.InitializeParams) bool {
	if ip == nil || ip.Capabilities == nil || ip.ProtocolVersion >= rootsRemovedFrom {
		return false
	}
	return ip.Capabilities.RootsV2 != nil //nolint:staticcheck
}
