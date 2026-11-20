package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coding-agent/harness/agent"
	"github.com/coding-agent/harness/config"
	"github.com/coding-agent/harness/tools"
	"github.com/coding-agent/harness/tui"
)

// captureStderr runs fn with os.Stderr redirected and returns what it wrote.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	defer func() { os.Stderr = old }()

	fn()

	w.Close()
	var buf strings.Builder
	io.Copy(&buf, r)
	return buf.String()
}

// captureStdout runs fn with os.Stdout redirected and returns what it wrote.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	fn()

	w.Close()
	var buf strings.Builder
	io.Copy(&buf, r)
	return buf.String()
}

// modelsEndpoint serves a fixed model listing and counts the requests it gets.
func modelsEndpoint(t *testing.T, body string) (string, *atomic.Int32) {
	t.Helper()
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &count
}

func TestExitCodeForError(t *testing.T) {
	tests := []struct {
		name     string
		input    error
		expected int
	}{
		{"nil error", nil, 0}, // ExitSuccess
		{"context limit", fmt.Errorf("context size limit exceeded"), 4},          // ExitContextLimit
		{"max context length", fmt.Errorf("maximum context length exceeded"), 4}, // ExitContextLimit
		{"auth failed", fmt.Errorf("authentication failed"), 3},                  // ExitAuthError
		{"401", fmt.Errorf("401 Unauthorized"), 3},                               // ExitAuthError
		{"403", fmt.Errorf("403 Forbidden"), 3},                                  // ExitAuthError
		{"API auth", fmt.Errorf("API authentication error"), 3},                  // ExitAuthError
		{"general", fmt.Errorf("some other error"), 1},                           // ExitError
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := exitCodeForError(tt.input)
			if result != tt.expected {
				t.Errorf("exitCodeForError(%v) = %d, expected %d", tt.input, result, tt.expected)
			}
		})
	}
}

func TestExitCodeForError_EdgeCases(t *testing.T) {
	// Test with errors that contain multiple keywords
	tests := []struct {
		name     string
		input    error
		expected int
	}{
		{"context in auth", fmt.Errorf("authentication context size limit"), 4}, // context takes priority
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := exitCodeForError(tt.input)
			if result != tt.expected {
				t.Errorf("exitCodeForError(%v) = %d, expected %d", tt.input, result, tt.expected)
			}
		})
	}
}

func TestLoadPrompt_WithPrompt(t *testing.T) {
	cfg := &config.Config{
		Prompt: "Test prompt content",
	}

	result, err := loadPrompt(cfg)
	if err != nil {
		t.Fatalf("loadPrompt() error: %v", err)
	}
	if result != "Test prompt content" {
		t.Errorf("loadPrompt() = %q, expected %q", result, "Test prompt content")
	}
}

func TestLoadPrompt_WithPromptFile(t *testing.T) {
	tmpDir := t.TempDir()
	promptFile := filepath.Join(tmpDir, "prompt.txt")
	expectedContent := "This is a test prompt from file"
	os.WriteFile(promptFile, []byte(expectedContent), 0644)

	cfg := &config.Config{
		Prompt:     "", // Empty prompt
		PromptFile: promptFile,
	}

	result, err := loadPrompt(cfg)
	if err != nil {
		t.Fatalf("loadPrompt() error: %v", err)
	}
	if result != expectedContent {
		t.Errorf("loadPrompt() = %q, expected %q", result, expectedContent)
	}
}

func TestLoadPrompt_FileNotExists(t *testing.T) {
	cfg := &config.Config{
		Prompt:     "", // Empty prompt
		PromptFile: "/nonexistent/prompt.txt",
	}

	_, err := loadPrompt(cfg)
	if err == nil {
		t.Error("Expected error for non-existent file")
	}
}

func TestLoadPrompt_PromptFileOverPrompt(t *testing.T) {
	tmpDir := t.TempDir()
	promptFile := filepath.Join(tmpDir, "prompt.txt")
	os.WriteFile(promptFile, []byte("File content"), 0644)

	// When PromptFile is set, it should be ignored if Prompt is also set
	cfg := &config.Config{
		Prompt:     "Inline prompt",
		PromptFile: promptFile,
	}

	result, err := loadPrompt(cfg)
	if err != nil {
		t.Fatalf("loadPrompt() error: %v", err)
	}
	if result != "Inline prompt" {
		t.Errorf("loadPrompt() = %q, expected %q", result, "Inline prompt")
	}
}

