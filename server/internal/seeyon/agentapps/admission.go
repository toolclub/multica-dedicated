package agentapps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

// AdmissionError contains no response body: OAuth errors can echo credentials.
type AdmissionError struct {
	Status int
	Code   string
}

func (e *AdmissionError) Error() string {
	return fmt.Sprintf("Figma client registration rejected: HTTP %d (%s)", e.Status, e.Code)
}

func DiscoverFigma(ctx context.Context) (remotemcp.OAuthMetadata, error) {
	return remotemcp.DiscoverOAuth(ctx, appcatalog.Figma().Endpoint, []string{"mcp.figma.com"})
}

// RegisterFigma registers our own identity. A supported CLI's client id is not
// transferable to Multica's connector backend.
func RegisterFigma(ctx context.Context, metadata remotemcp.OAuthMetadata, redirectURI string) (remotemcp.OAuthClientRegistration, error) {
	if metadata.ResourceEndpoint != appcatalog.Figma().Endpoint || metadata.RegistrationEndpoint != "https://api.figma.com/v1/oauth/mcp/register" {
		return remotemcp.OAuthClientRegistration{}, errors.New("unexpected Figma OAuth registration metadata")
	}
	endpoint, err := url.Parse(metadata.RegistrationEndpoint)
	if err != nil {
		return remotemcp.OAuthClientRegistration{}, err
	}
	return registerFigma(ctx, metadata, redirectURI, remotemcp.NewSecureHTTPClient(endpoint))
}

func registerFigma(ctx context.Context, metadata remotemcp.OAuthMetadata, redirectURI string, client *http.Client) (remotemcp.OAuthClientRegistration, error) {
	callback, err := url.Parse(redirectURI)
	if err != nil || callback.Scheme != "http" || callback.Hostname() != "127.0.0.1" || callback.Path != "/oauth/callback" || callback.User != nil || callback.RawQuery != "" || callback.Fragment != "" {
		return remotemcp.OAuthClientRegistration{}, errors.New("validation callback must be http://127.0.0.1:<port>/oauth/callback")
	}
	port, err := strconv.Atoi(callback.Port())
	if err != nil || port < 1 || port > 65535 {
		return remotemcp.OAuthClientRegistration{}, errors.New("validation callback requires a valid explicit port")
	}
	// Figma advertises confidential-client methods, not the shared helper's
	// public-client `none`. Pick one it explicitly supports.
	method := ""
	for _, supported := range metadata.TokenAuthMethods {
		if supported == "client_secret_post" {
			method = supported
			break
		}
		if supported == "client_secret_basic" {
			method = supported
		}
	}
	if method == "" {
		return remotemcp.OAuthClientRegistration{}, errors.New("Figma advertises no supported confidential-client authentication method")
	}
	body, err := json.Marshal(map[string]any{
		"client_name":                "Multica Seeyon Agent Runtime Validation",
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": method,
		"scope":                      "mcp:connect",
	})
	if err != nil {
		return remotemcp.OAuthClientRegistration{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, metadata.RegistrationEndpoint, bytes.NewReader(body))
	if err != nil {
		return remotemcp.OAuthClientRegistration{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return remotemcp.OAuthClientRegistration{}, errors.New("Figma registration request failed")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(raw) > 1<<20 {
		return remotemcp.OAuthClientRegistration{}, errors.New("invalid Figma registration response")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &failure)
		switch failure.Error {
		case "invalid_client", "unauthorized_client", "invalid_request", "access_denied", "invalid_redirect_uri", "invalid_client_metadata":
		default:
			failure.Error = "registration_denied"
		}
		return remotemcp.OAuthClientRegistration{}, &AdmissionError{Status: resp.StatusCode, Code: failure.Error}
	}
	var registered struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		Method       string `json:"token_endpoint_auth_method"`
	}
	if json.Unmarshal(raw, &registered) != nil || strings.TrimSpace(registered.ClientID) == "" || registered.ClientSecret == "" {
		return remotemcp.OAuthClientRegistration{}, errors.New("Figma did not issue confidential-client credentials")
	}
	if registered.Method == "" {
		registered.Method = method
	}
	if registered.Method != method {
		return remotemcp.OAuthClientRegistration{}, errors.New("Figma changed the requested client authentication method")
	}
	return remotemcp.OAuthClientRegistration{ClientID: registered.ClientID, ClientSecret: registered.ClientSecret, TokenEndpointAuthMethod: method}, nil
}
