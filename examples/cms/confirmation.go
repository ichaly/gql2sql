package main

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"
)

// Local calendar values are passed to the flow without timezone conversion.
var confirmationLayouts = map[string]string{"date": time.DateOnly, "time": "15:04", "dateTime": "2006-01-02T15:04"}

type confirmation struct {
	Description string `json:"description"`
	Fields      []struct {
		Field    string `json:"field"`
		Name     string `json:"name"`
		Type     string `json:"type"`
		Required bool   `json:"required"`
	} `json:"fields"`
}

func parseConfirmation(raw string) (confirmation, error) {
	var form confirmation
	if raw == "" || raw == "{}" {
		return form, nil
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&form) != nil || len(form.Fields) > 64 || len(form.Fields) == 0 && strings.TrimSpace(form.Description) == "" {
		return form, errors.New("invalid confirmation form")
	}
	seen := map[string]bool{"keys": true, "collection": true, "__proto__": true, "constructor": true, "prototype": true}
	for _, f := range form.Fields {
		if !outputKeyPattern.MatchString(f.Field) || seen[f.Field] {
			return form, errors.New("invalid confirmation field")
		}
		seen[f.Field] = true
		switch f.Type {
		case "string", "text", "integer", "float", "boolean":
		default:
			if confirmationLayouts[f.Type] == "" {
				return form, errors.New("invalid confirmation type")
			}
		}
	}
	return form, nil
}

func (my confirmation) values(raw string) (map[string]any, error) {
	var data map[string]any
	if raw != "" && (json.Unmarshal([]byte(raw), &data) != nil || data == nil) {
		return nil, errors.New("expected confirmation object")
	}
	remaining := len(data)
	for _, f := range my.Fields {
		v, ok := data[f.Field]
		if !ok && !f.Required {
			continue
		}
		valid := false
		switch f.Type {
		case "string", "text":
			s, isString := v.(string)
			valid = isString && (!f.Required || strings.TrimSpace(s) != "")
		case "integer", "float":
			n, isNumber := v.(float64)
			valid = isNumber && (f.Type == "float" || math.Trunc(n) == n && math.Abs(n) < 1<<53)
		case "boolean":
			_, valid = v.(bool)
		default:
			layout := confirmationLayouts[f.Type]
			s, _ := v.(string)
			if len(s) == len(layout) && layout != "" {
				_, err := time.Parse(layout, s)
				valid = err == nil
			}
		}
		if !valid {
			return nil, errors.New("invalid confirmation value: " + f.Field)
		}
		remaining--
	}
	if remaining != 0 {
		return nil, errors.New("unknown confirmation field")
	}
	return data, nil
}
