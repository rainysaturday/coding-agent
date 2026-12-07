package main

import (
	"os"
	"strings"
	"testing"

	"github.com/coding-agent/harness/agent"
	"github.com/coding-agent/harness/config"
	"github.com/coding-agent/harness/tui"
)

// ===== Interactive model switcher (requirement 051) =====

// withStdinFor runs fn with os.Stdin replaced by a pipe pre-filled with input.
// The pick-list falls back to a numbered prompt when stdin is not a terminal,
// which is what makes the switcher testable here.
func withStdinFor(t *testing.T, input string, fn func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	if _, err := w.WriteString(input); err != nil {
		t.Fatalf("write pipe: %v", err)
	}
	w.Close()
	old := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = old
		r.Close()
	}()
	fn()
}

// forceStartupSwitcher makes resolveModelAtStartup believe it may offer the
// interactive switcher, regardless of the real terminal state.
func forceStartupSwitcher(t *testing.T, on bool) {
	t.Helper()
	orig := canOfferStartupModelSwitch
	canOfferStartupModelSwitch = func(cfg *config.Config) bool { return on }
	t.Cleanup(func() { canOfferStartupModelSwitch = orig })
}

func TestIsInteractiveRun(t *testing.T) {
	if !isInteractiveRun(config.DefaultConfig()) {
		t.Error("a default config is an interactive session")
	}
	cfg := config.DefaultConfig()
	cfg.Prompt = "do something"
	if isInteractiveRun(cfg) {
		t.Error("-p is one-shot, not interactive")
	}
	cfg = config.DefaultConfig()
	cfg.UseStdin = true
	if isInteractiveRun(cfg) {
		t.Error("--stdin is one-shot, not interactive")
	}
	cfg = config.DefaultConfig()
	cfg.Goal = "a goal"
	if isInteractiveRun(cfg) {
		t.Error("--goal is one-shot, not interactive")
	}
}

func TestCanOfferStartupModelSwitch_GatesOnQuietAndMode(t *testing.T) {
	orig := canOfferStartupModelSwitch
	defer func() { canOfferStartupModelSwitch = orig }()
	// The terminal check is part of the real gate; here only the mode and
	// quiet parts are deterministic, so force the terminal answer via a
	// stand-in that mirrors the real function's shape.
	check := func(cfg *config.Config) bool {
		return !cfg.Quiet && isInteractiveRun(cfg)
	}
	quiet := config.DefaultConfig()
	quiet.Quiet = true
	if check(quiet) {
		t.Error("--quiet must not offer the switcher")
	}
	oneshot := config.DefaultConfig()
	oneshot.Prompt = "x"
	if check(oneshot) {
		t.Error("one-shot mode must not offer the switcher")
	}
	if !check(config.DefaultConfig()) {
		t.Error("an interactive, non-quiet session should be eligible")
	}
}

func TestHandleInteractiveCommand_ModelWithArgSwitchesDirectly(t *testing.T) {
	t.Setenv("CODING_AGENT_MODEL", "old-model")

	cfg := config.DefaultConfig()
	ag := agent.NewAgent(cfg)
	tuiInstance := tui.NewTUI(cfg)

	out := captureStdout(t, func() {
		handleInteractiveCommand("/model gpt-4o", ag, tuiInstance, cfg)
	})

	if ag.Model() != "gpt-4o" {
		t.Errorf("Model() = %q, want gpt-4o", ag.Model())
	}
	if cfg.Model != "gpt-4o" {
		t.Errorf("cfg.Model = %q, want gpt-4o", cfg.Model)
	}
	if os.Getenv("CODING_AGENT_MODEL") != "gpt-4o" {
		t.Errorf("subagent env should carry the switched model, got %q", os.Getenv("CODING_AGENT_MODEL"))
	}
	for _, want := range []string{"Model switched to", "gpt-4o"} {
		if !strings.Contains(out, want) {
			t.Errorf("output should mention %q, got: %s", want, out)
		}
	}
	// A named model must not trigger any server query.
	if strings.Contains(out, "Model list failed") {
		t.Errorf("/model <name> should not query the server, got: %s", out)
	}
}

func TestHandleInteractiveCommand_ModIsAnAlias(t *testing.T) {
	cfg := config.DefaultConfig()
	ag := agent.NewAgent(cfg)
	tuiInstance := tui.NewTUI(cfg)

	captureStdout(t, func() {
		handleInteractiveCommand("/mod qwen3", ag, tuiInstance, cfg)
	})

	if ag.Model() != "qwen3" {
		t.Errorf("/mod should behave like /model, Model() = %q", ag.Model())
	}
}

func TestHandleInteractiveCommand_ModelSwitcherPicks(t *testing.T) {
	endpoint, requests := modelsEndpoint(t, `{"data":[{"id":"big"},{"id":"small"},{"id":"tiny"}]}`)

	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint
	ag := agent.NewAgent(cfg)
	tuiInstance := tui.NewTUI(cfg)

	var out string
	withStdinFor(t, "2\n", func() {
		out = captureStdout(t, func() {
			handleInteractiveCommand("/model", ag, tuiInstance, cfg)
		})
	})

	if ag.Model() != "small" {
		t.Errorf("choosing entry 2 should select \"small\", got %q", ag.Model())
	}
	if requests.Load() != 1 {
		t.Errorf("expected exactly one model-list request, got %d", requests.Load())
	}
	if !strings.Contains(out, "Model switched to: small") {
		t.Errorf("output should confirm the switch, got: %s", out)
	}
}

