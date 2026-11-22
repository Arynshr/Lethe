// Package contracts embeds the single-source wire enums and error catalogue (instructions.md §5).
package contracts

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed enums.json
var enumsJSON []byte

// ErrorSpec is one entry of the error catalogue.
type ErrorSpec struct {
	HTTP      int  `json:"http"`
	Retryable bool `json:"retryable"`
}

// Enums mirrors enums.json.
type Enums struct {
	Version   string               `json:"version"`
	Roles     []string             `json:"roles"`
	JobStatus []string             `json:"job_status"`
	JobType   []string             `json:"job_type"`
	Backend   []string             `json:"backend_type"`
	Hardware  []string             `json:"hardware"`
	Guarantee []string             `json:"guarantee"`
	RepairType   []string             `json:"repair_type"`
	RepairStatus []string             `json:"repair_status"`
	Errors    map[string]ErrorSpec `json:"errors"`
	LogEvents []string             `json:"log_events"`
}

// Load parses the embedded catalogue; failure is a build defect and stops boot.
func Load() (Enums, error) {
	var e Enums
	if err := json.Unmarshal(enumsJSON, &e); err != nil {
		return Enums{}, fmt.Errorf("contracts: %w", err)
	}
	return e, nil
}
