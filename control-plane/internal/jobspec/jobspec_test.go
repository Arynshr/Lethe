package jobspec

import (
	"errors"
	"testing"
)

const schema = `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","required":["params"],
 "properties":{"params":{"type":"object","additionalProperties":false,"required":["shards"],
 "properties":{"shards":{"type":"integer","minimum":2,"maximum":16}}}}}`

func TestValidate(t *testing.T) {
	cases := map[string]struct {
		schema, spec string
		ok           bool
	}{
		"valid":              {schema, `{"params":{"shards":4}}`, true},
		"below_minimum":      {schema, `{"params":{"shards":1}}`, false},
		"wrong_type":         {schema, `{"params":{"shards":"4"}}`, false},
		"extra_param":        {schema, `{"params":{"shards":4,"evil":1}}`, false},
		"missing_required":   {schema, `{}`, false},
		"malformed_spec":     {schema, `{"params":`, false},
		"malformed_schema":   {`{"type":`, `{}`, false},
		"remote_ref_refused": {`{"$ref":"https://example.invalid/s.json"}`, `{}`, false},
	}
	for name, c := range cases {
		err := Validate([]byte(c.schema), []byte(c.spec))
		if c.ok && err != nil || !c.ok && !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: ok=%v err=%v", name, c.ok, err)
		}
	}
}