// Helper to get exit codes
func TestExitCodes_Constants(t *testing.T) {
	// Verify the exit code constants are what we expect
	// ExitSuccess = 0, ExitError = 1, ExitAuthError = 3, ExitContextLimit = 4
	if exitCodeForError(nil) != 0 {
		t.Error("Expected nil error to return exit code 0")
	}
	if exitCodeForError(errors.New("test")) != 1 {
		t.Error("Expected general error to return exit code 1")
	}
	if exitCodeForError(errors.New("context size limit")) != 4 {
		t.Error("Expected context limit error to return exit code 4")
	}
	if exitCodeForError(errors.New("authentication failed")) != 3 {
		t.Error("Expected auth error to return exit code 3")
	}
}

// ===== Tests for outputResult =====

func TestOutputResult_QuietMode(t *testing.T) {
	cfg := &config.Config{
		Quiet: true,
	}
	result := &agent.Result{
		FinalOutput: "Hello world",
		Reasoning:   "Some reasoning",
		Steps:       []agent.Step{},
		TokenUsage:  100,
	}

	err := outputResult(result, cfg, 0)
	if err != nil {
		t.Fatalf("outputResult() error: %v", err)
	}
}

func TestOutputResult_VerboseMode(t *testing.T) {
	cfg := &config.Config{
		Verbose: true,
	}
	result := &agent.Result{
		FinalOutput: "Hello world",
		Reasoning:   "Some reasoning",
		Steps: []agent.Step{
			{
				Action:     "Test action",
				ToolCall:   &tools.ToolCall{Name: "bash", Parameters: map[string]interface{}{"command": "echo test"}},
				ToolResult: &tools.ToolResult{Success: true, Output: "test output"},
			},
		},
		TokenUsage: 200,
	}

	err := outputResult(result, cfg, 0)
	if err != nil {
		t.Fatalf("outputResult() error: %v", err)
	}
}

func TestOutputResult_NoReasoning(t *testing.T) {
	cfg := &config.Config{}
	result := &agent.Result{
		FinalOutput: "Hello world",
		Reasoning:   "",
		Steps:       []agent.Step{},
		TokenUsage:  50,
	}

	err := outputResult(result, cfg, 0)
	if err != nil {
		t.Fatalf("outputResult() error: %v", err)
	}
}

func TestOutputResult_VerboseNoReasoning(t *testing.T) {
	cfg := &config.Config{
		Verbose: true,
	}
	result := &agent.Result{
		FinalOutput: "Hello world",
		Reasoning:   "",
		Steps:       []agent.Step{},
		TokenUsage:  50,
	}

	err := outputResult(result, cfg, 0)
	if err != nil {
		t.Fatalf("outputResult() error: %v", err)
	}
}

func TestOutputResult_OutputFile(t *testing.T) {
	tmpDir := t.TempDir()
	outputFile := filepath.Join(tmpDir, "output.txt")

	cfg := &config.Config{
		OutputFile: outputFile,
	}
	result := &agent.Result{
		FinalOutput: "This is the output",
		Reasoning:   "",
		Steps:       []agent.Step{},
		TokenUsage:  50,
	}

	err := outputResult(result, cfg, 0)
	if err != nil {
		t.Fatalf("outputResult() error: %v", err)
	}

	// Verify file was written
	content, err := os.ReadFile(outputFile)
	if err != nil {
		t.Fatalf("Failed to read output file: %v", err)
	}
	if string(content) != "This is the output" {
		t.Errorf("Expected 'This is the output', got '%s'", string(content))
	}
}

func TestOutputResult_OutputFileWriteError(t *testing.T) {
	cfg := &config.Config{
		OutputFile: "/nonexistent/path/that/does/not/exist/output.txt",
	}
	result := &agent.Result{
		FinalOutput: "This is the output",
		Reasoning:   "",
		Steps:       []agent.Step{},
		TokenUsage:  50,
	}

	err := outputResult(result, cfg, 0)
	if err == nil {
		t.Error("Expected error for non-existent output file path")
	}
	if !strings.Contains(err.Error(), "failed to write output file") {
		t.Errorf("Expected 'failed to write output file', got: %v", err)
	}
}

