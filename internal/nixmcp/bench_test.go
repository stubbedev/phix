package nixmcp

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type benchDoer string

func (d benchDoer) Do(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(d)))}, nil
}

func benchServer(body []byte) *Server {
	clock := &fakeClock{t: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	s := New(Effects{HTTP: benchDoer(body), Runner: &fakeRunner{}, Now: clock.now})
	s.channels = newMemo(cacheTTL, clock.now, func(context.Context) (channelData, error) {
		return channelData{resolved: map[string]string{channelUnstable: testIndex}}, nil
	})
	return s
}

func BenchmarkNoogleLoad(b *testing.B) {
	s := benchServer(noogleFixture(2000))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.loadNoogle(context.Background()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNoogleSearch(b *testing.B) {
	s := benchServer(noogleFixture(2000))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.searchNoogle(context.Background(), searchCmd{query: "collect", limit: 20}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNixdevLoad(b *testing.B) {
	s := benchServer(nixdevFixture(60, 3000))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.loadNixdev(context.Background()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNixdevSearch(b *testing.B) {
	s := benchServer(nixdevFixture(60, 3000))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.searchNixdev(context.Background(), searchCmd{query: "flake packaging", limit: 20}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDarwinParse(b *testing.B) {
	s := benchServer(darwinFixture(1200))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.loadDarwinOptions(context.Background()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDarwinSearch(b *testing.B) {
	s := benchServer(darwinFixture(1200))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.searchDarwin(context.Background(), searchCmd{query: "option11", limit: 20}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHTTPGetQuery(b *testing.B) {
	s := benchServer([]byte(`{}`))
	b.ReportAllocs()
	for b.Loop() {
		c := get(wikiAPI, url.Values{
			"action": {"query"}, "list": {"search"}, "srsearch": {"home manager flakes"},
			"format": {"json"}, "utf8": {"1"}, "srlimit": {"20"},
		}, jsonHeader, apiTimeout)
		if err := s.fetch(context.Background(), c, func(r io.Reader) error {
			_, err := io.Copy(io.Discard, r)
			return err
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchPackages(b *testing.B) {
	s := benchServer(esPackagesFixture(100))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.searchNixOS(context.Background(), searchCmd{kind: searchPackages, query: "pkg", limit: 100, channel: channelUnstable}); err != nil {
			b.Fatal(err)
		}
	}
}
