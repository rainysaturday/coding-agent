// Package config handles configuration for the coding agent.
package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// IsGitHubCopilotEndpoint checks whether the given API endpoint URL
// points to a GitHub Copilot API.  This is a shared utility to avoid
// duplicating the detection logic across packages (see also
// InferenceClient.isCopilotEndpoint in inference/inference.go).
//
// Detection is based on the URL host rather than a raw substring match,
// which avoids false positives from unrelated strings (e.g. an attacker
// hosting a service at "githubcopilot.com.evil.example").
func IsGitHubCopilotEndpoint(endpoint string) bool {
	return isHostOrSubdomain(endpoint, "githubcopilot.com")
}

// IsGitHubModelsEndpoint checks whether the given API endpoint URL points
// to a GitHub Models API (models.github.ai).
func IsGitHubModelsEndpoint(endpoint string) bool {
	return isHostOrSubdomain(endpoint, "github.ai")
}

// isHostOrSubdomain reports whether the endpoint's host equals domain or
// is a subdomain of it. Any existing scheme or path is ignored. Malformed
// URLs are treated as not matching.
func isHostOrSubdomain(endpoint, domain string) bool {
	if !strings.HasPrefix(domain, ".") {
		domain = "." + domain
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host == strings.TrimPrefix(domain, ".") || strings.HasSuffix(host, domain)
}

// Config holds all configuration for the agent.
type Config struct {
	// Mode
	Prompt      string
	PromptFile  string
	UseStdin    bool
	Goal        string
	ContextFile string // Path to context file for loading (new)
	ShowHelp    bool
	ShowVersion bool
	ConfigFile  string
	ListTools   bool // When true, list available tools and exit

	// Tools customization
	Tools []string // Custom tool list (comma-separated tool names)

	// Read-only mode
	// Experimental mode
	Experimental bool // When true, enables experimental features like subagent tool
	ReadOnly     bool
	NoDumpOnExit bool // Disable automatic context dump on exit (new)

	// Inference settings
	Model       string
	Temperature *float64
	MaxTokens   int
	ContextSize int
	Streaming   bool
	// ModelExplicit records whether Model came from the user (--model,
	// CODING_AGENT_MODEL or a config file) rather than from DefaultConfig.
	// When it is false the model is resolved by asking the inference server for
	// its model list at startup (requirement 050).
	ModelExplicit bool
	// ModelAutoDetected records that Model was obtained from the server's model
	// list instead of being configured, so startup output can say so.
	ModelAutoDetected bool

	// API settings
	APIEndpoint string
	APIKey      string

	// Output settings
	Verbose    bool
	Quiet      bool
	OutputFile string
	// Typewriter animates streamed tokens in the terminal UI: they are buffered
	// briefly and released one character at a time (requirement 049). Disable
	// it for plain, immediate output.
	Typewriter bool

	// Theme settings
	Theme string

	// Web UI settings
	Web                   bool   // When true, start the web UI server instead of the terminal UI
	WebAddr               string // Listen address for the web UI (default: 127.0.0.1)
	WebPort               int    // Listen port for the web UI (default: 8080)
	WebSessionIdleTimeout int    // Idle timeout for web sessions in seconds (0 disables reaping)

	// Persona settings
	Persona     string
	SummaryOnly bool // When true, only output the final summary (used by subagents)

	// Skills settings
	Skills     bool     // When true, enable Agent Skills discovery (default: on)
	SkillsDirs []string // Custom skill search directories (--skills-dir, repeatable)
	TrustDirs  []string // Directories trusted for project-level skill loading (--trust, repeatable)

	// Timeout settings (in seconds)
	InitialTokenTimeout int
	ConnectionTimeout   int
	ReadTimeout         int

	// Agent settings
	MaxIterations int

	// Debug settings
	Debug               bool
	DebugLog            string
	DebugVerbose        bool
	DebugVerboseVerbose bool
}

// DefaultConfig returns a config with default values.
func DefaultConfig() *Config {
	return &Config{
		Model:                 "llama3",
		Temperature:           nil,
		MaxTokens:             64000,
		ContextSize:           128000,
		Streaming:             true,
		Typewriter:            true,                    // streamed tokens animate unless disabled
		InitialTokenTimeout:   24 * 60 * 60,            // 24 hours default
		ConnectionTimeout:     24 * 60 * 60,            // 24 hours default
		ReadTimeout:           24 * 60 * 60,            // 24 hours default
		APIEndpoint:           "http://localhost:8080", // llama.cpp default
		MaxIterations:         1000,                    // Default max iterations for loop protection
		Debug:                 false,
		DebugLog:              "debug.log",
		WebAddr:               "127.0.0.1",
		WebPort:               8080,
		WebSessionIdleTimeout: 1800, // 30 minutes; 0 disables reaping
		Skills:                true, // Skill discovery is on by default
	}
}

// ParseArgs parses command-line arguments and returns a Config.
func ParseArgs(args []string) (*Config, error) {
	cfg := DefaultConfig()

	// First pass: check for config file flag
	for i := 0; i < len(args); i++ {
		if args[i] == "--config" && i+1 < len(args) {
			cfg.ConfigFile = args[i+1]
			break
		}
	}

	// Load config file if specified
	if cfg.ConfigFile != "" {
		if err := loadConfigFile(cfg.ConfigFile, cfg); err != nil {
			return nil, fmt.Errorf("failed to load config file: %w", err)
		}
	}

	// Load from environment variables (overrides config file)
	if err := loadEnv(cfg); err != nil {
		return nil, err
	}

	// Parse command-line arguments (overrides env and config file)
	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch arg {
		case "-h", "--help":
			cfg.ShowHelp = true
		case "-v", "--version":
			cfg.ShowVersion = true
		case "-p", "--prompt":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--prompt requires an argument")
			}
			i++
			cfg.Prompt = args[i]
		case "--stdin":
			cfg.UseStdin = true
		case "--goal":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--goal requires an argument")
			}
			i++
			cfg.Goal = args[i]
		case "--prompt-file":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--prompt-file requires an argument")
			}
			i++
			cfg.PromptFile = args[i]
		case "--load":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--load requires an argument")
			}
			i++
			cfg.ContextFile = args[i]
		case "--no-dump-on-exit":
			cfg.NoDumpOnExit = true
		case "--config":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--config requires an argument")
			}
			i++
			cfg.ConfigFile = args[i]
		case "--model":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--model requires an argument")
			}
			i++
			cfg.Model = args[i]
			cfg.ModelExplicit = true
		case "--temperature":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--temperature requires an argument")
			}
			i++
			tempVal, err := strconv.ParseFloat(args[i], 64)
			if err != nil {
				return nil, fmt.Errorf("invalid temperature: %v", err)
			}
			cfg.Temperature = &tempVal
		case "--max-tokens":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--max-tokens requires an argument")
			}
			i++
			maxTokens, err := strconv.Atoi(args[i])
			if err != nil {
				return nil, fmt.Errorf("invalid max-tokens: %v", err)
			}
			cfg.MaxTokens = maxTokens
		case "--initial-token-timeout":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--initial-token-timeout requires an argument")
			}
			i++
			initTimeout, err := strconv.Atoi(args[i])
			if err != nil {
				return nil, fmt.Errorf("invalid initial-token-timeout: %v", err)
			}
			cfg.InitialTokenTimeout = initTimeout
		case "--max-iterations":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--max-iterations requires an argument")
			}
			i++
			maxIterations, err := strconv.Atoi(args[i])
			if err != nil {
				return nil, fmt.Errorf("invalid max-iterations: %v", err)

			}
			cfg.MaxIterations = maxIterations
		case "--context-size":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--context-size requires an argument")
			}
			i++
			ctxSize, err := strconv.Atoi(args[i])
			if err != nil {
				return nil, fmt.Errorf("invalid context-size: %v", err)
			}
			cfg.ContextSize = ctxSize
		case "--no-stream":
			cfg.Streaming = false
		case "--no-typewriter":
			cfg.Typewriter = false
		case "--api-endpoint":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--api-endpoint requires an argument")
			}
			i++
			cfg.APIEndpoint = args[i]
		case "--connection-timeout":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--connection-timeout requires an argument")
			}
			i++
			connTimeout, err := strconv.Atoi(args[i])
			if err != nil {
				return nil, fmt.Errorf("invalid connection-timeout: %v", err)
			}
			cfg.ConnectionTimeout = connTimeout
		case "--read-timeout":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--read-timeout requires an argument")
			}
			i++
			readTimeout, err := strconv.Atoi(args[i])
			if err != nil {
				return nil, fmt.Errorf("invalid read-timeout: %v", err)
			}
			cfg.ReadTimeout = readTimeout
		case "--verbose":
			cfg.Verbose = true
		case "--quiet":
			cfg.Quiet = true
		case "--read-only":
			cfg.ReadOnly = true
		case "--experimental":
			cfg.Experimental = true
		case "--output":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--output requires an argument")
			}
			i++
			cfg.OutputFile = args[i]
		case "--debug":
			cfg.Debug = true
		case "--debug-log":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--debug-log requires an argument")
			}
			i++
			cfg.DebugLog = args[i]
		case "--debug-verbose":
			cfg.DebugVerbose = true
		case "--debug-verbose-verbose":
			cfg.DebugVerboseVerbose = true
		case "--api-key":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--api-key requires an argument")
			}
			i++
			cfg.APIKey = args[i]
		case "--persona":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--persona requires an argument")
			}
			i++
			cfg.Persona = args[i]
		case "--summary-only":
			cfg.SummaryOnly = true
		case "--theme":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--theme requires an argument")
			}
			i++
			cfg.Theme = args[i]
		case "--tools":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--tools requires a comma-separated list of tool names")
			}
			i++
			// Parse comma-separated tool names
			toolStr := args[i]
			cfg.Tools = strings.Split(toolStr, ",")
			// Trim whitespace from each tool name
			for j, t := range cfg.Tools {
				cfg.Tools[j] = strings.TrimSpace(t)
			}
		case "--list-tools":
			cfg.ListTools = true
		case "--web":
			cfg.Web = true
		case "--web-addr":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--web-addr requires an argument")
			}
			i++
			cfg.WebAddr = args[i]
		case "--web-port":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--web-port requires an argument")
			}
			i++
			webPort, err := strconv.Atoi(args[i])
			if err != nil {
				return nil, fmt.Errorf("invalid web-port: %v", err)
			}
			cfg.WebPort = webPort
		case "--web-session-idle-timeout":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--web-session-idle-timeout requires an argument")
			}
			i++
			idleTimeout, err := strconv.Atoi(args[i])
			if err != nil {
				return nil, fmt.Errorf("invalid web-session-idle-timeout: %v", err)
			}
			cfg.WebSessionIdleTimeout = idleTimeout
		case "--skills":
			cfg.Skills = true
		case "--no-skills":
			cfg.Skills = false
		case "--skills-dir":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--skills-dir requires an argument")
			}
			i++
			cfg.SkillsDirs = append(cfg.SkillsDirs, args[i])
		case "--trust":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--trust requires an argument")
			}
			i++
			cfg.TrustDirs = append(cfg.TrustDirs, args[i])
		default:
			if strings.HasPrefix(arg, "-") {
				return nil, fmt.Errorf("unknown flag: %s", arg)
			}
		}
	}

	// Validate config
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// parseConfigInt parses a numeric setting, reporting the key and the offending
// value. A bad number used to be swallowed, so the setting silently kept its
// default and the run behaved differently from what the config said.
func parseConfigInt(source, key, value string) (int, error) {
	v, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("invalid %s for %s: %q is not a number", key, source, value)
	}
	return v, nil
}

