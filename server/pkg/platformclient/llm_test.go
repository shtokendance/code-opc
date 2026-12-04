package platformclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestListLLMModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/integration/v1/llm/models" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer user-jwt-123" {
			t.Fatalf("unexpected Authorization header: %q", got)
		}
		if got := r.Header.Get("x-from"); got != "codeopc" {
			t.Fatalf("unexpected x-from header: %q", got)
		}
		if got := r.Header.Get("X-OPC-App"); got != "codeopc" {
			t.Fatalf("unexpected X-OPC-App header: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ListLLMModelsResponse{
			Configured:       true,
			ProviderName:     "本来 AI",
			DefaultPublicURL: "https://opc-litellm.benlai.com",
			Models: []LLMModelItem{
				{
					ID:                "m1",
					ModelName:         "deepseek-v3",
					Name:              "DeepSeek V3",
					BaseURL:           "https://opc-litellm.benlai.com/v1",
					APIKey:            "sk-test-key",
					ContextWindow:     128000,
					MaxTokens:         8192,
					SupportsReasoning: true,
					IsDefault:         true,
				},
			},
		})
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "", 5*time.Second)
	res, err := client.ListLLMModels(context.Background(), "user-jwt-123")
	if err != nil {
		t.Fatalf("ListLLMModels returned error: %v", err)
	}
	if !res.Configured || res.ProviderName != "本来 AI" {
		t.Fatalf("unexpected metadata: %+v", res)
	}
	if len(res.Models) != 1 || res.Models[0].ModelName != "deepseek-v3" || res.Models[0].APIKey != "sk-test-key" {
		t.Fatalf("unexpected models: %+v", res.Models)
	}
}
