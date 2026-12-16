package agentapps

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func TestFigmaRegistrationUsesOwnConfidentialIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body["client_name"] != "Multica Seeyon Agent Runtime Validation" || body["token_endpoint_auth_method"] != "client_secret_post" {
			t.Errorf("unexpected registration identity or auth method: %v", body)
		}
		if _, exists := body["client_id"]; exists {
			t.Error("must not borrow another client's id")
		}
		_, _ = w.Write([]byte(`{"client_id":"our-client","client_secret":"private","token_endpoint_auth_method":"client_secret_post"}`))
	}))
	defer server.Close()
	metadata := remotemcp.OAuthMetadata{RegistrationEndpoint: server.URL, TokenAuthMethods: []string{"client_secret_basic", "client_secret_post"}}
	registration, err := registerFigma(context.Background(), metadata, "http://127.0.0.1:18930/oauth/callback", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if registration.ClientID != "our-client" || registration.TokenEndpointAuthMethod != "client_secret_post" {
		t.Fatal("wrong registration")
	}
}

func TestFigmaAdmissionErrorDoesNotExposeResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"access_denied","client_secret":"private-token","error_description":"private-token"}`))
	}))
	defer server.Close()
	_, err := registerFigma(context.Background(), remotemcp.OAuthMetadata{RegistrationEndpoint: server.URL, TokenAuthMethods: []string{"client_secret_basic"}}, "http://127.0.0.1:18930/oauth/callback", server.Client())
	var admission *AdmissionError
	if !errors.As(err, &admission) || admission.Status != 403 || admission.Code != "access_denied" {
		t.Fatalf("wrong error: %v", err)
	}
	if strings.Contains(err.Error(), "private-token") {
		t.Fatal("response secret leaked")
	}
}

func TestFigmaRegistrationRejectsWrongMetadataAndCallback(t *testing.T) {
	if _, err := RegisterFigma(context.Background(), remotemcp.OAuthMetadata{ResourceEndpoint: appcatalog.Figma().Endpoint, RegistrationEndpoint: "https://evil.example/register"}, "http://127.0.0.1:1/oauth/callback"); err == nil {
		t.Fatal("accepted untrusted metadata")
	}
	for _, callback := range []string{"https://example.com/oauth/callback", "http://127.0.0.1:1/oauth/callback?secret=x", "http://user@127.0.0.1:1/oauth/callback", "http://127.0.0.1/oauth/callback", "http://127.0.0.1:65536/oauth/callback"} {
		if _, err := registerFigma(context.Background(), remotemcp.OAuthMetadata{}, callback, http.DefaultClient); err == nil {
			t.Errorf("accepted callback %s", callback)
		}
	}
}

func TestFigmaAdmissionCodeDoesNotEchoUnknownResponseField(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"secretThatLooksLikeAnErrorCode"}`))
	}))
	defer server.Close()
	_, err := registerFigma(context.Background(), remotemcp.OAuthMetadata{RegistrationEndpoint: server.URL, TokenAuthMethods: []string{"client_secret_post"}}, "http://127.0.0.1:18930/oauth/callback", server.Client())
	var admission *AdmissionError
	if !errors.As(err, &admission) || admission.Code != "registration_denied" {
		t.Fatalf("unexpected error: %v", err)
	}
}