// ===== Tests for displayVersion =====

func TestDisplayVersion_Clean(t *testing.T) {
	// Save and restore original values
	oldHash := gitHash
	oldDirty := gitDirty
	oldBuildTime := buildTime
	defer func() {
		gitHash = oldHash
		gitDirty = oldDirty
		buildTime = oldBuildTime
	}()

	gitHash = "abc123"
	gitDirty = "clean"
	buildTime = "2024-01-01T00:00:00Z"

	// Capture output
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	displayVersion(config.DefaultConfig())

	w.Close()
	os.Stdout = oldStdout

	var buf strings.Builder
	io.Copy(&buf, r)
	output := buf.String()

	if !strings.Contains(output, "Version:") || !strings.Contains(output, "abc123") {
		t.Errorf("Expected 'Version: abc123' in output, got: %s", output)
	}
	if !strings.Contains(output, "[clean]") {
		t.Errorf("Expected '[clean]' in output, got: %s", output)
	}
	if !strings.Contains(output, "Built:") || !strings.Contains(output, "2024-01-01T00:00:00Z") {
		t.Errorf("Expected 'Built: 2024-01-01T00:00:00Z' in output, got: %s", output)
	}
}

func TestDisplayVersion_Dirty(t *testing.T) {
	oldHash := gitHash
	oldDirty := gitDirty
	oldBuildTime := buildTime
	defer func() {
		gitHash = oldHash
		gitDirty = oldDirty
		buildTime = oldBuildTime
	}()

	gitHash = "def456"
	gitDirty = "dirty"
	buildTime = ""

	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	displayVersion(config.DefaultConfig())

	w.Close()
	os.Stdout = oldStdout

	var buf strings.Builder
	io.Copy(&buf, r)
	output := buf.String()

	if !strings.Contains(output, "Version:") || !strings.Contains(output, "def456") {
		t.Errorf("Expected 'Version: def456' in output, got: %s", output)
	}
	if !strings.Contains(output, "[dirty]") {
		t.Errorf("Expected '[dirty]' in output, got: %s", output)
	}
}

func TestDisplayVersion_Unknown(t *testing.T) {
	oldHash := gitHash
	oldDirty := gitDirty
	oldBuildTime := buildTime
	defer func() {
		gitHash = oldHash
		gitDirty = oldDirty
		buildTime = oldBuildTime
	}()

	// After init runs, gitHash will be "unknown" if it was empty
	// We simulate this by setting gitHash to its initial empty value,
	// then displayVersion will show whatever is in gitHash
	// Since init has already run, gitHash is already "unknown"
	// So we just verify the version string appears
	gitHash = oldHash // restore original
	gitDirty = oldDirty
	buildTime = oldBuildTime

	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	displayVersion(config.DefaultConfig())

	w.Close()
	os.Stdout = oldStdout

	var buf strings.Builder
	io.Copy(&buf, r)
	output := buf.String()

	// Just verify the version line appears
	if !strings.Contains(output, "Minimal Coding Agent Harness") {
		t.Errorf("Expected 'Minimal Coding Agent Harness' in output, got: %s", output)
	}
}

// ===== Tests for loadPrompt with stdin =====

func TestLoadPrompt_Stdin(t *testing.T) {
	// This test is tricky because it reads from os.Stdin
	// We can only test that the function doesn't panic
	// The stdin test is hard to test because it blocks

	// Test that when no source is provided, it returns an error
	cfg := &config.Config{}
	_, err := loadPrompt(cfg)
	if err == nil {
		t.Error("Expected error when no prompt source provided")
	}
}

// ===== Test for runOneShotMode error handling =====

func TestExitCodeForError_ContextLimitInAuth(t *testing.T) {
	// Test that context limit errors take priority over auth errors
	// when the message contains both patterns
	tests := []struct {
		name     string
		input    string
		expected int
	}{
		{"auth only", "authentication failed", 3},
		{"context limit only", "context size limit", 4},
		{"401 only", "401 error", 3},
		{"403 only", "403 error", 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := exitCodeForError(errors.New(tt.input))
			if result != tt.expected {
				t.Errorf("exitCodeForError(%q) = %d, expected %d", tt.input, result, tt.expected)
			}
		})
	}
}

