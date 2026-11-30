// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/modelclient"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/router"
)

// Environment variables for the intent pipeline's models (ADR-0006).
const (
	envEmbedder      = "ZENTRI_EMBEDDER"
	envEmbedBaseURL  = "ZENTRI_EMBED_BASE_URL"
	envEmbedModel    = "ZENTRI_EMBED_MODEL"
	envEmbedKeyFile  = "ZENTRI_EMBED_API_KEY_FILE" //nolint:gosec // A variable name, not a credential.
	envLLMBaseURL    = "ZENTRI_LLM_BASE_URL"
	envLLMModel      = "ZENTRI_LLM_MODEL"
	envLLMKeyFile    = "ZENTRI_LLM_API_KEY_FILE" //nolint:gosec // A variable name, not a credential.
	envLLMFormat     = "ZENTRI_LLM_RESPONSE_FORMAT"
	envLLMSteps      = "ZENTRI_LLM_STEPS"
	envLLMReasoning  = "ZENTRI_LLM_REASONING_EFFORT"
	envDataKeyFile   = "ZENTRI_DATA_KEY_FILE"
	envModelTimeout  = "ZENTRI_MODEL_TIMEOUT"
	modelEnvHelpText = `  ZENTRI_EMBEDDER                    hash (default, offline), ollama, or openai
  ZENTRI_EMBED_BASE_URL              Embedder URL: Ollama's root, or an OpenAI-compatible URL ending in /v1
  ZENTRI_EMBED_MODEL                 Embedding model (ollama default nomic-embed-text; required for openai)
  ZENTRI_EMBED_API_KEY_FILE          File holding the embedder's API key (openai, optional)
  ZENTRI_LLM_BASE_URL                OpenAI-compatible URL ending in /v1. Turns on the LLM steps.
  ZENTRI_LLM_MODEL                   Chat model for the LLM steps (required with ZENTRI_LLM_BASE_URL)
  ZENTRI_LLM_API_KEY_FILE            File holding the LLM's API key (optional)
  ZENTRI_LLM_RESPONSE_FORMAT         json_schema (default) or json_object
  ZENTRI_LLM_STEPS                   Comma list of extract, judge, and phrase (default judge)
  ZENTRI_LLM_REASONING_EFFORT        Sent as reasoning_effort when set; "none" turns off a model's thinking
  ZENTRI_DATA_KEY_FILE               32-byte key that encrypts raw prompts. Without it, raw prompts are not kept.
  ZENTRI_MODEL_TIMEOUT               Per-call model timeout (default 5s)`
)

// stepPhrase is the LLM step that rewrites questions for plain readers
// (ADR-0009). It is off unless ZENTRI_LLM_STEPS names it.
const stepPhrase = "phrase"

// modelSet is the intent pipeline's models and the question phraser.
type modelSet struct {
	intents.Config
	// Phraser is nil unless the phrase step is on. Questions then use the
	// template alone.
	Phraser questions.Phraser
	// Tiebreaker is the LLM whenever one is configured. The model router
	// asks it only for a project that turned llm on (ADR-0011).
	Tiebreaker router.Tiebreaker
}

// modelsFromEnv builds the pipeline's models. withSealer loads the raw-prompt
// key, which only the commands that write intents need.
func modelsFromEnv(getenv func(string) string, withSealer bool) (modelSet, error) {
	return modelsFromEnvCached(getenv, withSealer, nil)
}

// modelsFromEnvCached is modelsFromEnv with a response cache on every model
// client. Only calibration passes one.
func modelsFromEnvCached(getenv func(string) string, withSealer bool, cache modelclient.Cache) (modelSet, error) {
	var cfg modelSet
	if v := getenv(envModelTimeout); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > time.Minute {
			return cfg, fmt.Errorf("%s must be a duration between 0 and 1m", envModelTimeout)
		}
		cfg.Timeout = d
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = intents.DefaultTimeout
	}

	emb, err := embedderFromEnv(getenv, timeout, cache)
	if err != nil {
		return cfg, err
	}
	cfg.Embedder = emb

	if base := getenv(envLLMBaseURL); base != "" {
		key, err := secretFrom(getenv(envLLMKeyFile))
		if err != nil {
			return cfg, err
		}
		steps, err := llmSteps(getenv(envLLMSteps))
		if err != nil {
			return cfg, err
		}
		llm, err := modelclient.NewLLM(modelclient.LLMConfig{
			BaseURL: base, Model: getenv(envLLMModel), APIKey: key,
			ResponseFormat: getenv(envLLMFormat), ReasoningEffort: getenv(envLLMReasoning),
			Timeout: timeout, Cache: cache,
		})
		if err != nil {
			return cfg, err
		}
		if steps.extract {
			cfg.LLM = intents.ModelLLM{LLM: llm}
		}
		if steps.judge {
			cfg.Judge = intents.ModelLLM{LLM: llm}
		}
		if steps.phrase {
			cfg.Phraser = llm
		}
		cfg.Tiebreaker = llm
	} else {
		for _, k := range []string{envLLMModel, envLLMSteps, envLLMReasoning} {
			if getenv(k) != "" {
				return cfg, fmt.Errorf("%s is set without %s", k, envLLMBaseURL)
			}
		}
	}

	if path := getenv(envDataKeyFile); path != "" && withSealer {
		s, err := intents.LoadSealer(path)
		if err != nil {
			return cfg, err
		}
		cfg.Sealer = s
	}
	return cfg, nil
}

