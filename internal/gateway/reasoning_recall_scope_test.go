package gateway

import (
	"net/http/httptest"
	"testing"

	"github.com/yetone/magpie/internal/access"
)

func TestRecallScopeUsesAuthenticatedGatewayKey(t *testing.T) {
	scope := func(keyID string) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/chat/completions", nil)
		// identifyCaller replaces the authorization header after authentication.
		r.Header.Set("Authorization", "Bearer "+Token)
		r = r.WithContext(access.WithIdentity(r.Context(), access.Identity{KeyID: keyID}))
		return recallScopeOf(withRecallScope(r).Context())
	}
	first := scope("first")
	if first == "" || first != scope("first") {
		t.Fatal("recall scope must be stable for the same key")
	}
	if first == scope("second") || first == scope("") {
		t.Fatal("distinct gateway keys and local callers must have separate recall scopes")
	}
}
