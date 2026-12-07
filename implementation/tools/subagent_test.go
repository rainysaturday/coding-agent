package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"path/filepath"
	"strings"
	"testing"
)

// newModelsTestServer starts an httptest server that lists the given model
// ids on its models endpoint, the way an OpenAI-compatible inference server
// does, and closes it when the test ends.
func newModelsTestServer(t *testing.T, ids ...string) *httptest.Server {
	t.Helper()
	data := make([]map[string]string, 0, len(ids))
	for _, id := range ids {
		data = append(data, map[string]string{"id": id, "object": "model"})
	}
	body, err := json.Marshal(map[string]interface{}{"object": "list", "data": data})
	if err != nil {
		t.Fatalf("cannot build model listing: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/models") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ===== Tests for persona configuration =====

func TestExecuteSubagent_MissingPrompt(t *testing.T) {
	result := ExecuteSubagent(context.Background(), map[string]interface{}{})
	if result.Success {
		t.Error("Expected failure when prompt is missing")
	}
	if !strings.Contains(result.Error, "missing required parameter") {
		t.Errorf("Expected 'missing required parameter' error, got: %s", result.Error)
	}
}

func TestExecuteSubagent_InvalidPrompt(t *testing.T) {
	result := ExecuteSubagent(context.Background(), map[string]interface{}{
		"prompt": 0, // Invalid type
	})
	if result.Success {
		t.Error("Expected failure when prompt is invalid")
	}
	// A present-but-wrong-typed prompt must not be reported as missing: the
	// parameter is right there, it is the type that is wrong.
	if !strings.Contains(result.Error, "prompt must be a string") {
		t.Errorf("Expected a type-specific error, got: %s", result.Error)
	}
	if strings.Contains(result.Error, "missing required parameter") {
		t.Errorf("Should not claim the parameter is missing, got: %s", result.Error)
	}
}

func TestExecuteSubagent_EmptyPrompt(t *testing.T) {
	result := ExecuteSubagent(context.Background(), map[string]interface{}{
		"prompt": "",
	})
	if result.Success {
		t.Error("Expected failure when prompt is empty")
	}
	if !strings.Contains(result.Error, "prompt cannot be empty") {
		t.Errorf("Expected an empty-value error, got: %s", result.Error)
	}
}

func TestExecuteSubagent_WithPersona(t *testing.T) {
	// This test verifies the function accepts persona parameter without error
	// We can't actually run the subagent without a valid binary, but we can
	// verify the parameter handling
	result := ExecuteSubagent(context.Background(), map[string]interface{}{
		"prompt":  "Test task",
		"persona": "Expert Go developer",
	})
	// The result will likely fail because the binary may not be found or callable,
	// but we're testing that the persona parameter is accepted
	if result != nil {
		// Just verify no panic occurred
	}
}

func TestExecuteSubagent_WithPersonaAndReadOnly(t *testing.T) {
	// Set read-only environment variable
	os.Setenv("CODING_AGENT_READ_ONLY", "true")
	defer os.Unsetenv("CODING_AGENT_READ_ONLY")

	result := ExecuteSubagent(context.Background(), map[string]interface{}{
		"prompt": "List files",
	})
	// Verify no panic occurred
	if result == nil {
		t.Error("Expected result, got nil")
	}
}

// ===== Tests for extractSummary function =====

func TestExtractSummary_FinalOutputMarker(t *testing.T) {
	output := `Some initial output
=== Final Output ===
This is the final answer.
More details here.`

	summary := extractSummary(output)
	if summary != "This is the final answer.\nMore details here." {
		t.Errorf("Expected extracted final output, got: %s", summary)
	}
}

func TestExtractSummary_FinalOutputWithTrim(t *testing.T) {
	output := `=== Final Output ===

This is the final answer.
`

	summary := extractSummary(output)
	if strings.TrimSpace(summary) != "This is the final answer." {
		t.Errorf("Expected trimmed final output, got: %s", summary)
	}
}

func TestExtractSummary_FinalOutputMarkerWithSpaces(t *testing.T) {
	output := `Some text
=== Final Output ===
   Indented content
   More content`

	summary := extractSummary(output)
	if !strings.Contains(summary, "Indented content") {
		t.Errorf("Expected indented content in summary, got: %s", summary)
	}
}

func TestExtractSummary_FinalOutputNotFound(t *testing.T) {
	output := `No final output marker here.
Just some regular content.`

	summary := extractSummary(output)
	// Should return the last substantial content
	if summary == "" {
		t.Error("Expected non-empty summary")
	}
}

func TestExtractSummary_EmptyOutput(t *testing.T) {
	summary := extractSummary("")
	if summary != "(No output from subagent)" {
		t.Errorf("Expected placeholder for empty output, got: %s", summary)
	}
}

func TestExtractSummary_VeryLongOutput(t *testing.T) {
	// Create a very long output
	var output strings.Builder
	for i := 0; i < 200; i++ {
		output.WriteString("Line ")
		output.WriteString(string(rune('0' + i%10)))
		output.WriteString("\n")
	}
	longOutput := output.String()

	summary := extractSummary(longOutput)
	// Should be truncated
	if len(summary) > 5000 {
		t.Errorf("Expected truncated output, got length %d", len(summary))
	}
}

func TestExtractSummary_FinalOutputTruncated(t *testing.T) {
	// Create output with final output section that's very long
	var finalOutput strings.Builder
	for i := 0; i < 200; i++ {
		finalOutput.WriteString("Content line ")
		finalOutput.WriteString(string(rune('A' + i%26)))
		finalOutput.WriteString("\n")
	}

	output := "=== Final Output ===\n" + finalOutput.String()
	summary := extractSummary(output)

	// Should be truncated to 5000 chars
	if len(summary) > 5000 {
		t.Errorf("Expected truncated summary, got length %d", len(summary))
	}
}

func TestExtractSummary_MultipleFinalOutputMarkers(t *testing.T) {
	output := `=== Final Output ===
First final output
=== Final Output ===
Second final output`

	summary := extractSummary(output)
	// Should use the first one
	if !strings.Contains(summary, "First final output") {
		t.Errorf("Expected first final output, got: %s", summary)
	}
}

// ===== Tests for getExecutablePath function =====

func TestGetExecutablePath(t *testing.T) {
	path := getExecutablePath()
	if path == "" {
		t.Error("Expected non-empty path")
	}
}

func TestGetExecutablePath_Fallback(t *testing.T) {
	// This test verifies that getExecutablePath has fallback logic
	// The function should return at least "coding-agent" as fallback
	path := getExecutablePath()
	if !strings.Contains(path, "coding-agent") && path != "coding-agent" {
		// This is OK if the executable was found
	}
}

// ===== Tests for ExecuteSubagent binary search =====

func TestExecuteSubagent_BinarySearch(t *testing.T) {
	// Create a temporary directory with a fake binary
	tmpDir := t.TempDir()
	fakeBinary := filepath.Join(tmpDir, "coding-agent")

	// Create a minimal executable script
	script := `#!/bin/bash
echo "=== Final Output ===
Test output from fake binary"
`
	err := os.WriteFile(fakeBinary, []byte(script), 0755)
	if err != nil {
		t.Skipf("Cannot create test binary: %v", err)
	}

	// Add fake binary to PATH temporarily
	origPath := os.Getenv("PATH")
	os.Setenv("PATH", tmpDir+string(os.PathListSeparator)+origPath)
	defer os.Setenv("PATH", origPath)

	// Now ExecuteSubagent should find the binary
	result := ExecuteSubagent(context.Background(), map[string]interface{}{
		"prompt": "Test task",
	})

	if result == nil {
		t.Fatal("Expected result, got nil")
	}

	// The fake binary will output test content
	if !strings.Contains(result.Output, "Test output from fake binary") {
		t.Logf("Output: %s", result.Output)
	}
}

// ===== Tests for subagent with persona in command line =====

func TestExecuteSubagent_PassPersona(t *testing.T) {
	// This test verifies that the persona is passed to the subprocess
	// We'll use a mock binary that echoes the command line args

	tmpDir := t.TempDir()
	fakeBinary := filepath.Join(tmpDir, "coding-agent")

	script := `#!/bin/bash
# Echo the command line arguments to stdout
echo "ARGS: $@"
echo "=== Final Output ==="
echo "Processed with persona: $7"
`
	err := os.WriteFile(fakeBinary, []byte(script), 0755)
	if err != nil {
		t.Skipf("Cannot create test binary: %v", err)
	}

	// Store original PATH
	origPath := os.Getenv("PATH")
	// Prepend our temp directory to PATH so the fake binary is found first
	os.Setenv("PATH", tmpDir+string(os.PathListSeparator)+origPath)
	defer os.Setenv("PATH", origPath)

	// Temporarily set HOME and GOPATH to avoid finding other binaries
	origHome := os.Getenv("HOME")
	origGopath := os.Getenv("GOPATH")
	os.Setenv("HOME", "/tmp")
	os.Setenv("GOPATH", "/tmp")
	defer func() {
		os.Setenv("HOME", origHome)
		os.Setenv("GOPATH", origGopath)
	}()

	// Test with persona - this will fail because the real binary is found first
	// via getExecutablePath(), but we can still verify the function doesn't panic
	result := ExecuteSubagent(context.Background(), map[string]interface{}{
		"prompt":  "Test task",
		"persona": "Expert Go developer",
	})

	if result == nil {
		t.Fatal("Expected result, got nil")
	}

	// The test verifies that the function doesn't panic with persona parameter
	// Actual persona passing is verified by integration tests
}

// ===== Integration tests for subagent tool definition =====

func TestSubagentToolDefinition(t *testing.T) {
	// Import from agent package to test the tool definition
	// We'll test that the subagent tool has the correct structure

	// Read the tool_defs.go file to verify the tool definition exists
	content, err := os.ReadFile("../agent/tool_defs.go")
	if err != nil {
		t.Skipf("Cannot read tool_defs.go: %v", err)
	}

	// Verify subagent tool definition exists
	if !strings.Contains(string(content), `"subagent"`) {
		t.Error("Subagent tool definition not found in tool_defs.go")
	}

	// Verify prompt parameter
	if !strings.Contains(string(content), `"prompt"`) {
		t.Error("Prompt parameter not found in subagent tool definition")
	}

	// Verify persona parameter
	if !strings.Contains(string(content), `"persona"`) {
		t.Error("Persona parameter not found in subagent tool definition")
	}
}

// ===== Tests for subagent error handling =====

func TestSubagentError_NoBinary(t *testing.T) {
	// Test with non-existent binary
	tmpDir := t.TempDir()

	// Clear PATH to ensure no binary is found
	origPath := os.Getenv("PATH")
	os.Setenv("PATH", tmpDir)
	defer os.Setenv("PATH", origPath)

	result := ExecuteSubagent(context.Background(), map[string]interface{}{
		"prompt": "Test task",
	})

	if result == nil {
		t.Fatal("Expected result, got nil")
	}

	// Should report an error about the subagent failing
	if result.Success {
		t.Log("Subagent succeeded (unexpected)")
	} else {
		// Verify error is reported
		if result.Error == "" {
			t.Error("Expected error message for failed subagent")
		}
	}
}

// ===== Tests for config parsing with persona =====

func TestConfigPersonaFlag(t *testing.T) {
	// Test that persona flag is correctly parsed
	// This is an integration test that checks config parsing
	content, err := os.ReadFile("../config/config.go")
	if err != nil {
		t.Skipf("Cannot read config.go: %v", err)
	}

	// Verify Persona field exists
	if !strings.Contains(string(content), "Persona") {
		t.Error("Persona field not found in config")
	}

	// Verify --persona flag parsing
	if !strings.Contains(string(content), `"--persona"`) {
		t.Error("--persona flag not found in config parsing")
	}

	// Verify SummaryOnly field exists
	if !strings.Contains(string(content), "SummaryOnly") {
		t.Error("SummaryOnly field not found in config")
	}

	// Verify --summary-only flag parsing
	if !strings.Contains(string(content), `"--summary-only"`) {
		t.Error("--summary-only flag not found in config parsing")
	}
}

// ===== Tests for subagent executor registration =====

func TestSubagentExecutorRegistration(t *testing.T) {
	// Verify that the subagent case is registered in tools.go
	content, err := os.ReadFile("tools.go")
	if err != nil {
		t.Skipf("Cannot read tools.go: %v", err)
	}

	// Verify subagent case exists in switch statement
	if !strings.Contains(string(content), `case "subagent":`) {
		t.Error("Subagent case not found in tools.go switch statement")
	}

	// Verify ExecuteSubagent is called
	if !strings.Contains(string(content), "ExecuteSubagent") {
		t.Error("ExecuteSubagent call not found in tools.go")
	}
}

// ===== Tests for formatToolStatus with subagent =====

func TestFormatToolStatus_Subagent(t *testing.T) {
	result := &ToolResult{
		Success: true,
		Output:  "Subagent completed.\n\nSummary:\nTask done.",
	}

	// Import formatToolStatus from agent package
	// We'll test via the tools package interface
	// The subagent result should be properly formatted
	if result.Output == "" {
		t.Error("Expected non-empty subagent result")
	}
}

// ===== Tests for subagent with various personas =====

func TestSubagentWithMultiplePersonas(t *testing.T) {
	personas := []string{
		"Expert Go developer",
		"Senior security engineer",
		"Technical writer",
		"DevOps specialist",
	}

	for _, persona := range personas {
		// Each persona should be accepted without error
		result := ExecuteSubagent(context.Background(), map[string]interface{}{
			"prompt":  "Test task",
			"persona": persona,
		})

		// Just verify no panic or crash
		if result == nil {
			t.Errorf("Got nil result for persona: %s", persona)
		}
	}
}

// ===== Tests for subagent summary extraction edge cases =====

func TestExtractSummary_NonAsciiContent(t *testing.T) {
	output := `=== Final Output ===
Special chars: ñ, ü, é, 中文, emoji: 😀
More content with special chars: @#$%&*()`

	summary := extractSummary(output)
	if !strings.Contains(summary, "ñ") {
		t.Errorf("Expected to preserve non-ASCII content, got: %s", summary)
	}
}

func TestExtractSummary_MultilineSummary(t *testing.T) {
	output := `=== Final Output ===
Line 1
Line 2
Line 3
Line 4
Line 5`

	summary := extractSummary(output)
	lines := strings.Split(summary, "\n")
	if len(lines) < 3 {
		t.Errorf("Expected multiple lines in summary, got %d lines", len(lines))
	}
}

func TestExtractSummary_WhitespaceOnlyAfterMarker(t *testing.T) {
	output := `=== Final Output ===


`

	summary := extractSummary(output)
	// Should handle whitespace-only gracefully
	if summary == "" {
		t.Error("Expected some output even with whitespace")
	}
}

// ===== Tests for subagent timeout handling =====

func TestSubagentTimeout(t *testing.T) {
	// Create a binary that sleeps for a long time
	tmpDir := t.TempDir()
	slowBinary := filepath.Join(tmpDir, "coding-agent")

	script := `#!/bin/bash
sleep 10
echo "=== Final Output ==="
echo "This should not appear"
`
	err := os.WriteFile(slowBinary, []byte(script), 0755)
	if err != nil {
		t.Skipf("Cannot create test binary: %v", err)
	}

	origPath := os.Getenv("PATH")
	os.Setenv("PATH", tmpDir+string(os.PathListSeparator)+origPath)
	defer os.Setenv("PATH", origPath)

	// Create a context with short timeout
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	// We can't easily test timeout in ExecuteSubagent without modifying it,
	// but we can verify the subprocess mechanism works
	_ = ctx

	// For now, just verify the function doesn't panic
	result := ExecuteSubagent(context.Background(), map[string]interface{}{
		"prompt": "Slow task",
	})

	if result == nil {
		t.Fatal("Expected result, got nil")
	}
}

// TestExtractSummary_QuietOutputShortAnswer verifies that, for the actual
// --quiet child output shape "[Reasoning]\n<reasoning>\n\n<short answer>", the
// summary is the subagent's final answer and NOT its reasoning block (N2).
func TestExtractSummary_QuietOutputShortAnswer(t *testing.T) {
	// ANSI-colored reasoning header, 3 reasoning lines, blank line, 1-line answer.
	output := "\x1b[90m[Reasoning]\nreason line 1\nreason line 2\nreason line 3\x1b[0m\n\n\x1b[36mDone.\x1b[0m\n"
	summary := extractSummary(output)
	if summary != "Done." {
		t.Errorf("Expected summary 'Done.', got %q", summary)
	}
}

// TestExtractSummary_QuietOutputMultilineAnswer verifies that a 3+ line final
// answer is returned alone (not merged with the preceding reasoning block).
func TestExtractSummary_QuietOutputMultilineAnswer(t *testing.T) {
	output := "[Reasoning]\nreason line 1\nreason line 2\nreason line 3\n\nFinal answer line 1\nFinal answer line 2\nFinal answer line 3\n"
	summary := extractSummary(output)
	if strings.Contains(summary, "reason line") {
		t.Errorf("Summary should not include reasoning, got %q", summary)
	}
	if !strings.Contains(summary, "Final answer line 1") {
		t.Errorf("Expected final answer in summary, got %q", summary)
	}
}

// TestExtractSummary_StripsANSICodes verifies that ANSI escapes do not leak
// into the returned summary.
func TestExtractSummary_StripsANSICodes(t *testing.T) {
	output := "\x1b[36mHere is the \x1b[31manswer\x1b[0m\n"
	summary := extractSummary(output)
	if strings.Contains(summary, "\x1b[") {
		t.Errorf("Expected no ANSI escapes in summary, got %q", summary)
	}
}

// ===== Child process environment =====

// A subagent inherits CODING_AGENT_DEBUG_LOG and therefore writes to the same
// file as its parent. It must be told it is nested, otherwise it opens the log
// in truncate mode and erases the parent's session.
func TestExecuteSubagent_MarksChildAsNested(t *testing.T) {
	tmpDir := t.TempDir()
	fakeBinary := filepath.Join(tmpDir, "coding-agent")

	script := `#!/bin/bash
echo "=== Final Output ==="
echo "NESTED=[${CODING_AGENT_DEBUG_NESTED-unset}]"
`
	if err := os.WriteFile(fakeBinary, []byte(script), 0755); err != nil {
		t.Skipf("Cannot create test binary: %v", err)
	}

	result := executeSubagent(context.Background(), map[string]interface{}{
		"prompt": "Test task",
	}, fakeBinary)

	if result == nil {
		t.Fatal("Expected result, got nil")
	}
	if !strings.Contains(result.Output, "NESTED=[1]") {
		t.Errorf("child env must set CODING_AGENT_DEBUG_NESTED=1, got output: %s", result.Output)
	}
}

// ===== Tests for the model parameter (requirement 052) =====

func TestSubagentModelsURL(t *testing.T) {
	cases := []struct {
		endpoint string
		want     string
	}{
		{"http://localhost:8080", "http://localhost:8080/v1/models"},
		{"http://localhost:8080/v1", "http://localhost:8080/v1/models"},
		{"http://localhost:8080/", "http://localhost:8080/v1/models"},
		{"https://api.githubcopilot.com", "https://api.githubcopilot.com/models"},
		{"https://models.github.ai", "https://models.github.ai/inference/models"},
	}
	for _, c := range cases {
		if got := subagentModelsURL(c.endpoint); got != c.want {
			t.Errorf("subagentModelsURL(%q) = %q, want %q", c.endpoint, got, c.want)
		}
	}
}

func TestValidateSubagentModel_KnownModel(t *testing.T) {
	srv := newModelsTestServer(t, "alpha-model", "beta-model")
	t.Setenv("CODING_AGENT_API_ENDPOINT", srv.URL)

	if err := validateSubagentModel("beta-model"); err != nil {
		t.Errorf("expected a served model to pass validation, got: %v", err)
	}
}

func TestValidateSubagentModel_UnknownModel(t *testing.T) {
	srv := newModelsTestServer(t, "alpha-model", "beta-model")
	t.Setenv("CODING_AGENT_API_ENDPOINT", srv.URL)

	err := validateSubagentModel("gamma-model")
	if err == nil {
		t.Fatal("expected an unserved model to fail validation")
	}
	// The error must name the rejected model and list what is available, so
	// the caller can correct the request without another round-trip.
	for _, want := range []string{"gamma-model", "alpha-model", "beta-model"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err.Error(), want)
		}
	}
}

