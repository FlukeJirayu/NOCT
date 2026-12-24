package api

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

const (
	// maxJSONDepth is the limit of encoding/json. Its Token method has it too, except in a build
	// without jsonv2 (GOEXPERIMENT=nojsonv2, or Go before 1.27).
	maxJSONDepth = 10000
	// maxFieldLen keeps the answer to a huge key small, also when JSON escapes each character.
	maxFieldLen = 128
)

// checkKeys reads one JSON value and refuses, in any object, a key given twice and a key that
// differs from a property of the schemas only by case. encoding/json decodes both into the real
// field, but validation takes another spelling for an unknown key, so its value would reach a
// handler unchecked. Other unknown keys stay ignored. The error is about malformed JSON.
func checkKeys(dec *json.Decoder, schemas []*openapi3.Schema, path []string) (*fieldError, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if _, nested := tok.(json.Delim); nested && len(path) >= maxJSONDepth {
		return nil, errors.New("nested too deeply")
	}
	switch tok {
	case json.Delim('['):
		var items []*openapi3.Schema
		for _, s := range schemas {
			items = appendSchema(items, s.Items)
		}
		for i := 0; dec.More(); i++ {
			if e, err := checkKeys(dec, items, append(path, strconv.Itoa(i))); e != nil || err != nil {
				return e, err
			}
		}
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, _ := tok.(string)
			at := append(path, key)
			if seen[key] {
				return &fieldError{Field: fieldPath(at), Message: "must be given only once"}, nil
			}
			seen[key] = true
			if name := otherCase(schemas, key); name != "" {
				return &fieldError{Field: fieldPath(at), Message: "must be spelled " + name}, nil
			}
			var value []*openapi3.Schema
			for _, s := range schemas {
				if p := s.Properties[key]; p != nil {
					value = appendSchema(value, p)
				} else {
					value = appendSchema(value, s.AdditionalProperties.Schema)
				}
			}
			if e, err := checkKeys(dec, value, at); e != nil || err != nil {
				return e, err
			}
		}
	default:
		return nil, nil
	}
	_, err = dec.Token() // the closing bracket
	return nil, err
}

// fieldPath joins path and cuts it after maxFieldLen characters.
func fieldPath(path []string) string {
	s, n := strings.Join(path, "."), 0
	for i := range s {
		if n == maxFieldLen {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

// otherCase returns the property that key matches only when case is ignored, or "". EqualFold
// folds like encoding/json does, which also takes "ſ" for "s".
func otherCase(schemas []*openapi3.Schema, key string) string {
	for _, s := range schemas {
		if s.Properties[key] != nil {
			return ""
		}
	}
	for _, s := range schemas {
		for name := range s.Properties {
			if strings.EqualFold(name, key) {
				return name
			}
		}
	}
	return ""
}

// appendSchema appends the schema of ref, if any, and every schema it is composed of.
func appendSchema(list []*openapi3.Schema, ref *openapi3.SchemaRef) []*openapi3.Schema {
	if ref == nil {
		return list
	}
	s := ref.Value
	list = append(list, s)
	for _, refs := range []openapi3.SchemaRefs{s.AllOf, s.AnyOf, s.OneOf} {
		for _, r := range refs {
			list = appendSchema(list, r)
		}
	}
	return list
}
