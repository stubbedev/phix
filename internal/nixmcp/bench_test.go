package nixmcp

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func benchClient(body []byte) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
}

func withClient(b *testing.B, body []byte) {
	old := httpClient
	httpClient = benchClient(body)
	b.Cleanup(func() { httpClient = old })
}

func BenchmarkNoogleLoad(b *testing.B) {
	withClient(b, noogleFixture(2000))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := loadNoogle(context.Background()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNoogleSearch(b *testing.B) {
	withClient(b, noogleFixture(2000))
	noogleCache = &memo[[]map[string]any]{loader: loadNoogle}
	b.ReportAllocs()
	for b.Loop() {
		_ = searchNoogle(context.Background(), "collect", 20)
	}
}

func BenchmarkNixdevLoad(b *testing.B) {
	withClient(b, nixdevFixture(60, 3000))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := loadNixdev(context.Background()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNixdevSearch(b *testing.B) {
	withClient(b, nixdevFixture(60, 3000))
	nixdevCache = &memo[*nixdevIndex]{loader: loadNixdev}
	b.ReportAllocs()
	for b.Loop() {
		_ = searchNixdev(context.Background(), "flake packaging", 20)
	}
}

func BenchmarkDarwinParse(b *testing.B) {
	withClient(b, darwinFixture(1200))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := parseHTMLOptions(context.Background(), darwinURL, "", "", 5000); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDarwinSearch(b *testing.B) {
	withClient(b, darwinFixture(1200))
	b.ReportAllocs()
	for b.Loop() {
		_ = searchHTMLSource(context.Background(), darwinURL, "nix-darwin", "option11", 20)
	}
}

func BenchmarkHTTPGetQuery(b *testing.B) {
	withClient(b, []byte(`{}`))
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := httpGet(context.Background(), wikiAPI, map[string]string{
			"action": "query", "list": "search", "srsearch": "home manager flakes",
			"format": "json", "utf8": "1", "srlimit": "20",
		}, map[string]string{"Accept": "application/json"}, 15*time.Second); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchPackages(b *testing.B) {
	withClient(b, esPackagesFixture(100))
	channelMemo = &memo[channelData]{loader: func(context.Context) (channelData, error) {
		return channelData{resolved: map[string]string{"unstable": "latest-48-nixos-unstable"}}, nil
	}}
	b.ReportAllocs()
	for b.Loop() {
		_ = searchNixOS(context.Background(), "pkg", "packages", 100, "unstable")
	}
}