// defaultExtract is whether the extractor runs when ZENTRI_LLM_STEPS is
// unset. The judge always does (ADR-0006).
const defaultExtract = false

// llmStepSet is which LLM steps run.
type llmStepSet struct{ extract, judge, phrase bool }

// llmSteps parses ZENTRI_LLM_STEPS.
func llmSteps(v string) (llmStepSet, error) {
	if strings.TrimSpace(v) == "" {
		return llmStepSet{extract: defaultExtract, judge: true}, nil
	}
	var s llmStepSet
	for _, step := range strings.Split(v, ",") {
		switch strings.TrimSpace(strings.ToLower(step)) {
		case intents.StepExtract:
			s.extract = true
		case intents.StepJudge:
			s.judge = true
		case stepPhrase:
			s.phrase = true
		default:
			return llmStepSet{}, fmt.Errorf("%s must list extract, judge, or phrase, not %q", envLLMSteps, step)
		}
	}
	return s, nil
}

func embedderFromEnv(getenv func(string) string, timeout time.Duration, cache modelclient.Cache) (intents.Embedder, error) {
	switch kind := strings.ToLower(getenv(envEmbedder)); kind {
	case "", "hash":
		if getenv(envEmbedBaseURL) != "" {
			return nil, fmt.Errorf("%s is set but %s is hash; set %s=ollama or openai", envEmbedBaseURL, envEmbedder, envEmbedder)
		}
		return intents.NewHash(), nil
	case "ollama":
		return modelclient.NewOllama(modelclient.OllamaConfig{
			BaseURL: getenv(envEmbedBaseURL), Model: getenv(envEmbedModel), Timeout: timeout, Cache: cache,
		})
	case "openai":
		key, err := secretFrom(getenv(envEmbedKeyFile))
		if err != nil {
			return nil, err
		}
		return modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{
			BaseURL: getenv(envEmbedBaseURL), Model: getenv(envEmbedModel), APIKey: key, Timeout: timeout, Cache: cache,
		})
	default:
		return nil, fmt.Errorf("%s must be hash, ollama, or openai, not %q", envEmbedder, kind)
	}
}

func secretFrom(path string) (modelclient.Secret, error) {
	if path == "" {
		return modelclient.Secret{}, nil
	}
	return modelclient.ReadSecretFile(path)
}

// errEmbedderConfig is a start-up check that no retry can fix.
var errEmbedderConfig = errors.New("embedder configuration")

// checkEmbedder embeds one probe text at start-up. A vector of the wrong
// size is a configuration error. An unreachable embedder only warns: the
// pipeline runs degraded, and the re-embed job fills in vectors later.
func checkEmbedder(ctx context.Context, emb intents.Embedder, timeout time.Duration, log *slog.Logger) error {
	if timeout <= 0 {
		timeout = intents.DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	vs, err := emb.Embed(ctx, []string{"zentri start-up dimension check"})
	switch {
	case errors.Is(err, modelclient.ErrDimensions):
		return fmt.Errorf("%w: %s: %w", errEmbedderConfig, emb.Model(), err)
	case err != nil:
		log.Warn("embedder unreachable at start-up; intents run degraded until it answers",
			"embedding_model", emb.Model(), "reason", probeReason(err))
		return nil
	case len(vs) != 1 || len(vs[0]) != intents.Dimensions:
		got := 0
		if len(vs) == 1 {
			got = len(vs[0])
		}
		return fmt.Errorf("%w: %s returned %d dimensions, want %d", errEmbedderConfig, emb.Model(), got, intents.Dimensions)
	}
	log.Info("embedder ready", "embedding_model", emb.Model(), "dimensions", intents.Dimensions)
	if strings.HasPrefix(emb.Model(), "hash-") {
		log.Warn("the offline hash embedder catches near-identical wording only, not paraphrases; set " +
			envEmbedder + " for semantic matching (docs/adr/0006-intent-pipeline.md)")
	}
	return nil
}

// probeReason names a probe failure without echoing the server's body.
func probeReason(err error) string {
	var se *modelclient.StatusError
	switch {
	case errors.As(err, &se):
		return fmt.Sprintf("http_%d", se.Code)
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, modelclient.ErrRedirect):
		return "redirect"
	default:
		return "unreachable"
	}
}
