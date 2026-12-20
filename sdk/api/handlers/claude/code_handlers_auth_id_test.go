package claude

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func TestClaudeMessagesAuthID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = "claude-auth-id-test"
	manager := coreauth.NewManager(nil, nil, nil)
	payload := func(auth *coreauth.Auth, opts coreexecutor.Options) []byte {
		if opts.Headers.Get("X-Auth-ID") != "" {
			t.Error("X-Auth-ID leaked to executor headers")
		}
		return fmt.Appendf(nil, `{"type":"message","id":%q}`, auth.ID)
	}
	manager.RegisterExecutor(&issue7521ClaudeExecutor{
		executeFn: func(_ context.Context, auth *coreauth.Auth, _ coreexecutor.Request, opts coreexecutor.Options) (coreexecutor.Response, error) {
			return coreexecutor.Response{Payload: payload(auth, opts)}, nil
		},
		streamFn: func(_ context.Context, auth *coreauth.Auth, _ coreexecutor.Request, opts coreexecutor.Options) (*coreexecutor.StreamResult, error) {
			chunks := make(chan coreexecutor.StreamChunk, 1)
			chunks <- coreexecutor.StreamChunk{Payload: fmt.Appendf(nil, "data: %s\n\n", payload(auth, opts))}
			close(chunks)
			return &coreexecutor.StreamResult{Chunks: chunks}, nil
		},
	})
	reg := registry.GetGlobalRegistry()
	for id, priority := range map[string]string{"preferred.json": "10", "pinned.json": "1"} {
		auth := &coreauth.Auth{ID: id, Provider: "claude", Status: coreauth.StatusActive, Attributes: map[string]string{"priority": priority}}
		if _, err := manager.Register(t.Context(), auth); err != nil {
			t.Fatal(err)
		}
		reg.RegisterClient(id, "claude", []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() { reg.UnregisterClient(id) })
	}
	handler := NewClaudeCodeAPIHandler(handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager))
	router := gin.New()
	router.POST("/v1/messages", handler.ClaudeMessages)

	for _, stream := range []bool{false, true} {
		for _, tc := range []struct{ name, header, want string }{
			{"pinned", " pinned.json ", "pinned.json"},
			{"missing", "missing.json", ""},
			{"default", "", "preferred.json"},
		} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}],"stream":%t}`, model, stream)
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				if tc.header != "" {
					req.Header.Set("X-Auth-ID", tc.header)
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if tc.want == "" {
					if rec.Code < 400 {
						t.Fatalf("unknown auth should fail without fallback: %d %s", rec.Code, rec.Body)
					}
					return
				}
				if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) {
					t.Fatalf("want auth %q, got %d %s", tc.want, rec.Code, rec.Body)
				}
			})
		}
	}
}
