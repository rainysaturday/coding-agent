// Model discovery: asking the inference server which model it actually serves.
//
// The default model name ("llama3") is a guess, and the usual deployment is a
// local server with exactly one model loaded. Rather than failing when that
// guess is wrong, the agent queries the OpenAI-compatible model list at startup
// and uses what the server reports: the single model when there is one,
// otherwise the first of several (requirement 050).
package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/coding-agent/harness/config"
)

// modelsQueryTimeout bounds the startup model-list request. The chat timeouts
// are deliberately enormous (24 hours by default) because a local server may be
// busy loading weights, but startup must not stall for that long when the
// endpoint is down or does not implement the models endpoint at all.
const modelsQueryTimeout = 10 * time.Second

// modelsResponseLimit caps how much of a model listing is read, so an endpoint
// that answers every path with a huge body cannot blow up startup memory.
const modelsResponseLimit = 4 << 20 // 4 MiB

// listedModelIDsShown is how many candidate model ids the ambiguity note
// enumerates before collapsing the rest into a count. Copilot lists hundreds of
// models.
const listedModelIDsShown = 8

// ModelInfo is one entry of an OpenAI-compatible model listing.
type ModelInfo struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
}

// modelListing is the response envelope. The OpenAI shape is
// {"object":"list","data":[{"id":...}]}; some servers use {"models":[...]}
// instead, so both are accepted.
type modelListing struct {
	Object string          `json:"object"`
	Data   []ModelInfo     `json:"data"`
	Models []modelListItem `json:"models"`
}

// modelListItem is a model entry that may be either an object ({"id":...} or
// {"name":...}) or a bare string, depending on the server.
type modelListItem struct {
	id string
}

// UnmarshalJSON accepts both `{"id":"x"}` and `"x"`.
func (m *modelListItem) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte(`"`)) {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		m.id = s
		return nil
	}
	var obj struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	m.id = obj.ID
	if m.id == "" {
		m.id = obj.Name
	}
	return nil
}

// buildModelsURL is buildURL() for the model-list endpoint: Copilot serves
// /models, GitHub Models serves /inference/models, and everything else follows
// the OpenAI convention of /v1/models.
func (ic *InferenceClient) buildModelsURL() string {
	base := strings.TrimRight(ic.endpoint, "/")
	if ic.isCopilotEndpoint() {
		return base + "/models"
	}
	if ic.isGitHubModelsEndpoint() {
		return base + "/inference/models"
	}
	base = strings.TrimSuffix(base, "/v1")
	return base + "/v1/models"
}

// ListModels asks the configured endpoint for the models it serves.
func (ic *InferenceClient) ListModels(ctx context.Context) ([]ModelInfo, error) {
	url := ic.buildModelsURL()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	if ic.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+ic.apiKey)
	}
	if ic.isCopilotEndpoint() {
		req.Header.Set("Copilot-Integration-Id", "coding-agent")
		req.Header.Set("Editor-Version", "coding-agent/1.0")
	}

	if ic.debugVerbose {
		fmt.Fprintf(os.Stderr, "[DEBUG-VERBOSE] >>> Model list: GET %s\n", url)
	}

	resp, err := ic.client.Do(req)
	if err != nil {
		if ic.debugVerbose {
			fmt.Fprintf(os.Stderr, "[DEBUG-VERBOSE] <<< Model list failed: %v\n", err)
		}
		return nil, fmt.Errorf("failed to query models at %s: %w", url, err)
	}
	defer resp.Body.Close()

	if ic.debugVerbose {
		fmt.Fprintf(os.Stderr, "[DEBUG-VERBOSE] <<< Model list: %d %s\n", resp.StatusCode, resp.Status)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, modelsResponseLimit))
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("model list request rejected (HTTP %d): authentication failed", resp.StatusCode)
		}
		detail := truncateOneLine(string(body), 200)
		if detail != "" {
			return nil, fmt.Errorf("model list request failed (HTTP %d): %s", resp.StatusCode, detail)
		}
		return nil, fmt.Errorf("model list request failed (HTTP %d)", resp.StatusCode)
	}

	var listing modelListing
	if err := json.NewDecoder(io.LimitReader(resp.Body, modelsResponseLimit)).Decode(&listing); err != nil {
		return nil, fmt.Errorf("failed to parse model list from %s: %w", url, err)
	}

	models := make([]ModelInfo, 0, len(listing.Data)+len(listing.Models))
	models = append(models, listing.Data...)
	for _, m := range listing.Models {
		models = append(models, ModelInfo{ID: m.id})
	}
	return dedupeModels(models), nil
}