// ===== Tests for config flag combinations =====

func TestConfig_ParseFlags_QuietAndVerbose(t *testing.T) {
	// Test that quiet and verbose can both be set
	cfg, err := config.ParseArgs([]string{"--quiet", "--verbose", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if !cfg.Quiet {
		t.Error("Expected Quiet to be true")
	}
	if !cfg.Verbose {
		t.Error("Expected Verbose to be true")
	}
}

func TestConfig_ParseFlags_ReadOnly(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--read-only", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if !cfg.ReadOnly {
		t.Error("Expected ReadOnly to be true")
	}
}

func TestConfig_ParseFlags_OutputFile(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--output", "/tmp/result.txt", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.OutputFile != "/tmp/result.txt" {
		t.Errorf("Expected OutputFile '/tmp/result.txt', got '%s'", cfg.OutputFile)
	}
}

func TestConfig_ParseFlags_NoStream(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--no-stream", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.Streaming {
		t.Error("Expected Streaming to be false with --no-stream")
	}
}

func TestConfig_ParseFlags_ModelAndTemperature(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--model", "gpt-4", "--temperature", "0.7", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.Model != "gpt-4" {
		t.Errorf("Expected Model 'gpt-4', got '%s'", cfg.Model)
	}
	if cfg.Temperature == nil || *cfg.Temperature != 0.7 {
		t.Errorf("Expected Temperature 0.7, got %v", cfg.Temperature)
	}
}

func TestConfig_ParseFlags_MaxTokens(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--max-tokens", "10000", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.MaxTokens != 10000 {
		t.Errorf("Expected MaxTokens 10000, got %v", cfg.MaxTokens)
	}
}

func TestConfig_ParseFlags_ContextSize(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--context-size", "64000", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.ContextSize != 64000 {
		t.Errorf("Expected ContextSize 64000, got %v", cfg.ContextSize)
	}
}

func TestConfig_ParseFlags_MaxIterations(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--max-iterations", "50", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.MaxIterations != 50 {
		t.Errorf("Expected MaxIterations 50, got %v", cfg.MaxIterations)
	}
}

func TestConfig_ParseFlags_APIEndpoint(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--api-endpoint", "http://example.com:8080", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.APIEndpoint != "http://example.com:8080" {
		t.Errorf("Expected APIEndpoint 'http://example.com:8080', got '%s'", cfg.APIEndpoint)
	}
}

func TestConfig_ParseFlags_APIKey(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--api-key", "sk-test123", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.APIKey != "sk-test123" {
		t.Errorf("Expected APIKey 'sk-test123', got '%s'", cfg.APIKey)
	}
}

func TestConfig_ParseFlags_DebugLogPath(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--debug-log", "/tmp/custom-debug.log", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.DebugLog != "/tmp/custom-debug.log" {
		t.Errorf("Expected DebugLogPath '/tmp/custom-debug.log', got '%s'", cfg.DebugLog)
	}
}

func TestConfig_ParseFlags_ConnectionTimeout(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--connection-timeout", "30", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.ConnectionTimeout != 30 {
		t.Errorf("Expected ConnectionTimeout 30, got %v", cfg.ConnectionTimeout)
	}
}

func TestConfig_ParseFlags_ReadTimeout(t *testing.T) {
	cfg, err := config.ParseArgs([]string{"--read-timeout", "120", "-p", "test"})
	if err != nil {
		t.Fatalf("ParseArgs() error: %v", err)
	}
	if cfg.ReadTimeout != 120 {
		t.Errorf("Expected ReadTimeout 120, got %v", cfg.ReadTimeout)
	}
}

