package registry

import "lethe/contracts"

// neutral values stored for hyperparameters a template does not have. The worker wire still requires them, so the
// server pins them; they are inert for that template and make the stored job spec deterministic.
const (
	neutralEpochs       = 1
	neutralBatchSize    = 1
	neutralLearningRate = 0.01
	neutralL2           = 0.0
)

// pinTemplateParams makes the catalogue the single source of truth for training hyperparameters (ADR-0014 §1e).
// A parameter the template's parameter_schema declares is range-checked against that schema. A parameter it does not
// declare is not a parameter of the template: any non-zero client value is rejected (a request that sets knobs the
// model ignores is a client bug, not something to swallow) and the stored spec carries a neutral constant.
func pinTemplateParams(t contracts.ModelTemplate, in *ExperimentInput) error {
	type knob struct {
		name    string
		get     func() float64
		set     func(float64)
		neutral float64
	}
	knobs := []knob{
		{"epochs", func() float64 { return float64(in.Epochs) }, func(v float64) { in.Epochs = int(v) }, neutralEpochs},
		{"batch_size", func() float64 { return float64(in.BatchSize) }, func(v float64) { in.BatchSize = int(v) }, neutralBatchSize},
		{"learning_rate", func() float64 { return in.LearningRate }, func(v float64) { in.LearningRate = v }, neutralLearningRate},
		{"l2", func() float64 { return in.L2 }, func(v float64) { in.L2 = v }, neutralL2},
		{"hidden_units", func() float64 { return float64(in.HiddenUnits) }, func(v float64) { in.HiddenUnits = int(v) }, 0},
	}
	for _, k := range knobs {
		spec, declared := t.ParameterSchema[k.name]
		if !declared {
			if k.get() != 0 {
				return ErrValidation
			}
			k.set(k.neutral)
			continue
		}
		v := k.get()
		if (spec.Minimum != nil && v < *spec.Minimum) || (spec.Maximum != nil && v > *spec.Maximum) {
			return ErrValidation
		}
		if spec.Type == "integer" && v != float64(int64(v)) {
			return ErrValidation
		}
	}
	return nil
}
