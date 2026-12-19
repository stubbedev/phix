package unit

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseUnitFile(t *testing.T) {
	type option struct {
		section Section
		key     string
		value   string
	}
	cases := []struct {
		name string
		in   string
		want []option
	}{
		{"plain", "[Unit]\nDescription = Hello world \n\n# c\n; c\n[Service]\nExecStart=/bin/a\n", []option{{SectionUnit, "Description", "Hello world"}, {SectionService, "ExecStart", "/bin/a"}}},
		{"crlf", "[Unit]\r\nA=1\r\n", []option{{SectionUnit, "A", "1"}}},
		{"continuation", "[Service]\nExecStart=/bin/a \\\n  --flag \\\n# skipped\n  last\nB=2\n", []option{{SectionService, "ExecStart", "/bin/a  --flag  last"}, {SectionService, "B", "2"}}},
		{"continuation at end", "[Service]\nA=1 \\", []option{{SectionService, "A", "1"}}},
		{"empty value", "[Service]\nA=\n", []option{{SectionService, "A", ""}}},
		{"equals in value", "[Service]\nEnvironment=A=b=c\n", []option{{SectionService, "Environment", "A=b=c"}}},
	}
	for _, c := range cases {
		var got []option
		err := parseUnitFile(c.in, func(s Section, k, v string) error {
			got = append(got, option{s, k, v})
			return nil
		})
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}
	for in, want := range map[string]string{
		"A=1\n":                  "line 1: A= comes before any [section]",
		"[Unit\n":                "line 1: section header",
		"[Unit]\n\njust words\n": "line 3:",
	} {
		err := parseUnitFile(in, func(Section, string, string) error { return nil })
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("parseUnitFile(%q) = %v, want an error containing %q", in, err, want)
		}
	}
}