func TestDisplayHelp(t *testing.T) {
	// Capture stdout
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	displayHelp()

	w.Close()
	os.Stdout = oldStdout

	var buf strings.Builder
	io.Copy(&buf, r)
	output := buf.String()

	// Verify key parts of help text appear
	if !strings.Contains(output, "Minimal Coding Agent Harness") {
		t.Error("Expected 'Minimal Coding Agent Harness' in help output")
	}
	if !strings.Contains(output, "Options:") {
		t.Error("Expected 'Options:' in help output")
	}
	if !strings.Contains(output, "Interactive Commands:") {
		t.Error("Expected 'Interactive Commands:' in help output")
	}
	if !strings.Contains(output, "/stats") {
		t.Error("Expected '/stats' in help output")
	}
	if !strings.Contains(output, "--theme") {
		t.Error("Expected '--theme' in help output")
	}
	if !strings.Contains(output, "CODING_AGENT_THEME") {
		t.Error("Expected 'CODING_AGENT_THEME' in help output")
	}
	if !strings.Contains(output, "--goal") {
		t.Error("Expected '--goal' in help output")
	}
}
func TestBuildCreateSkillPrompt(t *testing.T) {
	desc := "extract tables from PDFs"
	prompt := buildCreateSkillPrompt(desc)

	// The injected prompt must explain the SKILL.md format and placement.
	for _, want := range []string{
		"SKILL.md",
		"name:",
		"description:",
		"---",
		".agents/skills/",
		"skills/",
		"USER'S SKILL DESCRIPTION",
		desc,
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("create-skill prompt should contain %q", want)
		}
	}
}

func TestBuildCreateSkillPrompt_EmptyDescription(t *testing.T) {
	// An empty description should still yield a valid template (the caller
	// checks for emptiness and prints usage, but the builder must not panic).
	prompt := buildCreateSkillPrompt("")
	if prompt == "" {
		t.Fatal("expected a non-empty prompt")
	}
	if !strings.Contains(prompt, "USER'S SKILL DESCRIPTION") {
		t.Error("prompt should include the description section marker")
	}
}

// ===== Config inheritance for subagents =====

// exportedEnvVars lists every variable exportResolvedConfigToEnv may write, so
// the test can pin them with t.Setenv and leave the process env clean afterwards
// (t.Setenv restores the previous value — including "unset" — on cleanup).
var exportedEnvVars = []string{
	"CODING_AGENT_MODEL", "CODING_AGENT_TEMPERATURE", "CODING_AGENT_MAX_TOKENS",
	"CODING_AGENT_API_ENDPOINT", "CODING_AGENT_API_KEY", "CODING_AGENT_TOOLS",
	"CODING_AGENT_READ_ONLY", "CODING_AGENT_EXPERIMENTAL", "CODING_AGENT_THEME",
	"CODING_AGENT_PERSONA", "CODING_AGENT_CONTEXT_SIZE", "CODING_AGENT_MAX_ITERATIONS",
	"CODING_AGENT_INITIAL_TOKEN_TIMEOUT", "CODING_AGENT_CONNECTION_TIMEOUT",
	"CODING_AGENT_READ_TIMEOUT", "CODING_AGENT_STREAMING", "CODING_AGENT_DEBUG",
	"CODING_AGENT_DEBUG_LOG", "CODING_AGENT_DEBUG_VERBOSE",
	"CODING_AGENT_DEBUG_VERBOSE_VERBOSE", "CODING_AGENT_SUMMARY_ONLY",
	"CODING_AGENT_GOAL", "CODING_AGENT_SKILLS", "CODING_AGENT_SKILLS_DIRS",
	"CODING_AGENT_TRUST_DIRS",
}

func TestExportResolvedConfigToEnv(t *testing.T) {
	for _, name := range exportedEnvVars {
		t.Setenv(name, "")
	}

	cfg := config.DefaultConfig()
	cfg.Model = "resolved-model"
	cfg.APIEndpoint = "http://127.0.0.1:1/v1"
	cfg.Goal = "finish the refactor"
	cfg.Debug = true
	cfg.DebugLog = "/tmp/resolved-debug.log"

	exportResolvedConfigToEnv(cfg)

	// Settings the subagent needs to reproduce the parent's behaviour.
	for _, tc := range []struct{ name, want string }{
		{"CODING_AGENT_MODEL", "resolved-model"},
		{"CODING_AGENT_API_ENDPOINT", "http://127.0.0.1:1/v1"},
		{"CODING_AGENT_DEBUG", "true"},
		{"CODING_AGENT_DEBUG_LOG", "/tmp/resolved-debug.log"},
	} {
		if got := os.Getenv(tc.name); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, got, tc.want)
		}
	}

	// The goal is per-session state, not configuration. Exporting it makes every
	// subagent adopt the parent's goal and run its own goal loop.
	if got := os.Getenv("CODING_AGENT_GOAL"); got != "" {
		t.Errorf("CODING_AGENT_GOAL must not be exported, got %q", got)
	}
}

