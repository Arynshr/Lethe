//go:build integration

package api_test

import (
	"strings"
	"testing"
)

func TestOverviewAndBrowse_ReadOnlyViewerProjection(t *testing.T) {
	e := newEnv(t, 1)
	_, _, viewer := e.newUser("viewer")
	st, p, _ := e.do("POST", "/v1/projects", e.adminTok, map[string]any{"name": "browse-project"})
	if st != 201 {
		t.Fatalf("project: %d", st)
	}
	project := p["id"].(string)
	st, m, _ := e.do("POST", "/v1/models", e.adminTok, map[string]any{"project_id": project, "name": "browse-model", "template_name": "logreg_softmax", "template_version": "1", "training_mode": "standard"})
	if st != 201 {
		t.Fatalf("model: %d", st)
	}
	st, d, _ := e.do("POST", "/v1/datasets", e.adminTok, map[string]any{"project_id": project, "name": "browse-data"})
	if st != 201 {
		t.Fatalf("dataset: %d", st)
	}
	paths := []string{"/v1/overview", "/v1/models?project_id=" + project, "/v1/datasets?project_id=" + project, "/v1/datasets/" + d["id"].(string) + "/versions"}
	for _, path := range paths {
		if st, _, _ := e.do("GET", path, "", nil); st != 401 {
			t.Errorf("%s anonymous: %d", path, st)
		}
		if st, _, raw := e.do("GET", path, viewer, nil); st != 200 {
			t.Errorf("%s viewer: %d %s", path, st, raw)
		}
	}
	_, models, rawModels := e.do("GET", paths[1], viewer, nil)
	if !strings.Contains(string(rawModels), m["id"].(string)) || strings.Contains(string(rawModels), "uri") {
		t.Fatalf("model browse projection: %s", rawModels)
	}
	_, datasets, rawDatasets := e.do("GET", paths[2], viewer, nil)
	if !strings.Contains(string(rawDatasets), d["id"].(string)) || strings.Contains(string(rawDatasets), "uri") {
		t.Fatalf("dataset browse projection: %s", rawDatasets)
	}
	if len(models["items"].([]any)) != 1 || len(datasets["items"].([]any)) != 1 {
		t.Fatal("browse lists must include records")
	}
	_, overview, _ := e.do("GET", paths[0], viewer, nil)
	if len(overview["activity"].([]any)) != 30 {
		t.Fatal("overview must include every day in the 30 day window")
	}
	if st, _, _ := e.do("GET", "/v1/repair-requests?status=unknown", viewer, nil); st != 400 {
		t.Fatalf("unknown repair status filter: %d", st)
	}
	if st, page, _ := e.do("GET", "/v1/repair-requests?status=pending_approval", viewer, nil); st != 200 || len(page["items"].([]any)) != 0 {
		t.Fatalf("empty pending approval queue: %d %#v", st, page)
	}
}
