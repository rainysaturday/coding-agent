package inference

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/coding-agent/harness/config"
)

// modelsServer starts a fake endpoint that answers the model-list request with
// the given status and body, and records the request it received.
func modelsServer(t *testing.T, status int, body string) (*httptest.Server, *http.Request) {
	t.Helper()
	var got http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = *r.Clone(r.Context())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

// modelListingBody builds a {"data":[{"id":...}]} listing for the given ids.
func modelListingBody(ids ...string) string {
	var b strings.Builder
	b.WriteString(`{"object":"list","data":[`)
	for i, id := range ids {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"id":%q,"object":"model"}`, id)
	}
	b.WriteString("]}")
	return b.String()
}

// modelsConfig returns a config pointed at the given endpoint.
func modelsConfig(endpoint string) *config.Config {
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint
	return cfg
}

// redirectTransport rewrites requests aimed at a hosted endpoint onto a local
// test server, so endpoint-specific paths and headers can be asserted without
// talking to the real service.
type redirectTransport struct {
	target string
	next   http.RoundTripper
}

func (rt redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	target, err := url.Parse(rt.target)
	if err != nil {
		return nil, err
	}
	req = req.Clone(req.Context())
	req.URL.Scheme = target.Scheme
	req.URL.Host = target.Host
	req.Host = ""
	return rt.next.RoundTrip(req)
}

func TestBuildModelsURL(t *testing.T) {
	tests := []struct {
		endpoint string
		want     string
	}{
		{"http://localhost:8080", "http://localhost:8080/v1/models"},
		{"http://localhost:8080/", "http://localhost:8080/v1/models"},
		// A trailing /v1 must not double up, matching buildURL()'s behaviour.
		{"http://localhost:8080/v1", "http://localhost:8080/v1/models"},
		{"https://api.openai.com", "https://api.openai.com/v1/models"},
		{"https://api.githubcopilot.com", "https://api.githubcopilot.com/models"},
		{"https://models.github.ai", "https://models.github.ai/inference/models"},
	}
	for _, tc := range tests {
		ic := NewInferenceClient(modelsConfig(tc.endpoint))
		if got := ic.buildModelsURL(); got != tc.want {
			t.Errorf("buildModelsURL(%q) = %q, want %q", tc.endpoint, got, tc.want)
		}
	}
}

func TestListModels_OpenAIShape(t *testing.T) {
	srv, got := modelsServer(t, http.StatusOK, modelListingBody("qwen36-27b"))

	ic := NewInferenceClient(modelsConfig(srv.URL))
	models, err := ic.ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 1 {
		t.Fatalf("expected 1 model, got %d: %+v", len(models), models)
	}
	if models[0].ID != "qwen36-27b" {
		t.Errorf("expected id qwen36-27b, got %q", models[0].ID)
	}
	if got.URL.Path != "/v1/models" {
		t.Errorf("expected request to /v1/models, got %s", got.URL.Path)
	}
	if got.Method != http.MethodGet {
		t.Errorf("expected GET, got %s", got.Method)
	}
}

func TestListModels_OwnershipFieldsKept(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusOK,
		`{"data":[{"id":"qwen36-27b","object":"model","owned_by":"llamacpp"}]}`)
	models, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 1 || models[0].OwnedBy != "llamacpp" {
		t.Errorf("expected owned_by to be decoded, got %+v", models)
	}
}

func TestListModels_SendsAPIKey(t *testing.T) {
	srv, got := modelsServer(t, http.StatusOK, modelListingBody("m"))

	cfg := modelsConfig(srv.URL)
	cfg.APIKey = "secret-token"
	if _, err := NewInferenceClient(cfg).ListModels(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if auth := got.Header.Get("Authorization"); auth != "Bearer secret-token" {
		t.Errorf("expected bearer authorization, got %q", auth)
	}
}

func TestListModels_NoAPIKeySendsNoAuthHeader(t *testing.T) {
	srv, got := modelsServer(t, http.StatusOK, modelListingBody("m"))
	if _, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if auth := got.Header.Get("Authorization"); auth != "" {
		t.Errorf("expected no authorization header, got %q", auth)
	}
}

func TestListModels_CopilotPathAndHeaders(t *testing.T) {
	var got http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = *r.Clone(r.Context())
		io.WriteString(w, modelListingBody("gpt-4o"))
	}))
	defer srv.Close()

	// The client still believes it is talking to Copilot (which decides the
	// path and the extra headers); only the transport is redirected locally.
	ic := NewInferenceClient(modelsConfig("https://api.githubcopilot.com"))
	ic.client.Transport = redirectTransport{target: srv.URL, next: http.DefaultTransport}

	if url := ic.buildModelsURL(); url != "https://api.githubcopilot.com/models" {
		t.Errorf("expected the Copilot models path, got %q", url)
	}
	models, err := ic.ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 1 || models[0].ID != "gpt-4o" {
		t.Fatalf("expected [gpt-4o], got %+v", models)
	}
	if got.URL.Path != "/models" {
		t.Errorf("expected request to /models, got %s", got.URL.Path)
	}
	if h := got.Header.Get("Copilot-Integration-Id"); h != "coding-agent" {
		t.Errorf("expected the Copilot integration id header, got %q", h)
	}
	if h := got.Header.Get("Editor-Version"); h != "coding-agent/1.0" {
		t.Errorf("expected the Editor-Version header, got %q", h)
	}
}

func TestListModels_AlternateModelsArray(t *testing.T) {
	// Some servers answer with {"models": [...]} holding bare strings...
	srv, _ := modelsServer(t, http.StatusOK, `{"models":["alpha","beta"]}`)
	models, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 2 || models[0].ID != "alpha" || models[1].ID != "beta" {
		t.Errorf("expected [alpha beta], got %+v", models)
	}

	// ...or objects keyed by "name" instead of "id".
	srv2, _ := modelsServer(t, http.StatusOK, `{"models":[{"name":"gamma"}]}`)
	models, err = NewInferenceClient(modelsConfig(srv2.URL)).ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 1 || models[0].ID != "gamma" {
		t.Errorf("expected [gamma], got %+v", models)
	}
}

func TestListModels_DeduplicatesRepeatedIds(t *testing.T) {
	// Some engines list the same model more than once; each name must appear
	// exactly once, keeping the server's own order.
	srv, _ := modelsServer(t, http.StatusOK,
		`{"data":[{"id":"alpha","owned_by":"llamacpp"},{"id":"beta"},{"id":"alpha","owned_by":"other"}]}`)
	models, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 2 || models[0].ID != "alpha" || models[1].ID != "beta" {
		t.Fatalf("expected [alpha beta], got %+v", models)
	}
	if models[0].OwnedBy != "llamacpp" {
		t.Errorf("expected the first occurrence to be kept, got %+v", models[0])
	}
}

func TestListModels_DeduplicatesAcrossArrays(t *testing.T) {
	// The "data" and "models" arrays are merged; a model named by both must
	// still be listed only once.
	srv, _ := modelsServer(t, http.StatusOK,
		`{"data":[{"id":"alpha"}],"models":["alpha","beta"]}`)
	models, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 2 || models[0].ID != "alpha" || models[1].ID != "beta" {
		t.Errorf("expected [alpha beta], got %+v", models)
	}
}

func TestListModels_DropsEmptyIds(t *testing.T) {
	// Empty ids are useless to every caller and would collide as duplicates
	// of each other.
	srv, _ := modelsServer(t, http.StatusOK,
		`{"data":[{"id":"alpha"},{"id":""},{"id":"  "}]}`)
	models, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 1 || models[0].ID != "alpha" {
		t.Errorf("expected [alpha], got %+v", models)
	}
}

func TestListModels_HTTPError(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusInternalServerError, `{"error":"boom"}`)
	_, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(context.Background())
	if err == nil {
		t.Fatal("expected an error for a 500 response")
	}
	for _, want := range []string{"500", "boom"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q, got: %v", want, err)
		}
	}
}

func TestListModels_AuthErrorSaysSo(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusUnauthorized, `{"error":"bad key"}`)
	_, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(context.Background())
	if err == nil {
		t.Fatal("expected an error for a 401 response")
	}
	if !strings.Contains(err.Error(), "authentication failed") {
		t.Errorf("expected the error to name authentication, got: %v", err)
	}
}

func TestListModels_MalformedBody(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusOK, `this is not json`)
	if _, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(context.Background()); err == nil {
		t.Fatal("expected a parse error for a non-JSON body")
	}
}

func TestListModels_ContextCancelled(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusOK, modelListingBody("m"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewInferenceClient(modelsConfig(srv.URL)).ListModels(ctx); err == nil {
		t.Fatal("expected an error when the context is already cancelled")
	}
}

func TestDetectModel_SingleModelIsUsed(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusOK, modelListingBody("qwen36-27b"))

	model, note, err := DetectModel(modelsConfig(srv.URL))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "qwen36-27b" {
		t.Errorf("expected qwen36-27b, got %q", model)
	}
	if note != "" {
		t.Errorf("a single model leaves nothing to choose, so no note is expected, got %q", note)
	}
}

func TestDetectModel_WhitespaceStripped(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusOK, modelListingBody("  deepseek-r1  "))
	model, _, err := DetectModel(modelsConfig(srv.URL))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "deepseek-r1" {
		t.Errorf("expected the id to be trimmed, got %q", model)
	}
}

func TestDetectModel_BlankEntriesIgnored(t *testing.T) {
	// A blank entry alongside a real one is still an unambiguous single model.
	srv, _ := modelsServer(t, http.StatusOK, `{"data":[{"id":"   "},{"id":"real-model"}]}`)
	model, note, err := DetectModel(modelsConfig(srv.URL))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "real-model" {
		t.Errorf("expected real-model, got %q", model)
	}
	if note != "" {
		t.Errorf("blank entries must not count as candidates, so no note is expected, got %q", note)
	}
}

func TestDetectModel_NoModels(t *testing.T) {
	srv, _ := modelsServer(t, http.StatusOK, `{"object":"list","data":[]}`)
	_, _, err := DetectModel(modelsConfig(srv.URL))
	if err == nil {
		t.Fatal("expected an error when the server lists no models")
	}
	if !strings.Contains(err.Error(), "no models") {
		t.Errorf("expected 'no models' in the error, got: %v", err)
	}
}

func TestDetectModel_MultipleModelsPicksTheFirst(t *testing.T) {
	// Several candidates no longer block startup: the first is used, and the
	// note says the pick was arbitrary and names what else was on offer.
	srv, _ := modelsServer(t, http.StatusOK, modelListingBody("big-model", "small-model"))
	model, note, err := DetectModel(modelsConfig(srv.URL))
	if err != nil {
		t.Fatalf("several models must not be an error, got: %v", err)
	}
	if model != "big-model" {
		t.Errorf("expected the first listed model big-model, got %q", model)
	}
	for _, want := range []string{"2 models", "big-model", "small-model", "--model"} {
		if !strings.Contains(note, want) {
			t.Errorf("note should mention %q, got: %q", want, note)
		}
	}
}

func TestDetectModel_MultipleModelsOrderIsPreserved(t *testing.T) {
	// The choice is the server's order, not an alphabetical or "best" guess.
	srv, _ := modelsServer(t, http.StatusOK, modelListingBody("zeta", "alpha", "middle"))
	model, _, err := DetectModel(modelsConfig(srv.URL))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "zeta" {
		t.Errorf("expected the first listed model zeta, got %q", model)
	}
}

func TestDetectModel_UnreachableServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := srv.URL
	srv.Close() // nothing is listening any more

	if _, _, err := DetectModel(modelsConfig(addr)); err == nil {
		t.Fatal("expected an error when the endpoint is unreachable")
	}
}

func TestDetectModel_ListNotImplemented(t *testing.T) {
	// A server with no /v1/models must produce an error, not a hang or a panic.
	srv, _ := modelsServer(t, http.StatusNotFound, `404 page not found`)
	_, _, err := DetectModel(modelsConfig(srv.URL))
	if err == nil {
		t.Fatal("expected an error when the models endpoint does not exist")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Errorf("expected the status code in the error, got: %v", err)
	}
}

func TestDetectModel_LargeListingIsCollapsed(t *testing.T) {
	ids := make([]string, 20)
	for i := range ids {
		ids[i] = fmt.Sprintf("model-%02d", i)
	}
	srv, _ := modelsServer(t, http.StatusOK, modelListingBody(ids...))

	model, note, err := DetectModel(modelsConfig(srv.URL))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "model-00" {
		t.Errorf("expected the first model, got %q", model)
	}
	if !strings.Contains(note, "20 models") {
		t.Errorf("expected the model count, got: %q", note)
	}
	// The chosen id is named separately, so the other 19 are collapsed to 8.
	if !strings.Contains(note, "and 11 more") {
		t.Errorf("expected the long listing to be collapsed, got: %q", note)
	}
	if strings.Contains(note, "model-19") {
		t.Errorf("expected ids past the shown prefix to be omitted, got: %q", note)
	}
}

func TestJoinModelIDs(t *testing.T) {
	if got := joinModelIDs([]string{"a", "b"}); got != "a, b" {
		t.Errorf("unexpected join result %q", got)
	}
	many := make([]string, listedModelIDsShown+1)
	for i := range many {
		many[i] = fmt.Sprintf("m%d", i)
	}
	if got := joinModelIDs(many); !strings.HasSuffix(got, "and 1 more") {
		t.Errorf("expected the overflow to be counted, got %q", got)
	}
}

func TestTruncateOneLine(t *testing.T) {
	if got := truncateOneLine("a\n  b\t c\n", 100); got != "a b c" {
		t.Errorf("expected whitespace collapsed to single spaces, got %q", got)
	}
	got := truncateOneLine(strings.Repeat("x", 300), 50)
	if !strings.HasSuffix(got, "...") || len(got) != 53 {
		t.Errorf("expected a 50-char body plus an ellipsis, got %d chars: %q", len(got), got)
	}
}