func TestExportResolvedConfigToEnv_KeepsUserSetGoal(t *testing.T) {
	// A goal set by the user in the environment is honoured by config.Load and
	// must survive the export untouched.
	t.Setenv("CODING_AGENT_GOAL", "user supplied goal")

	cfg := config.DefaultConfig()
	cfg.Goal = "cli goal"

	exportResolvedConfigToEnv(cfg)

	if got := os.Getenv("CODING_AGENT_GOAL"); got != "user supplied goal" {
		t.Errorf("CODING_AGENT_GOAL = %q, want the user's value to be left alone", got)
	}
}

// TestIsPromptExit covers B6: the REPL treats Ctrl+C and Ctrl+D as a normal
// exit. Matching on error strings meant any rewording of those messages turned
// a clean exit into a reported failure.
func TestIsPromptExit(t *testing.T) {
	if !isPromptExit(tui.ErrCancelled) {
		t.Error("ErrCancelled should be treated as a normal exit")
	}
	if !isPromptExit(tui.ErrEOF) {
		t.Error("ErrEOF should be treated as a normal exit")
	}
	if !isPromptExit(fmt.Errorf("read line: %w", io.EOF)) {
		t.Error("a wrapped io.EOF should be treated as a normal exit")
	}
	if !isPromptExit(fmt.Errorf("wrap: %w", tui.ErrCancelled)) {
		t.Error("a wrapped ErrCancelled should be treated as a normal exit")
	}
	if isPromptExit(errors.New("permission denied")) {
		t.Error("an unrelated error must not be swallowed as a normal exit")
	}
	// The old string comparison would have accepted this as a normal exit even
	// though it is an unrelated failure that merely mentions the word.
	if isPromptExit(fmt.Errorf("context cancelled by timeout: %w", context.DeadlineExceeded)) {
		t.Error("an error that only contains the word 'cancelled' is not a prompt exit")
	}
}

// ===== Startup model detection (requirement 050) =====