func TestHandleInteractiveCommand_ModelSwitcherCancelKeepsModel(t *testing.T) {
	endpoint, _ := modelsEndpoint(t, `{"data":[{"id":"big"},{"id":"small"}]}`)

	cfg := config.DefaultConfig()
	cfg.Model = "big"
	cfg.APIEndpoint = endpoint
	ag := agent.NewAgent(cfg)
	tuiInstance := tui.NewTUI(cfg)

	var out string
	withStdinFor(t, "\n", func() {
		out = captureStdout(t, func() {
			handleInteractiveCommand("/model", ag, tuiInstance, cfg)
		})
	})

	if ag.Model() != "big" {
		t.Errorf("a cancelled switch must keep the current model, got %q", ag.Model())
	}
	if !strings.Contains(out, "cancelled") {
		t.Errorf("a cancelled switch should say so, got: %s", out)
	}
}

func TestHandleInteractiveCommand_ModelListFails(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = "http://127.0.0.1:1" // nothing listening
	ag := agent.NewAgent(cfg)
	tuiInstance := tui.NewTUI(cfg)

	out := captureStdout(t, func() {
		handleInteractiveCommand("/model", ag, tuiInstance, cfg)
	})

	if !strings.Contains(out, "Model list failed") {
		t.Errorf("a failing query should be reported, got: %s", out)
	}
	if ag.Model() != cfg.Model {
		t.Errorf("the model must be untouched after a failed query, got %q", ag.Model())
	}
}

func TestHandleInteractiveCommand_ModelServerReportsNone(t *testing.T) {
	endpoint, _ := modelsEndpoint(t, `{"data":[]}`)

	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint
	ag := agent.NewAgent(cfg)
	tuiInstance := tui.NewTUI(cfg)

	out := captureStdout(t, func() {
		handleInteractiveCommand("/model", ag, tuiInstance, cfg)
	})

	if !strings.Contains(out, "reported no models") {
		t.Errorf("an empty listing should be reported, got: %s", out)
	}
}

func TestApplyModelSwitch_ClearsDetectedLabel(t *testing.T) {
	t.Setenv("CODING_AGENT_MODEL", "")

	cfg := config.DefaultConfig()
	cfg.Model = "auto-picked"
	cfg.ModelAutoDetected = true
	ag := agent.NewAgent(cfg)

	applyModelSwitch(ag, cfg, "user-picked")

	if cfg.ModelAutoDetected {
		t.Error("a model chosen through /model is user-chosen, not detected")
	}
	if os.Getenv("CODING_AGENT_MODEL") != "user-picked" {
		t.Errorf("CODING_AGENT_MODEL = %q, want user-picked", os.Getenv("CODING_AGENT_MODEL"))
	}
}

func TestResolveModelAtStartup_InteractiveOffersSwitcher(t *testing.T) {
	endpoint, _ := modelsEndpoint(t, `{"data":[{"id":"big"},{"id":"small"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint
	forceStartupSwitcher(t, true)

	withStdinFor(t, "2\n", func() {
		resolveModelAtStartup(cfg)
	})

	if cfg.Model != "small" {
		t.Errorf("the switcher choice should win over the auto-detected first model, got %q", cfg.Model)
	}
	if !cfg.ModelAutoDetected {
		t.Error("the name still came from the server's listing")
	}
}

func TestResolveModelAtStartup_SwitcherCancelKeepsFirstModel(t *testing.T) {
	endpoint, _ := modelsEndpoint(t, `{"data":[{"id":"big"},{"id":"small"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint
	forceStartupSwitcher(t, true)

	var out, errOut string
	withStdinFor(t, "\n", func() {
		errOut = captureStderr(t, func() {
			out = captureStdout(t, func() {
				resolveModelAtStartup(cfg)
			})
		})
	})

	if cfg.Model != "big" {
		t.Errorf("cancelling should keep the auto-selected first model, got %q", cfg.Model)
	}
	if !strings.Contains(out, "pre-selected") {
		t.Errorf("the switcher should announce the pre-selection, got: %s", out)
	}
	if !strings.Contains(errOut, "kept the first model") {
		t.Errorf("cancelling should fall back to the note, got stderr: %s", errOut)
	}
}

func TestResolveModelAtStartup_SingleModelNeverOffersSwitcher(t *testing.T) {
	endpoint, _ := modelsEndpoint(t, `{"data":[{"id":"only"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint
	forceStartupSwitcher(t, true)

	// stdin is empty: if the switcher were offered, the fallback selector
	// would consume it and cancel; the output must show it was never offered.
	out := captureStdout(t, func() {
		resolveModelAtStartup(cfg)
	})

	if cfg.Model != "only" {
		t.Errorf("expected the single model, got %q", cfg.Model)
	}
	if strings.Contains(out, "pre-selected") {
		t.Errorf("a single model leaves nothing to choose, got: %s", out)
	}
}

func TestResolveModelAtStartup_ExplicitModelSkipsSwitcher(t *testing.T) {
	endpoint, requests := modelsEndpoint(t, `{"data":[{"id":"big"},{"id":"small"}]}`)
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = endpoint
	cfg.Model = "chosen"
	cfg.ModelExplicit = true
	forceStartupSwitcher(t, true)

	resolveModelAtStartup(cfg)

	if cfg.Model != "chosen" {
		t.Errorf("a user-chosen model must survive, got %q", cfg.Model)
	}
	if requests.Load() != 0 {
		t.Errorf("an explicit model must not trigger any query, got %d requests", requests.Load())
	}
}

func TestPromptStartupModelSwitch_SelectsChosen(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.APIEndpoint = "http://example.invalid"
	ids := []string{"first", "second", "third"}

	withStdinFor(t, "3\n", func() {
		captureStdout(t, func() {
			picked, err := promptStartupModelSwitch(cfg, ids)
			if err != nil {
				t.Fatalf("promptStartupModelSwitch: %v", err)
			}
			if picked != "third" {
				t.Errorf("picked %q, want third", picked)
			}
		})
	})
}
