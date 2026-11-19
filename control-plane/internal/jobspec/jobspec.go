// Package jobspec validates a built job_spec against the strategy's JSON Schema before it can be claimed (lethe.md §7.1).
package jobspec

import (
	"bytes"
	"errors"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ErrInvalid is returned for any schema or spec problem; detail never reaches workers.
var ErrInvalid = errors.New("job spec invalid")

const schemaURL = "urn:lethe:strategy-job-spec"

// denyLoader refuses every external $ref: the control plane fetches no URLs (SEC-API-14).
type denyLoader struct{}

func (denyLoader) Load(string) (any, error) {
	return nil, errors.New("external schema references are forbidden")
}

// Validate checks spec against schema. Both are data; nothing is executed or fetched.
func Validate(schema, spec []byte) error {
	sdoc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return ErrInvalid
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(denyLoader{})
	if err := c.AddResource(schemaURL, sdoc); err != nil {
		return ErrInvalid
	}
	sch, err := c.Compile(schemaURL)
	if err != nil {
		return ErrInvalid
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec))
	if err != nil {
		return ErrInvalid
	}
	if err := sch.Validate(inst); err != nil {
		return ErrInvalid
	}
	return nil
}
