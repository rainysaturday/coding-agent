package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coding-agent/harness/config"
)

// ===== Model switching (requirement 051) =====

func TestAgentSetModelUpdatesConfigAndClient(t *testing.T) {
	cfg := config.DefaultConfig()
	ag := NewAgent(cfg)

	ag.SetModel("switched-model")

	if ag.Model() != "switched-model" {
		t.Errorf("Model() = %q, want %q", ag.Model(), "switched-model")
	}
	// The agent holds the caller's config pointer, so the switch is visible
	// there too -- the startup banner and the /model output read it.
	if cfg.Model != "switched-model" {
		t.Errorf("cfg.Model = %q, want %q", cfg.Model, "switched-model")
	}
	if ag.inference.GetModel() != "switched-model" {
		t.Errorf("inference client model = %q, want %q", ag.inference.GetModel(), "switched-model")
	}
}

func TestAgentModelReturnsConfiguredModel(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Model = "configured-model"
	ag := NewAgent(cfg)

	if ag.Model() != "configured-model" {
		t.Errorf("Model() = %q, want %q", ag.Model(), "configured-model")
	}
}

func TestAgentListModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"big"},{"id":"small"}]}`)
	}))
	defer srv.Close()

	cfg := config.DefaultConfig()
	cfg.APIEndpoint = srv.URL
	ag := NewAgent(cfg)

	models, err := ag.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 2 || models[0].ID != "big" || models[1].ID != "small" {
		t.Errorf("unexpected listing: %+v", models)
	}
}

func TestAgentListModels_Error(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = "http://127.0.0.1:1" // nothing listening
	ag := NewAgent(cfg)

	if _, err := ag.ListModels(context.Background()); err == nil {
		t.Error("an unreachable server should produce an error")
	}
}
