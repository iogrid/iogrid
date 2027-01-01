package standin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"
)

// This file is core/services/notification/internal/catalogue/product.go of the platform at the commit
// that is named in standin.go, without what these tests do not need: the page of the mail.

var (
	errDefinition = errors.New("Not valid")
	errValues     = errors.New("The values do not match what the notice asks for.")
)

const (
	maxLanguages   = 10
	maxValues      = 20
	maxPattern     = 200
	maxValueLength = 2000
	maxSubject     = 150
	maxProductText = 8000
	maxPatternCost = 10_000
)

var (
	typeName     = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	languageName = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})*$`)
	valueName    = regexp.MustCompile(`^[a-z][A-Za-z0-9]{0,39}$`)
	hostName     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	placeholder  = regexp.MustCompile(`\{\{([A-Za-z0-9]+)\}\}`)
)

type definition struct {
	Credential      bool            `json:"credential,omitempty"`
	DefaultLanguage string          `json:"defaultLanguage"`
	Values          map[string]rule `json:"values,omitempty"`
	Texts           map[string]text `json:"texts"`
}

type rule struct {
	Type    string   `json:"type"`
	Pattern string   `json:"pattern,omitempty"`
	Minimum *int64   `json:"minimum,omitempty"`
	Maximum *int64   `json:"maximum,omitempty"`
	Hosts   []string `json:"hosts,omitempty"`
}

type text struct {
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// Type is a registered type.
type Type struct{ d definition }

func bad(field string) error { return fmt.Errorf("%w: %s.", errDefinition, field) }

// NewType reads a definition as the service does when a product registers it.
func NewType(name string, raw []byte) (*Type, error) {
	var d definition
	if json.Unmarshal(raw, &d) != nil {
		return nil, bad("the body")
	}
	if len(name) > 63 || !typeName.MatchString(name) {
		return nil, bad("name")
	}
	if len(d.Values) > maxValues {
		return nil, bad("values")
	}
	t, cost := &Type{d}, 0
	for value, r := range d.Values {
		if !valueName.MatchString(value) || value == "caller" {
			return nil, bad("values: a name")
		}
		steps, ok := checkRule(r)
		if cost += steps; !ok || cost > maxPatternCost {
			return nil, bad("values." + value)
		}
	}
	if _, ok := d.Texts[d.DefaultLanguage]; !ok || len(d.Texts) > maxLanguages {
		return nil, bad("texts")
	}
	for lang, x := range d.Texts {
		if len(lang) > 35 || !languageName.MatchString(lang) {
			return nil, bad("texts: a language")
		}
		if len(x.Subject) > maxSubject || strings.TrimSpace(x.Subject) == "" || x.Subject != oneLine(x.Subject) || !t.onlyNames(x.Subject, false) {
			return nil, bad("texts." + lang + ".subject")
		}
		if len(x.Text) > maxProductText || strings.TrimSpace(x.Text) == "" || !t.onlyNames(x.Text, true) ||
			strings.ContainsFunc(strings.ReplaceAll(x.Text, "\r\n", "\n"), func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) }) {
			return nil, bad("texts." + lang + ".text")
		}
	}
	return t, nil
}

func checkRule(r rule) (cost int, ok bool) {
	switch r.Type {
	case "string":
		if r.Pattern == "" || len(r.Pattern) > maxPattern || strings.ContainsFunc(r.Pattern, unicode.IsControl) ||
			r.Minimum != nil || r.Maximum != nil || r.Hosts != nil {
			return 0, false
		}
		tree, err := syntax.Parse(r.Pattern, syntax.Perl)
		if err != nil {
			return 0, false
		}
		if _, err := syntax.Parse(whole(r.Pattern), syntax.Perl); err != nil {
			return 0, false
		}
		return patternCost(tree), true
	case "integer":
		if r.Minimum == nil || r.Maximum == nil || *r.Minimum > *r.Maximum || r.Pattern != "" || r.Hosts != nil {
			return 0, false
		}
	case "link":
		if len(r.Hosts) == 0 || len(r.Hosts) > maxValues || r.Pattern != "" || r.Minimum != nil || r.Maximum != nil {
			return 0, false
		}
		for _, host := range r.Hosts {
			if len(host) > 253 || !hostName.MatchString(host) {
				return 0, false
			}
		}
	default:
		return 0, false
	}
	return 0, true
}

func whole(pattern string) string { return `^(?:` + pattern + `)$` }

func patternCost(re *syntax.Regexp) int {
	cost := 1
	for _, sub := range re.Sub {
		cost += patternCost(sub)
	}
	switch re.Op {
	case syntax.OpLiteral:
		cost += len(re.Rune)
	case syntax.OpCharClass:
		cost += len(re.Rune) / 32
	case syntax.OpRepeat:
		if re.Max < 0 {
			cost *= re.Min + 1
		} else {
			cost *= max(re.Max, 1)
		}
	}
	return cost
}

func (t *Type) onlyNames(words string, values bool) bool {
	for _, m := range placeholder.FindAllStringSubmatch(words, -1) {
		_, declared := t.d.Values[m[1]]
		if m[1] != "caller" && (!values || !declared) {
			return false
		}
	}
	rest := placeholder.ReplaceAllString(words, "")
	return !strings.Contains(rest, "{{") && !strings.Contains(rest, "}}")
}

func (t *Type) read(values map[string]json.RawMessage) (map[string]string, error) {
	if len(values) != len(t.d.Values) {
		return nil, errValues
	}
	out := make(map[string]string, len(values))
	for name, r := range t.d.Values {
		raw, ok := values[name]
		if !ok || string(raw) == "null" {
			return nil, errValues
		}
		if r.Type == "integer" {
			var n int64
			if json.Unmarshal(raw, &n) != nil || n < *r.Minimum || n > *r.Maximum {
				return nil, errValues
			}
			out[name] = fmt.Sprint(n)
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) != nil || len(s) > maxValueLength || strings.ContainsFunc(s, unicode.IsControl) {
			return nil, errValues
		}
		if r.Type == "link" {
			if !points(s, r.Hosts) {
				return nil, errValues
			}
		} else {
			if strings.Contains(s, "://") {
				return nil, errValues
			}
			pattern, err := regexp.Compile(whole(r.Pattern))
			if err != nil || !pattern.MatchString(s) {
				return nil, errValues
			}
		}
		out[name] = s
	}
	return out, nil
}

func points(link string, hosts []string) bool {
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "https" && u.User == nil && slices.Contains(hosts, u.Host) &&
		!strings.ContainsFunc(link, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune(`"<>\`, r) })
}

// Render makes the subject and the text of the mail. The last line is the service's.
func (t *Type) Render(caller string, given map[string]json.RawMessage) (subject, words string, err error) {
	values, err := t.read(given)
	if err != nil {
		return "", "", err
	}
	for name, v := range values {
		values[name] = oneLine(v)
	}
	values["caller"] = oneLine(caller)
	x := t.d.Texts[t.d.DefaultLanguage]
	words = replace(strings.ReplaceAll(x.Text, "\r\n", "\n"), values)
	return replace(x.Subject, map[string]string{"caller": values["caller"]}), words + "\n\n-- \n" + values["caller"] + " | organization | operator\n", nil
}

func replace(words string, values map[string]string) string {
	return placeholder.ReplaceAllStringFunc(words, func(s string) string { return values[s[2:len(s)-2]] })
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
}
