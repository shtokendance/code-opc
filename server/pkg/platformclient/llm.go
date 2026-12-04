package platformclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// LLMModelItem mirrors platform-opc's GET /integration/v1/llm/models item.
type LLMModelItem struct {
	ID                string `json:"id"`
	ModelName         string `json:"model_name"`
	Name              string `json:"name"`
	BaseURL           string `json:"base_url"`
	APIKey            string `json:"api_key"`
	ContextWindow     int    `json:"context_window,omitempty"`
	MaxTokens         int    `json:"max_tokens,omitempty"`
	SupportsVision    bool   `json:"supports_vision,omitempty"`
	SupportsReasoning bool   `json:"supports_reasoning,omitempty"`
	IsDefault         bool   `json:"is_default,omitempty"`
}

// ListLLMModelsResponse is returned by GET /integration/v1/llm/models.
type ListLLMModelsResponse struct {
	Configured       bool           `json:"configured"`
	ProviderName     string         `json:"provider_name"`
	DefaultPublicURL string         `json:"default_public_url"`
	Models           []LLMModelItem `json:"models"`
}

// ListLLMModels queries platform-opc's /integration/v1/llm/models using the
// user's bearer token (falling back to c.serviceToken if userBearerToken is empty).
func (c *Client) ListLLMModels(ctx context.Context, userBearerToken string) (*ListLLMModelsResponse, error) {
	if c == nil || c.baseURL == "" {
		return nil, fmt.Errorf("platform client base URL is empty")
	}
	token := strings.TrimSpace(userBearerToken)
	if token == "" {
		token = c.serviceToken
	}
	if token == "" {
		return nil, fmt.Errorf("bearer token is required to fetch LLM models")
	}

	endpoint := fmt.Sprintf("%s/integration/v1/llm/models", c.baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build llm models request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-from", "codeopc")
	req.Header.Set("X-OPC-App", "codeopc")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request llm models: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read llm models response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &APIError{
			Status:  resp.StatusCode,
			Message: string(body),
		}
	}

	var out ListLLMModelsResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode llm models response: %w", err)
	}
	return &out, nil
}
