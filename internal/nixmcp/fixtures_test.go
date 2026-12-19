package nixmcp

import (
	"encoding/json"
	"fmt"
	"strings"
)

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func noogleFixture(n int) []byte {
	docs := make([]map[string]any, n)
	for i := range docs {
		path := []string{"lib", fmt.Sprintf("group%d", i%40), fmt.Sprintf("fn%d", i)}
		position := map[string]any{"file": fmt.Sprintf("/nix/store/aaaa-source/lib/group%d.nix", i%40), "line": i + 1, "column": 3}
		var primop any
		if i%7 == 0 {
			primop = map[string]any{"name": fmt.Sprintf("fn%d", i), "args": []string{"e1", "e2"}, "experimental": false, "arity": 2}
		}
		var signature any
		if i%3 == 0 {
			signature = fmt.Sprintf("fn%d :: a -> [a] -> b\n", i)
		}
		docs[i] = map[string]any{
			"meta": map[string]any{
				"title":           strings.Join(path, "."),
				"path":            path,
				"aliases":         [][]string{{"lib", fmt.Sprintf("fn%d", i)}, {"pkgs", "lib", fmt.Sprintf("fn%d", i)}},
				"signature":       signature,
				"is_primop":       primop != nil,
				"primop_meta":     primop,
				"is_functor":      nil,
				"attr_position":   position,
				"attr_expr":       fmt.Sprintf("fn%d = x: x;", i),
				"lambda_position": position,
				"lambda_expr":     "x: x",
				"count_applied":   0,
				"content_meta":    map[string]any{"position": position, "path": path, "pos_type": "Lambda"},
			},
			"content": map[string]any{
				"content": fmt.Sprintf("\nApply fn%d to each element of a list and <b>collect</b> the results.\n\n# Inputs\n\n`x`\n\n: The value\n\n# Type\n\n```\nfn%d :: a -> b\n```\n", i, i),
				"source":  map[string]any{"position": position, "path": path, "pos_type": "Lambda"},
			},
		}
	}
	return mustJSON(map[string]any{
		"data":         docs,
		"builtinTypes": map[string]any{"int": map[string]any{"name": "int"}},
		"upstreamInfo": map[string]any{"rev": "deadbeef"},
		"nixInfo":      map[string]any{"version": "2.30"},
	})
}

func nixdevFixture(docs, terms int) []byte {
	docnames := make([]string, docs)
	titles := make([]string, docs)
	filenames := make([]string, docs)
	for i := range docs {
		docnames[i] = fmt.Sprintf("tutorials/topic-%d", i)
		titles[i] = fmt.Sprintf("Topic %d: packaging and flakes", i)
		filenames[i] = docnames[i] + ".md"
	}
	termMap := make(map[string]any, terms)
	titleTerms := make(map[string]any, terms/4)
	for i := range terms {
		term := fmt.Sprintf("term%dflake", i)
		if i%2 == 0 {
			termMap[term] = i % docs
		} else {
			termMap[term] = []int{i % docs, (i + 1) % docs, (i + 7) % docs}
		}
		if i%4 == 0 {
			titleTerms[term] = i % docs
		}
	}
	index := mustJSON(map[string]any{
		"alltitles":    map[string]any{"Topic": [][]any{{0, "topic"}}},
		"docnames":     docnames,
		"envversion":   map[string]any{"sphinx": 64},
		"filenames":    filenames,
		"indexentries": map[string]any{},
		"objects":      map[string]any{},
		"objnames":     map[string]any{},
		"objtypes":     map[string]any{},
		"terms":        termMap,
		"titles":       titles,
		"titleterms":   titleTerms,
	})
	return []byte("Search.setIndex(" + string(index) + ")")
}

func darwinFixture(n int) []byte {
	var b strings.Builder
	b.WriteString("<!DOCTYPE html><html><head><title>nix-darwin</title></head><body><div class=\"book\"><h2>Options</h2><div class=\"variablelist\"><dl class=\"variablelist\">\n")
	for i := range n {
		name := fmt.Sprintf("group%d.option%d.enable", i%30, i)
		fmt.Fprintf(&b, `<dt>
 <span class="term">
 <a id="opt-%[1]s"></a><a class="term" href="#opt-%[1]s"><code class="option">%[1]s</code>
  </a>
 </span>
</dt>
<dd>
<p>Whether to enable option %[2]d and the <span class="command"><strong>tool</strong></span> command.
This also includes “man” outputs.</p>

<p><span class="emphasis"><em>Type:</em></span>
boolean</p>

<p><span class="emphasis"><em>Default:</em></span></p><pre><code class="programlisting nix">true
</code></pre>

<p><span class="emphasis"><em>Declared by:</em></span></p>
<table border="0" summary="Simple list" class="simplelist">
<tr><td>
<code class="filename"><a class="filename"  href="https://github.com/nix-darwin/nix-darwin/blob/main/modules/group%[3]d" target="_top">
&lt;nix-darwin/modules/group%[3]d&gt;
</a></code>
</td></tr>
</table>
</dd>
`, name, i, i%30)
	}
	b.WriteString("</dl></div></div></body></html>")
	return []byte(b.String())
}

func esPackagesFixture(n int) []byte {
	hits := make([]map[string]any, n)
	for i := range hits {
		hits[i] = map[string]any{
			"_index": "latest-48-nixos-unstable",
			"_id":    fmt.Sprintf("id%d", i),
			"_score": 10.5,
			"_source": map[string]any{
				"type":                    "package",
				"package_attr_name":       fmt.Sprintf("python3Packages.pkg%d", i),
				"package_attr_set":        "python3Packages",
				"package_pname":           fmt.Sprintf("pkg%d", i),
				"package_pversion":        "1.2.3",
				"package_platforms":       []string{"x86_64-linux", "aarch64-linux", "x86_64-darwin", "aarch64-darwin"},
				"package_outputs":         []string{"out", "dist"},
				"package_default_output":  "out",
				"package_programs":        []string{fmt.Sprintf("pkg%d", i)},
				"package_license":         []map[string]any{{"url": "https://spdx.org/licenses/MIT.html", "fullName": "MIT License"}},
				"package_license_set":     []string{"MIT License"},
				"package_maintainers":     []map[string]any{{"name": "someone", "github": "someone", "email": "x@example.org"}},
				"package_description":     fmt.Sprintf("Library number %d for doing things", i),
				"package_longDescription": strings.Repeat("Long description text. ", 20),
				"package_hydra":           nil,
				"package_system":          "x86_64-linux",
				"package_homepage":        []string{fmt.Sprintf("https://example.org/pkg%d", i)},
				"package_position":        "pkgs/development/python-modules/pkg/default.nix:42",
			},
		}
	}
	return mustJSON(map[string]any{
		"took":      3,
		"timed_out": false,
		"hits":      map[string]any{"total": map[string]any{"value": n, "relation": "eq"}, "max_score": 10.5, "hits": hits},
	})
}