// parseConfigFloat parses a floating point setting.
func parseConfigFloat(source, key, value string) (float64, error) {
	v, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s for %s: %q is not a number", key, source, value)
	}
	return v, nil
}

// parseConfigBool parses a boolean setting. Only the documented spellings are
// accepted: anything else is an error rather than an implicit false, which is
// how "streaming=off" used to leave streaming on.
func parseConfigBool(source, key, value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("invalid %s for %s: %q is not a boolean (use true/false)", key, source, value)
	}
}

// loadConfigFile loads configuration from a config file.
// Supports simple KEY=VALUE format (one per line, # for comments).
func loadConfigFile(path string, cfg *Config) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	lines := strings.Split(string(content), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			return fmt.Errorf("invalid config line (expected KEY=VALUE format): %s", line)
		}

		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])

		// Remove quotes if present
		value = strings.Trim(value, "\"'")

		switch key {
		case "model":
			// An empty `model=` is not a choice: keep the default and leave
			// ModelExplicit false so startup model detection still applies.
			if value != "" {
				cfg.Model = value
				cfg.ModelExplicit = true
			}
		case "temperature":
			v, err := parseConfigFloat("config file", "temperature", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			tempVal := v
			cfg.Temperature = &tempVal
		case "max_tokens":
			v, err := parseConfigInt("config file", "max_tokens", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.MaxTokens = v
		case "max_iterations":
			v, err := parseConfigInt("config file", "max_iterations", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.MaxIterations = v
		case "context_size":
			v, err := parseConfigInt("config file", "context_size", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.ContextSize = v
		case "streaming":
			v, err := parseConfigBool("config file", "streaming", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.Streaming = v
		case "typewriter":
			v, err := parseConfigBool("config file", "typewriter", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.Typewriter = v
		case "api_endpoint":
			cfg.APIEndpoint = value
		case "api_key":
			cfg.APIKey = value
		case "initial_token_timeout":
			v, err := parseConfigInt("config file", "initial_token_timeout", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.InitialTokenTimeout = v
		case "connection_timeout":
			v, err := parseConfigInt("config file", "connection_timeout", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.ConnectionTimeout = v
		case "read_timeout":
			v, err := parseConfigInt("config file", "read_timeout", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.ReadTimeout = v
		case "verbose":
			v, err := parseConfigBool("config file", "verbose", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.Verbose = v
		case "quiet":
			v, err := parseConfigBool("config file", "quiet", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.Quiet = v
		case "debug":
			v, err := parseConfigBool("config file", "debug", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.Debug = v
		case "skills":
			v, err := parseConfigBool("config file", "skills", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.Skills = v
		case "skills_dirs", "skills-dirs":
			cfg.SkillsDirs = splitList(value)
		case "trust_dirs", "trust-dirs":
			cfg.TrustDirs = splitList(value)
		case "debug_log":
			cfg.DebugLog = value
		case "read_only", "read-only":
			v, err := parseConfigBool("config file", "read_only", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.ReadOnly = v
		case "theme":
			cfg.Theme = value
		case "goal":
			cfg.Goal = value
		case "tools":
			// Parse comma-separated tool names
			cfg.Tools = strings.Split(value, ",")
			for j, t := range cfg.Tools {
				cfg.Tools[j] = strings.TrimSpace(t)
			}
		case "web":
			v, err := parseConfigBool("config file", "web", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.Web = v
		case "web_addr":
			cfg.WebAddr = value
		case "web_port":
			v, err := parseConfigInt("config file", "web_port", value)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cfg.WebPort = v
		default:
			fmt.Fprintf(os.Stderr, "Warning: unknown config key '%s' in config file\n", key)
		}
	}

	return nil
}

// loadEnv loads configuration from environment variables.
func loadEnv(cfg *Config) error {
	if val := os.Getenv("CODING_AGENT_MODEL"); val != "" {
		cfg.Model = val
		cfg.ModelExplicit = true
	}
	if val := os.Getenv("CODING_AGENT_TEMPERATURE"); val != "" {
		v, err := parseConfigFloat("environment", "CODING_AGENT_TEMPERATURE", val)
		if err != nil {
			return err
		}
		cfg.Temperature = &v
	}
	if val := os.Getenv("CODING_AGENT_MAX_TOKENS"); val != "" {
		v, err := parseConfigInt("environment", "CODING_AGENT_MAX_TOKENS", val)
		if err != nil {
			return err
		}
		cfg.MaxTokens = v
	}
	if val := os.Getenv("CODING_AGENT_MAX_ITERATIONS"); val != "" {
		v, err := parseConfigInt("environment", "CODING_AGENT_MAX_ITERATIONS", val)
		if err != nil {
			return err
		}
		cfg.MaxIterations = v
	}
	if val := os.Getenv("CODING_AGENT_CONTEXT_SIZE"); val != "" {
		v, err := parseConfigInt("environment", "CODING_AGENT_CONTEXT_SIZE", val)
		if err != nil {
			return err
		}
		cfg.ContextSize = v
	}
	if val := os.Getenv("CODING_AGENT_API_ENDPOINT"); val != "" {
		cfg.APIEndpoint = val
	}
	if val := os.Getenv("CODING_AGENT_API_KEY"); val != "" {
		cfg.APIKey = val
	}
	if val := os.Getenv("CODING_AGENT_INITIAL_TOKEN_TIMEOUT"); val != "" {
		v, err := parseConfigInt("environment", "CODING_AGENT_INITIAL_TOKEN_TIMEOUT", val)
		if err != nil {
			return err
		}
		cfg.InitialTokenTimeout = v
	}
	if val := os.Getenv("CODING_AGENT_CONNECTION_TIMEOUT"); val != "" {
		v, err := parseConfigInt("environment", "CODING_AGENT_CONNECTION_TIMEOUT", val)
		if err != nil {
			return err
		}
		cfg.ConnectionTimeout = v
	}
	if val := os.Getenv("CODING_AGENT_READ_TIMEOUT"); val != "" {
		v, err := parseConfigInt("environment", "CODING_AGENT_READ_TIMEOUT", val)
		if err != nil {
			return err
		}
		cfg.ReadTimeout = v
	}
	// Streaming can be disabled via env var
	if val := os.Getenv("CODING_AGENT_STREAMING"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_STREAMING", val)
		if err != nil {
			return err
		}
		cfg.Streaming = v
	}
	// The token animation can be disabled via env var
	if val := os.Getenv("CODING_AGENT_TYPEWRITER"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_TYPEWRITER", val)
		if err != nil {
			return err
		}
		cfg.Typewriter = v
	}
	// Debug settings
	if val := os.Getenv("CODING_AGENT_DEBUG"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_DEBUG", val)
		if err != nil {
			return err
		}
		cfg.Debug = v
	}
	if val := os.Getenv("CODING_AGENT_DEBUG_LOG"); val != "" {
		cfg.DebugLog = val
	}
	if val := os.Getenv("CODING_AGENT_DEBUG_VERBOSE"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_DEBUG_VERBOSE", val)
		if err != nil {
			return err
		}
		cfg.DebugVerbose = v
	}
	if val := os.Getenv("CODING_AGENT_DEBUG_VERBOSE_VERBOSE"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_DEBUG_VERBOSE_VERBOSE", val)
		if err != nil {
			return err
		}
		cfg.DebugVerboseVerbose = v
	}
	// Read-only mode can be enabled via environment variable
	if val := os.Getenv("CODING_AGENT_READ_ONLY"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_READ_ONLY", val)
		if err != nil {
			return err
		}
		cfg.ReadOnly = v
	}
	// Experimental mode can be enabled via environment variable
	if val := os.Getenv("CODING_AGENT_EXPERIMENTAL"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_EXPERIMENTAL", val)
		if err != nil {
			return err
		}
		cfg.Experimental = v
	}
	// Persona can be set via environment variable
	if val := os.Getenv("CODING_AGENT_PERSONA"); val != "" {
		cfg.Persona = val
	}
	// Theme can be set via environment variable
	if val := os.Getenv("CODING_AGENT_THEME"); val != "" {
		cfg.Theme = val
	}
	// Summary-only mode can be enabled via environment variable
	if val := os.Getenv("CODING_AGENT_SUMMARY_ONLY"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_SUMMARY_ONLY", val)
		if err != nil {
			return err
		}
		cfg.SummaryOnly = v
	}
	// Goal can be set via environment variable
	if val := os.Getenv("CODING_AGENT_GOAL"); val != "" {
		cfg.Goal = val
	}
	// Tools can be set via environment variable
	if val := os.Getenv("CODING_AGENT_TOOLS"); val != "" {
		cfg.Tools = strings.Split(val, ",")
		for j, t := range cfg.Tools {
			cfg.Tools[j] = strings.TrimSpace(t)
		}
	}
	// Web UI settings via environment variables
	if val := os.Getenv("CODING_AGENT_WEB"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_WEB", val)
		if err != nil {
			return err
		}
		cfg.Web = v
	}
	if val := os.Getenv("CODING_AGENT_WEB_ADDR"); val != "" {
		cfg.WebAddr = val
	}
	if val := os.Getenv("CODING_AGENT_WEB_PORT"); val != "" {
		v, err := parseConfigInt("environment", "CODING_AGENT_WEB_PORT", val)
		if err != nil {
			return err
		}
		cfg.WebPort = v
	}
	if val := os.Getenv("CODING_AGENT_WEB_SESSION_IDLE_TIMEOUT"); val != "" {
		v, err := parseConfigInt("environment", "CODING_AGENT_WEB_SESSION_IDLE_TIMEOUT", val)
		if err != nil {
			return err
		}
		cfg.WebSessionIdleTimeout = v
	}
	// Skills settings via environment variables
	if val := os.Getenv("CODING_AGENT_SKILLS"); val != "" {
		v, err := parseConfigBool("environment", "CODING_AGENT_SKILLS", val)
		if err != nil {
			return err
		}
		cfg.Skills = v
	}
	if val := os.Getenv("CODING_AGENT_SKILLS_DIRS"); val != "" {
		cfg.SkillsDirs = splitList(val)
	}
	if val := os.Getenv("CODING_AGENT_TRUST_DIRS"); val != "" {
		cfg.TrustDirs = splitList(val)
	}

	// Fallback: use GITHUB_TOKEN if API key is not set and endpoint is a GitHub
	// Copilot or GitHub Models URL (both accept GitHub tokens).
	if cfg.APIKey == "" {
		if val := os.Getenv("GITHUB_TOKEN"); val != "" {
			if IsGitHubCopilotEndpoint(cfg.APIEndpoint) || IsGitHubModelsEndpoint(cfg.APIEndpoint) {
				cfg.APIKey = val
			}
		}
	}
	return nil
}

// Validate validates the configuration.
func (c *Config) Validate() error {
	if c.ContextSize <= 0 {
		return fmt.Errorf("context size must be positive")
	}
	if c.MaxIterations <= 0 {
		return fmt.Errorf("max iterations must be positive")
	}
	if c.InitialTokenTimeout < 10 {
		return fmt.Errorf("initial token timeout must be at least 10 seconds")
	}
	// ConnectionTimeout and ReadTimeout have non-zero defaults (24h).
	// The !=0 check allows explicit 0 (no timeout) to skip validation,
	// while ensuring non-zero values meet minimum thresholds.
	if c.ConnectionTimeout != 0 && c.ConnectionTimeout < 5 {
		return fmt.Errorf("connection timeout must be at least 5 seconds")
	}
	if c.ReadTimeout != 0 && c.ReadTimeout < 10 {
		return fmt.Errorf("read timeout must be at least 10 seconds")
	}
	if c.WebPort < 1 || c.WebPort > 65535 {
		return fmt.Errorf("web port must be between 1 and 65535")
	}
	if c.WebSessionIdleTimeout < 0 {
		return fmt.Errorf("web session idle timeout must be >= 0 seconds")
	}
	return nil
}

// splitList splits a comma-separated config value into a trimmed, non-empty
// slice. It is used for repeatable list settings (skills dirs, trust dirs).
func splitList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