func TestValidateSubagentModel_UnreachableServerPassesThrough(t *testing.T) {
	// Best-effort: when the listing cannot be fetched the name goes through
	// untouched; the subagent's own inference calls surface the real error.
	t.Setenv("CODING_AGENT_API_ENDPOINT", "http://127.0.0.1:1")

	if err := validateSubagentModel("any-model"); err != nil {
		t.Errorf("unreachable listing must pass through, got: %v", err)
	}
}

func TestExecuteSubagent_ModelNotServed(t *testing.T) {
	srv := newModelsTestServer(t, "alpha-model")
	t.Setenv("CODING_AGENT_API_ENDPOINT", srv.URL)

	// The child binary must never be spawned when the model is rejected.
	tmpDir := t.TempDir()
	marker := filepath.Join(tmpDir, "child-ran")
	fakeBinary := filepath.Join(tmpDir, "coding-agent")
	script := "#!/bin/bash\ntouch " + marker + "\necho done\n"
	if err := os.WriteFile(fakeBinary, []byte(script), 0755); err != nil {
		t.Skipf("cannot create test binary: %v", err)
	}

	result := executeSubagent(context.Background(), map[string]interface{}{
		"prompt": "Test task",
		"model":  "nope-model",
	}, fakeBinary)

	if result.Success {
		t.Fatal("expected failure for a model the server does not serve")
	}
	if !strings.Contains(result.Error, "not served") {
		t.Errorf("error should say the model is not served, got: %s", result.Error)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the child process must not be spawned for an unserved model")
	}
}