// dedupeModels drops entries whose trimmed id was already seen, keeping the
// first occurrence and the server's own order. Some inference engines repeat
// the models in their listing (a duplicate entry, or the same model in both
// the "data" and "models" arrays of a merged response), which would show every
// model twice in the pick-list. Entries with an empty id are dropped: no
// consumer can use them, and they would otherwise collide as duplicates of
// each other.
func dedupeModels(models []ModelInfo) []ModelInfo {
	seen := make(map[string]bool, len(models))
	out := make([]ModelInfo, 0, len(models))
	for _, m := range models {
		id := strings.TrimSpace(m.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		m.ID = id
		out = append(out, m)
	}
	return out
}

// DetectModel asks the endpoint which model it serves and chooses the model for
// the session.
//
// A local inference server normally has exactly one model loaded, so a listing
// of one is adopted with no decision made on the user's behalf. When the server
// lists several — a hosted endpoint such as Copilot, or a local server with
// more than one model loaded — the first is used rather than refusing to start,
// and note then explains that the choice was arbitrary and names the other
// candidates, so the caller can say so out loud instead of letting the session
// silently run on a model nobody picked. note is empty when there was nothing
// to choose between.
//
// An empty listing means the server told us nothing and is an error, as is an
// unreachable endpoint or a non-conforming response; callers keep their
// configured default when an error is returned.
func DetectModel(cfg *config.Config) (model, note string, err error) {
	ids, note, err := DetectModelList(cfg)
	if err != nil {
		return "", "", err
	}
	return ids[0], note, nil
}

// DetectModelList is DetectModel's listing-level variant (requirement 051):
// it returns every model id the endpoint reports, in the server's own order,
// together with the same ambiguity note DetectModel produces. Callers that
// want to offer a choice -- the interactive model switcher -- need the full
// list, not just the adopted first entry.
func DetectModelList(cfg *config.Config) (ids []string, note string, err error) {
	ic := NewInferenceClient(cfg)

	ctx, cancel := context.WithTimeout(context.Background(), modelsQueryTimeout)
	defer cancel()

	models, err := ic.ListModels(ctx)
	if err != nil {
		return nil, "", err
	}

	ids = make([]string, 0, len(models))
	for _, m := range models {
		if id := strings.TrimSpace(m.ID); id != "" {
			ids = append(ids, id)
		}
	}

	if len(ids) == 0 {
		return nil, "", fmt.Errorf("server at %s reported no models", cfg.APIEndpoint)
	}
	if len(ids) > 1 {
		// Several candidates: the first would be taken, but record that it was
		// a guess and what else was on offer. Copilot lists hundreds, so the
		// alternatives are collapsed rather than dumped in full.
		note = fmt.Sprintf("server at %s offers %d models; using the first (%s); other candidates: %s. Pass --model to choose one.",
			cfg.APIEndpoint, len(ids), ids[0], joinModelIDs(ids[1:]))
	}
	return ids, note, nil
}

// joinModelIDs lists candidate model ids for a message, collapsing long
// listings.
func joinModelIDs(ids []string) string {
	if len(ids) <= listedModelIDsShown {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s, ... and %d more", strings.Join(ids[:listedModelIDsShown], ", "), len(ids)-listedModelIDsShown)
}

// truncateOneLine flattens a server error body onto one line and caps its
// length so it can be embedded in a single-line message.
func truncateOneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		return s[:max] + "..."
	}
	return s
}
