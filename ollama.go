package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const DefaultOllamaURL = "http://127.0.0.1:11434"
const DefaultOllamaModel = "llama3.2"

type OllamaClient struct {
	BaseURL string
	Model   string
	HTTP    *http.Client
}

func NewOllamaClient(baseURL, model string) *OllamaClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = os.Getenv("OLLAMA_HOST")
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultOllamaURL
	}
	if strings.TrimSpace(model) == "" {
		model = os.Getenv("OLLAMA_MODEL")
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultOllamaModel
	}
	return &OllamaClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Model:   model,
		HTTP:    &http.Client{Timeout: 180 * time.Second},
	}
}

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaChatRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Format   string          `json:"format,omitempty"`
	Stream   bool            `json:"stream"`
}

type ollamaChatResponse struct {
	Message ollamaMessage `json:"message"`
	Error   string        `json:"error,omitempty"`
}

// ChatJSON calls Ollama /api/chat with format:"json" and parses the JSON response.
func (c *OllamaClient) ChatJSON(systemPrompt string, userData any) (map[string]any, error) {
	userBytes, err := json.Marshal(userData)
	if err != nil {
		return nil, err
	}
	reqBody := ollamaChatRequest{
		Model:  c.Model,
		Format: "json",
		Stream: false,
		Messages: []ollamaMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: string(userBytes)},
		},
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	resp, err := c.HTTP.Post(c.BaseURL+"/api/chat", "application/json", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("ollama request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, string(raw))
	}

	var parsed ollamaChatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("invalid ollama envelope: %w", err)
	}
	if parsed.Error != "" {
		return nil, errors.New(parsed.Error)
	}

	var out map[string]any
	if err := json.Unmarshal([]byte(parsed.Message.Content), &out); err != nil {
		return nil, fmt.Errorf("ollama did not return valid JSON content: %w", err)
	}
	return out, nil
}

// PlanStoryboardLocal generates a storyboard using a local Ollama model (zero API cost).
func (c *OllamaClient) PlanStoryboardLocal(options map[string]any) (map[string]any, error) {
	instructions := `You are a YouTube storyboard planner. Return strictly valid JSON with keys:
- title (string, <=100 chars, no < or >)
- description (string, <=5000 bytes, no < or >)
- bible (string, character and visual style guide)
- scenes (array of exact requested count, each with title, prompt, narration)`
	return c.ChatJSON(instructions, options)
}

// Ping checks whether Ollama is reachable on localhost.
func (c *OllamaClient) Ping() bool {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(c.BaseURL + "/api/tags")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}