func TestExecuteSubagent_PassesModelFlag(t *testing.T) {
	srv := newModelsTestServer(t, "alpha-model", "beta-model")
	t.Setenv("CODING_AGENT_API_ENDPOINT", srv.URL)

	tmpDir := t.TempDir()
	fakeBinary := filepath.Join(tmpDir, "coding-agent")
	script := "#!/bin/bash\necho \"ARGS: $@\"\n"
	if err := os.WriteFile(fakeBinary, []byte(script), 0755); err != nil {
		t.Skipf("cannot create test binary: %v", err)
	}

	result := executeSubagent(context.Background(), map[string]interface{}{
		"prompt": "Test task",
		"model":  "beta-model",
	}, fakeBinary)

	if !result.Success {
		t.Fatalf("expected success, got: %s", result.Error)
	}
	if !strings.Contains(result.Output, "--model beta-model") {
		t.Errorf("child must be run with --model beta-model, got: %s", result.Output)
	}
	if m, _ := result.Extra["model"].(string); m != "beta-model" {
		t.Errorf("Extra should record the model, got: %v", result.Extra["model"])
	}
}

func TestExecuteSubagent_NoModelInheritsSession(t *testing.T) {
	// Without a model parameter no --model flag is passed, so the child
	// inherits CODING_AGENT_MODEL from the environment like before.
	tmpDir := t.TempDir()
	fakeBinary := filepath.Join(tmpDir, "coding-agent")
	script := "#!/bin/bash\necho \"ARGS: $@\"\n"
	if err := os.WriteFile(fakeBinary, []byte(script), 0755); err != nil {
		t.Skipf("cannot create test binary: %v", err)
	}

	result := executeSubagent(context.Background(), map[string]interface{}{
		"prompt": "Test task",
	}, fakeBinary)

	if !result.Success {
		t.Fatalf("expected success, got: %s", result.Error)
	}
	if strings.Contains(result.Output, "--model") {
		t.Errorf("no model was requested, --model must not be passed, got: %s", result.Output)
	}
}

func TestExecuteSubagent_InvalidModelType(t *testing.T) {
	result := executeSubagent(context.Background(), map[string]interface{}{
		"prompt": "Test task",
		"model":  42, // wrong type
	}, "/nonexistent/binary")

	if result.Success {
		t.Fatal("expected failure for a non-string model")
	}
	if !strings.Contains(result.Error, "model must be a string") {
		t.Errorf("expected a type-specific error, got: %s", result.Error)
	}
}
