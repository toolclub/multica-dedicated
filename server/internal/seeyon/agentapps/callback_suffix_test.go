package agentapps

import (
	"context"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestPublicCallbackUsesExactNativeSuffix(t *testing.T) {
	service, host, _ := setupService()
	service.CallbackBaseURL = "http://127.0.0.1:18278"
	op, err := service.Start(context.Background(), host.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	state := service.operations[op.ID]
	authorization, _ := url.Parse(state.op.AuthorizationURL)
	query := authorization.Query()
	query.Set("redirect_uri", service.CallbackBaseURL+"/callback/native-id")
	authorization.RawQuery = query.Encode()
	state.op.AuthorizationURL = authorization.String()
	for _, check := range []struct {
		path   string
		status int
	}{{"/callback/wrong-id", 400}, {"/callback/%6eative-id", 400}, {"/callback/native-id", 200}} {
		request := httptest.NewRequest("GET", check.path+"?state=test&code=synthetic", nil)
		response := httptest.NewRecorder()
		service.PublicCallback(response, request)
		if response.Code != check.status {
			t.Fatalf("%s returned %d, want %d", check.path, response.Code, check.status)
		}
	}
}
