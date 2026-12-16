package redact

import (
	"strings"
	"testing"
)

func TestSignedURLQueriesAreRedactedBeforeCredentialPatterns(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, query string }{
		{"aws-v4", "X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=synthetic-identity%2Fscope&X-Amz-Security-Token=synthetic-session&X-Amz-Signature=synthetic-signature&response-content-disposition=private-filename"},
		{"aws-credential-only", "X-Amz-Credential=synthetic-identity%2Fscope&Expires=synthetic-expiry"},
		{"aws-session-only", "X-Amz-Security-Token=synthetic-session&other=synthetic-value"},
		{"google-v4", "X-Goog-Credential=synthetic-service-account&X-Goog-Signature=synthetic-signature"},
		{"google-v2", "GoogleAccessId=synthetic-service-account&Expires=synthetic-expiry&Signature=synthetic-signature"},
		{"s3-v2", "AWSAccessKeyId=synthetic-identity&Signature=synthetic-signature"},
		{"cloudfront", "Policy=synthetic-policy&Signature=synthetic-signature&Key-Pair-Id=synthetic-identity"},
		{"azure-sas", "sv=synthetic-version&se=synthetic-expiry&sig=synthetic-signature"},
		{"mixed-case", "x-aMz-sIgNaTuRe=synthetic-signature&public=synthetic-public"},
		{"encoded-key", "%58-Amz-Signature=synthetic-signature"},
		{"html-escaped", "name=private-filename&amp;X-Amz-Signature=synthetic-signature"},
		{"nested-encoded-url", "url=https%3A%2F%2Fother.example.invalid%2Fasset%3FSignature%3Dsynthetic-signature"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := "curl --fail 'https://assets.example.invalid/design/export.png?" + tc.query + "' -o preview.png"
			got := Text(input)
			if strings.Contains(got, "synthetic-") || strings.Contains(got, "private-filename") {
				t.Fatalf("signed capability leaked: %s", got)
			}
			if !strings.Contains(got, "https://assets.example.invalid/design/export.png?"+signedURLPlaceholder) || !strings.HasSuffix(got, "' -o preview.png") {
				t.Fatalf("diagnostic host/path or command syntax lost: %s", got)
			}
		})
	}
}

func TestSignedURLRedactionPreservesOrdinaryLinksAndIsIdempotent(t *testing.T) {
	t.Parallel()
	ordinary := "https://www.figma.com/design/public-file/Example?node-id=1-2&mode=design and https://docs.example.invalid/?q=signature"
	if got := Text(ordinary); got != ordinary {
		t.Fatalf("ordinary URL changed: %s", got)
	}
	input := "[preview](https://assets.example.invalid/preview.png?Signature=synthetic-signature)."
	once := Text(input)
	if once != "[preview](https://assets.example.invalid/preview.png?"+signedURLPlaceholder+")." {
		t.Fatalf("markdown delimiter lost: %s", once)
	}
	if got := Text(once); got != once {
		t.Fatalf("redaction not idempotent: %s", got)
	}
}

func TestSignedURLNestedToolInputIsCopiedAndRedacted(t *testing.T) {
	t.Parallel()
	raw := `curl "https://assets.example.invalid/export.png?X-Amz-Signature=synthetic-signature&X-Amz-Credential=synthetic-identity"`
	original := map[string]any{"arguments": map[string]any{"command": raw, "argv": []string{raw}}, "nested_json": `{"download":"https:\/\/assets.example.invalid\/export.png?X-Goog-Signature=synthetic-signature"}`}
	out := InputMap(original)
	for _, value := range []string{out["arguments"].(map[string]any)["command"].(string), out["arguments"].(map[string]any)["argv"].([]string)[0], out["nested_json"].(string)} {
		if strings.Contains(value, "synthetic-") {
			t.Fatalf("nested tool input leaked: %s", value)
		}
	}
	if original["arguments"].(map[string]any)["command"] != raw {
		t.Fatal("redactor modified execution input")
	}
}

func TestSignedURLStructuredParametersAreRedacted(t *testing.T) {
	t.Parallel()
	input := map[string]any{"host": "https://assets.example.invalid/export.png", "query": map[string]any{"X-Amz-Signature": "synthetic-signature", "X-Amz-Credential": "synthetic-identity", "X-Amz-Security-Token": "synthetic-session"}, "headers": map[string]string{"X-Goog-Signature": "synthetic-google-signature"}}
	out := InputMap(input)
	for _, value := range out["query"].(map[string]any) {
		if value != signedURLPlaceholder {
			t.Fatal("structured signing parameter leaked")
		}
	}
	if out["headers"].(map[string]string)["X-Goog-Signature"] != signedURLPlaceholder {
		t.Fatal("string-map signing parameter leaked")
	}
	if input["query"].(map[string]any)["X-Amz-Signature"] != "synthetic-signature" {
		t.Fatal("input mutated")
	}
}

func TestPercentEncodedSignedURLIsRedacted(t *testing.T) {
	t.Parallel()
	input := `https%3A%2F%2Fassets.example.invalid%2Fexport.png%3FX-Amz-Signature%3Dsynthetic-signature%26Expires%3Dsynthetic-expiry`
	got := Text(input)
	if strings.Contains(got, "synthetic-") || !strings.Contains(got, "assets.example.invalid%2Fexport.png%3F"+signedURLPlaceholder) {
		t.Fatalf("encoded signed URL leaked or lost path: %s", got)
	}
}
