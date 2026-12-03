package plugin

import "testing"

func TestRegistrationPointsAtPluginRepository(t *testing.T) {
	r := newRegistration()
	if r.Metadata.GitHubRepository != "https://github.com/zljsdsa123/qoder-cliproxy" {
		t.Fatalf("GitHubRepository = %q", r.Metadata.GitHubRepository)
	}
}

func TestStaticModelsOnlyExposeRequestedCNModels(t *testing.T) {
	models := staticModels()
	want := []string{"qfmodel", "dfmodel", "gfmodel"}
	if len(models) != len(want) {
		t.Fatalf("got %d models, want %d", len(models), len(want))
	}
	for i, model := range models {
		if model.ID != want[i] {
			t.Errorf("models[%d].ID = %q, want %q", i, model.ID, want[i])
		}
	}
}
