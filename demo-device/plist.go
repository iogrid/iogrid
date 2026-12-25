package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Property lists, as plutil writes them in XML. Numbers, dates and data are read as text: nobody here counts with them.

func readPlist(raw string) (map[string]any, error) {
	d := xml.NewDecoder(strings.NewReader(raw))
	for {
		token, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("no property list: %w", err)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local != "plist" {
			v, err := plistValue(d, start)
			if dict, ok := v.(map[string]any); ok || err != nil {
				return dict, err
			}
			return nil, errors.New("no property list with names")
		}
	}
}

func plistValue(d *xml.Decoder, start xml.StartElement) (any, error) {
	switch start.Name.Local {
	case "true", "false":
		return start.Name.Local == "true", d.Skip()
	case "dict", "array":
		dict, array, key := map[string]any{}, []any{}, ""
		for {
			token, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch token := token.(type) {
			case xml.EndElement:
				if start.Name.Local == "dict" {
					return dict, nil
				}
				return array, nil
			case xml.StartElement:
				if token.Name.Local == "key" {
					if err := d.DecodeElement(&key, &token); err != nil {
						return nil, err
					}
					continue
				}
				v, err := plistValue(d, token)
				if err != nil {
					return nil, err
				}
				dict[key], array = v, append(array, v)
			}
		}
	default:
		var text string
		err := d.DecodeElement(&text, &start)
		return text, err
	}
}

func writePlist(dict map[string]any) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
`)
	plistText(&b, dict)
	b.WriteString("\n</plist>\n")
	return []byte(b.String())
}

func plistText(b *strings.Builder, v any) {
	text := func(name, s string) {
		b.WriteString("<" + name + ">")
		_ = xml.EscapeText(b, []byte(s)) // a Builder has no errors
		b.WriteString("</" + name + ">")
	}
	switch v := v.(type) {
	case map[string]any:
		b.WriteString("<dict>")
		for _, key := range slices.Sorted(maps.Keys(v)) {
			text("key", key)
			plistText(b, v[key])
		}
		b.WriteString("</dict>")
	case []any:
		b.WriteString("<array>")
		for _, one := range v {
			plistText(b, one)
		}
		b.WriteString("</array>")
	case bool:
		b.WriteString("<" + strconv.FormatBool(v) + "/>")
	case int:
		text("integer", strconv.Itoa(v))
	default:
		text("string", fmt.Sprint(v))
	}
}
