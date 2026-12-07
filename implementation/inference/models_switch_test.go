package inference

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/coding-agent/harness/config"
)

// ===== Model switching (requirement 051) =====

func TestSetModelAndGetModel(t *testing.T) {
	cfg := config.DefaultConfig()
	client := NewInferenceClient(cfg)

	if got := client.GetModel(); got != cfg.Model {
		t.Errorf("GetModel() = %q, want the configured %q", got, cfg.Model)
	}

	client.SetModel("other-model")
	if got := client.GetModel(); got != "other-model" {
		t.Errorf("GetModel() after SetModel = %q, want %q", got, "other-model")
	}
	if client.model != "other-model" {
		t.Error("SetModel should update the model used in request bodies")
	}
}

func TestDetectModelList_ReturnsAllIDsInServerOrder(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusOK, modelListingBody("zeta", "alpha", "mid"))

	cfg := modelsConfig(srv.URL)
	ids, note, err := DetectModelList(cfg)
	if err != nil {
		t.Fatalf("DetectModelList: %v", err)
	}
	if len(ids) != 3 || ids[0] != "zeta" || ids[1] != "alpha" || ids[2] != "mid" {
		t.Errorf("expected the server's order preserved, got %v", ids)
	}
	if note == "" {
		t.Error("a multi-model listing should carry the ambiguity note")
	}
}

func TestDetectModelList_SingleModelHasNoNote(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusOK, modelListingBody("only"))

	ids, note, err := DetectModelList(modelsConfig(srv.URL))
	if err != nil {
		t.Fatalf("DetectModelList: %v", err)
	}
	if len(ids) != 1 || ids[0] != "only" {
		t.Errorf("expected [only], got %v", ids)
	}
	if note != "" {
		t.Errorf("a single model leaves nothing to choose between, note = %q", note)
	}
}

func TestDetectModelList_BlankEntriesIgnored(t *testing.T) {
	body := `{"object":"list","data":[{"id":"real"},{"id":"  "},{"id":""}]}`
	srv, _ := modelsServer(t, http.StatusOK, body)

	ids, _, err := DetectModelList(modelsConfig(srv.URL))
	if err != nil {
		t.Fatalf("DetectModelList: %v", err)
	}
	if len(ids) != 1 || ids[0] != "real" {
		t.Errorf("blank ids should be dropped, got %v", ids)
	}
}

func TestDetectModelList_NoModels(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusOK, `{"object":"list","data":[]}`)

	_, _, err := DetectModelList(modelsConfig(srv.URL))
	if err == nil {
		t.Error("an empty listing should be an error")
	}
}

func TestDetectModelList_Error(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusInternalServerError, "boom")

	_, _, err := DetectModelList(modelsConfig(srv.URL))
	if err == nil {
		t.Error("a failing endpoint should produce an error")
	}
}

// TestDetectModelAndListStayInStep checks the two entry points agree: the
// model DetectModel adopts is the first id DetectModelList reports.
func TestDetectModelAndListStayInStep(t *testing.T) {
	body, _ := json.Marshal(map[string]any{
		"object": "list",
		"data":   []map[string]string{{"id": "first"}, {"id": "second"}},
	})
	srv, _ := modelsServer(t, http.StatusOK, string(body))

	cfg := modelsConfig(srv.URL)
	model, note, err := DetectModel(cfg)
	if err != nil {
		t.Fatalf("DetectModel: %v", err)
	}
	ids, note2, err := DetectModelList(cfg)
	if err != nil {
		t.Fatalf("DetectModelList: %v", err)
	}
	if model != ids[0] {
		t.Errorf("DetectModel adopted %q but the list starts with %q", model, ids[0])
	}
	if note != note2 {
		t.Errorf("notes differ: %q vs %q", note, note2)
	}
}