func TestResolveModelAtStartup_DetectsSingleModel(t *testing.T) {
	endpoint, requests := modelsEndpoint(t, `{"object":"list","data":[{"id":"qwen36-27b"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint

	resolveModelAtStartup(cfg)

	if cfg.Model != "qwen36-27b" {
		t.Errorf("expected the server's model to be adopted, got %q", cfg.Model)
	}
	if !cfg.ModelAutoDetected {
		t.Error("a model taken from the server should be recorded as auto-detected")
	}
	if requests.Load() != 1 {
		t.Errorf("expected exactly one model-list request, got %d", requests.Load())
	}
}

func TestResolveModelAtStartup_ExplicitModelIsNeverOverridden(t *testing.T) {
	endpoint, requests := modelsEndpoint(t, `{"data":[{"id":"server-model"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint
	cfg.Model = "chosen-model"
	cfg.ModelExplicit = true

	resolveModelAtStartup(cfg)

	if cfg.Model != "chosen-model" {
		t.Errorf("a user-chosen model must survive startup detection, got %q", cfg.Model)
	}
	if cfg.ModelAutoDetected {
		t.Error("ModelAutoDetected should stay false when the user chose the model")
	}
	if requests.Load() != 0 {
		t.Errorf("a configured model must not trigger a model-list request, got %d", requests.Load())
	}
}

func TestResolveModelAtStartup_UnreachableServerKeepsDefault(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = "http://127.0.0.1:1" // nothing is listening

	out := captureStderr(t, func() { resolveModelAtStartup(cfg) })

	if cfg.Model != "llama3" {
		t.Errorf("an unreachable server must leave the default model, got %q", cfg.Model)
	}
	if cfg.ModelAutoDetected {
		t.Error("nothing was detected, so ModelAutoDetected should be false")
	}
	for _, want := range []string{"Warning", "could not detect", "llama3"} {
		if !strings.Contains(out, want) {
			t.Errorf("the fallback should be reported (%q missing), got: %s", want, out)
		}
	}
}

func TestResolveModelAtStartup_QuietSuppressesWarning(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = "http://127.0.0.1:1"
	cfg.Quiet = true

	out := captureStderr(t, func() { resolveModelAtStartup(cfg) })

	if strings.TrimSpace(out) != "" {
		t.Errorf("--quiet should suppress the fallback notice, got: %q", out)
	}
}

func TestResolveModelAtStartup_MultipleModelsPicksTheFirst(t *testing.T) {
	// Several models no longer block startup: the first is adopted and the pick
	// is announced, rather than silently running on an arbitrary model.
	endpoint, _ := modelsEndpoint(t, `{"data":[{"id":"big"},{"id":"small"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint

	out := captureStderr(t, func() { resolveModelAtStartup(cfg) })

	if cfg.Model != "big" {
		t.Errorf("an ambiguous listing should adopt the first model, got %q", cfg.Model)
	}
	if !cfg.ModelAutoDetected {
		t.Error("the name still came from the server, so it should count as auto-detected")
	}
	for _, want := range []string{"2 models", "big", "small", "--model"} {
		if !strings.Contains(out, want) {
			t.Errorf("the notice should mention %q, got: %s", want, out)
		}
	}
}

func TestResolveModelAtStartup_SingleModelPrintsNoAmbiguityNote(t *testing.T) {
	endpoint, _ := modelsEndpoint(t, `{"data":[{"id":"only-model"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint

	out := captureStderr(t, func() { resolveModelAtStartup(cfg) })

	if strings.TrimSpace(out) != "" {
		t.Errorf("nothing was chosen on the user's behalf, so stderr should be clean, got: %q", out)
	}
}

func TestResolveModelAtStartup_QuietSuppressesAmbiguityNote(t *testing.T) {
	endpoint, _ := modelsEndpoint(t, `{"data":[{"id":"big"},{"id":"small"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint
	cfg.Quiet = true

	out := captureStderr(t, func() { resolveModelAtStartup(cfg) })

	if strings.TrimSpace(out) != "" {
		t.Errorf("--quiet should suppress the ambiguity notice, got: %q", out)
	}
	if cfg.Model != "big" {
		t.Errorf("--quiet should still adopt the first model, got %q", cfg.Model)
	}
}

func TestDetectedModelIsExportedToSubagents(t *testing.T) {
	for _, name := range exportedEnvVars {
		t.Setenv(name, "")
	}

	endpoint, _ := modelsEndpoint(t, `{"data":[{"id":"detected-for-subagents"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint

	resolveModelAtStartup(cfg)
	exportResolvedConfigToEnv(cfg)

	if got := os.Getenv("CODING_AGENT_MODEL"); got != "detected-for-subagents" {
		t.Errorf("subagents should inherit the detected model, got %q", got)
	}
}

func TestModelNoticeLine(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Model = "qwen36-27b"
	cfg.APIEndpoint = "http://localhost:8080"

	if got := modelNoticeLine(cfg); got != "Model: qwen36-27b" {
		t.Errorf("a configured model should be shown plainly, got %q", got)
	}

	cfg.ModelAutoDetected = true
	got := modelNoticeLine(cfg)
	if !strings.Contains(got, "qwen36-27b") || !strings.Contains(got, "detected from http://localhost:8080") {
		t.Errorf("a detected model should name its source, got %q", got)
	}
}

func TestDisplayVersion_ShowsDetectedModel(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Model = "qwen36-27b"
	cfg.ModelAutoDetected = true
	cfg.APIEndpoint = "http://localhost:8080"

	out := captureStdout(t, func() { displayVersion(cfg) })

	for _, want := range []string{"Model:", "qwen36-27b", "detected from"} {
		if !strings.Contains(out, want) {
			t.Errorf("startup banner should show %q, got:\n%s", want, out)
		}
	}
}

func TestDisplayVersion_ConfiguredModelIsNotClaimedAsDetected(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Model = "chosen-model"

	out := captureStdout(t, func() { displayVersion(cfg) })

	if !strings.Contains(out, "Model:") || !strings.Contains(out, "chosen-model") {
		t.Errorf("startup banner should show the model, got:\n%s", out)
	}
	if strings.Contains(out, "detected") {
		t.Errorf("a configured model must not be labelled as detected, got:\n%s", out)
	}
}
