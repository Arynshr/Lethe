package registry

import (
	"errors"
	"testing"

	"lethe/contracts"
)

func tmpl(t *testing.T, name string) contracts.ModelTemplate {
	t.Helper()
	c, err := contracts.LoadTemplates()
	if err != nil {
		t.Fatal(err)
	}
	m, ok := c.FindTemplate(name, "1")
	if !ok {
		t.Fatalf("template %s missing", name)
	}
	return m
}

func TestPinTemplateParams_NaiveBayesHasOnlyASeed(t *testing.T) {
	nb := tmpl(t, "gaussian_nb")
	if len(nb.ParameterSchema) != 1 || nb.ParameterSchema["seed"].Type != "integer" {
		t.Fatalf("gaussian_nb must expose only seed, got %v", nb.ParameterSchema)
	}
	in := ExperimentInput{Seed: 7}
	if err := pinTemplateParams(nb, &in); err != nil {
		t.Fatalf("a seed-only request must be valid: %v", err)
	}
	if in.Epochs != neutralEpochs || in.BatchSize != neutralBatchSize || in.LearningRate != neutralLearningRate || in.L2 != neutralL2 || in.HiddenUnits != 0 {
		t.Fatalf("ignored hyperparameters must be pinned to neutral constants, got %+v", in)
	}
}

func TestPinTemplateParams_RejectsKnobsTheTemplateIgnores(t *testing.T) {
	nb := tmpl(t, "gaussian_nb")
	for name, in := range map[string]ExperimentInput{
		"epochs": {Epochs: 10}, "batch_size": {BatchSize: 8}, "learning_rate": {LearningRate: .1}, "l2": {L2: .1}, "hidden_units": {HiddenUnits: 4},
	} {
		if err := pinTemplateParams(nb, &in); !errors.Is(err, ErrValidation) {
			t.Errorf("%s: a non-zero value for an undeclared parameter must be rejected, got %v", name, err)
		}
	}
	lr := tmpl(t, "logreg_softmax")
	in := ExperimentInput{Epochs: 5, BatchSize: 32, LearningRate: .1, L2: 0, HiddenUnits: 8}
	if err := pinTemplateParams(lr, &in); !errors.Is(err, ErrValidation) {
		t.Fatalf("hidden_units is not a logreg parameter, got %v", err)
	}
}

func TestPinTemplateParams_EnforcesTheCatalogueRanges(t *testing.T) {
	valid := func() ExperimentInput {
		return ExperimentInput{Epochs: 25, BatchSize: 128, LearningRate: .05, L2: .0001, HiddenUnits: 32}
	}
	mlp := tmpl(t, "mlp_small")
	in := valid()
	if err := pinTemplateParams(mlp, &in); err != nil {
		t.Fatalf("valid mlp parameters: %v", err)
	}
	for name, mutate := range map[string]func(*ExperimentInput){
		"epochs below":        func(i *ExperimentInput) { i.Epochs = 0 },
		"epochs above":        func(i *ExperimentInput) { i.Epochs = 51 },
		"batch above":         func(i *ExperimentInput) { i.BatchSize = 513 },
		"learning rate below": func(i *ExperimentInput) { i.LearningRate = 1e-7 },
		"learning rate above": func(i *ExperimentInput) { i.LearningRate = 1.5 },
		"l2 negative":         func(i *ExperimentInput) { i.L2 = -.1 },
		"l2 above":            func(i *ExperimentInput) { i.L2 = 1.1 },
		"hidden units zero":   func(i *ExperimentInput) { i.HiddenUnits = 0 },
		"hidden units above":  func(i *ExperimentInput) { i.HiddenUnits = 65 },
	} {
		in := valid()
		mutate(&in)
		if err := pinTemplateParams(mlp, &in); !errors.Is(err, ErrValidation) {
			t.Errorf("%s: must be rejected, got %v", name, err)
		}
	}
}
