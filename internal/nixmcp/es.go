package nixmcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

const (
	esTimeout = 10 * time.Second

	fieldType               = "type"
	fieldPackagePname       = "package_pname"
	fieldPackageAttrName    = "package_attr_name"
	fieldPackageDescription = "package_description"
	fieldPackagePrograms    = "package_programs"
	fieldOptionName         = "option_name"
	fieldOptionDescription  = "option_description"
	fieldFlakeName          = "flake_name"
	fieldFlakeDescription   = "flake_description"

	docTypePackage           = "package"
	docTypeOption            = "option"
	docTypeHomeManagerOption = "home-manager-option"

	esSearchEndpoint = "_search"
	esCountEndpoint  = "_count"
	esAliasesURL     = nixosAPI + "/_cat/aliases"
)

var esHeader = http.Header{
	headerUserAgent:     {userAgent},
	headerContentType:   {mimeJSON},
	headerAuthorization: {"Basic " + base64.StdEncoding.EncodeToString([]byte("aWVSALXpZv:X8gPHnzL52wFEekuxsfQ9cSh"))},
}

type esClause map[string]any

type esBool struct {
	Must               []esClause `json:"must,omitempty"`
	Should             []esClause `json:"should,omitempty"`
	Filter             []esClause `json:"filter,omitempty"`
	MinimumShouldMatch int        `json:"minimum_should_match,omitempty"`
}

func (b esBool) clause() esClause { return esClause{"bool": b} }

type esBoosted struct {
	Query any     `json:"query,omitempty"`
	Value any     `json:"value,omitempty"`
	Boost float64 `json:"boost"`
}

func esTerm(field, value string) esClause { return esClause{"term": esClause{field: value}} }

func esMatch(field, query string) esClause { return esClause{"match": esClause{field: query}} }

func esMatchBoost(field, query string, boost float64) esClause {
	return esClause{"match": esClause{field: esBoosted{Query: query, Boost: boost}}}
}

func esWildcard(field, value string) esClause { return esClause{"wildcard": esClause{field: value}} }

func esWildcardBoost(field, value string, boost float64) esClause {
	return esClause{"wildcard": esClause{field: esBoosted{Value: value, Boost: boost}}}
}

func esPrefixBoost(field, value string, boost float64) esClause {
	return esClause{"prefix": esClause{field: esBoosted{Value: value, Boost: boost}}}
}

func esMatchAll() esClause { return esClause{"match_all": esClause{}} }

func esTypeIs(docType string) esClause { return esTerm(fieldType, docType) }

type esSearchRequest struct {
	Query          esClause `json:"query"`
	Size           int      `json:"size"`
	TrackTotalHits bool     `json:"track_total_hits,omitempty"`
}

type esCountRequest struct {
	Query esClause `json:"query"`
}

type esSource struct {
	PackagePname       string     `json:"package_pname"`
	PackageAttrName    string     `json:"package_attr_name"`
	PackagePversion    string     `json:"package_pversion"`
	PackageDescription string     `json:"package_description"`
	PackageHomepage    stringList `json:"package_homepage"`
	PackageLicenseSet  stringList `json:"package_license_set"`
	PackagePrograms    stringList `json:"package_programs"`
	OptionName         string     `json:"option_name"`
	OptionType         string     `json:"option_type"`
	OptionDescription  string     `json:"option_description"`
	OptionDefault      string     `json:"option_default"`
	OptionExample      string     `json:"option_example"`
	FlakeName          string     `json:"flake_name"`
	FlakeDescription   string     `json:"flake_description"`
	FlakeResolved      *struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		URL   string `json:"url"`
	} `json:"flake_resolved"`
}

type esHits struct {
	Total struct {
		Value int64 `json:"value"`
	} `json:"total"`
	Hits []esHit `json:"hits"`
}

type esHit struct {
	Source esSource `json:"_source"`
}

type stringList []string

func (l *stringList) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*l = stringList{s}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(l))
}

func esCall(index, endpoint string, payload any) (call, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return call{}, fmt.Errorf("encoding the %s query for %s: %w", endpoint, index, err)
	}
	return call{
		method:  http.MethodPost,
		url:     nixosAPI + "/" + index + "/" + endpoint,
		header:  esHeader,
		body:    body,
		timeout: esTimeout,
	}, nil
}

func (s *Server) esSearch(ctx context.Context, index string, req esSearchRequest) (esHits, error) {
	c, err := esCall(index, esSearchEndpoint, req)
	if err != nil {
		return esHits{}, err
	}
	var resp struct {
		Hits esHits `json:"hits"`
	}
	if err := s.fetchJSON(ctx, c, &resp); err != nil {
		return esHits{}, err
	}
	return resp.Hits, nil
}

func (s *Server) esQuery(ctx context.Context, index string, query esClause, size int) ([]esHit, error) {
	hits, err := s.esSearch(ctx, index, esSearchRequest{Query: query, Size: size})
	if err != nil {
		return nil, upstreamError(nixosSearchService, err)
	}
	return hits.Hits, nil
}

func (s *Server) esCount(ctx context.Context, index string, query esClause) (int64, error) {
	c, err := esCall(index, esCountEndpoint, esCountRequest{Query: query})
	if err != nil {
		return 0, err
	}
	var resp struct {
		Count int64 `json:"count"`
	}
	if err := s.fetchJSON(ctx, c, &resp); err != nil {
		return 0, err
	}
	return resp.Count, nil
}
