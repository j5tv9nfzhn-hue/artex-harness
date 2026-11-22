package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestSaveProfileProviderNameCompatibility(t *testing.T) {
	for _, tt := range []struct {
		name, payload, existing, want string
		wantErr                       bool
	}{
		{"legacy update", `{"name":"model label"}`, "saved provider", "saved provider", false},
		{"legacy create", `{"name":"model label"}`, "", "", false},
		{"null preserves", `{"provider_name":null}`, "saved provider", "saved provider", false},
		{"clear", `{"provider_name":""}`, "saved provider", "", false},
		{"whitespace clears", `{"provider_name":" \t\n "}`, "saved provider", "", false},
		{"trim", `{"provider_name":"  供应商 A  "}`, "saved provider", "供应商 A", false},
		{"120 Unicode characters", `{"provider_name":"  ` + strings.Repeat("供", 120) + `  "}`, "", strings.Repeat("供", 120), false},
		{"121 Unicode characters", `{"provider_name":"` + strings.Repeat("供", 121) + `"}`, "", "", true},
		{"121 ASCII characters", `{"provider_name":"` + strings.Repeat("a", 121) + `"}`, "", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var body saveProfileRequest
			if err := json.Unmarshal([]byte(tt.payload), &body); err != nil {
				t.Fatal(err)
			}
			got, err := resolveProfileProviderName(body.ProviderName, tt.existing)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("provider name = %q, err=%v; want %q, error=%v", got, err, tt.want, tt.wantErr)
			}
			if body.LLMProfile.ProviderName != "" {
				t.Fatal("embedded provider_name bypassed optional request field")
			}
		})
	}
}

func TestSaveProfileRequestAcceptsDTOStringID(t *testing.T) {
	for _, payload := range []string{`{"id":"42","name":"model"}`, `{"id":42,"name":"model"}`} {
		var body saveProfileRequest
		if err := json.Unmarshal([]byte(payload), &body); err != nil {
			t.Fatalf("%s: %v", payload, err)
		}
		if int64(body.ID) != 42 || body.LLMProfile.ID != 0 {
			t.Fatalf("%s: request id=%d embedded id=%d", payload, body.ID, body.LLMProfile.ID)
		}
	}
}

func TestProfileProviderNameDoesNotReplaceModelName(t *testing.T) {
	var body saveProfileRequest
	if err := json.Unmarshal([]byte(`{"name":"Model display name","provider_name":"Vendor","api_key":"test-secret","streaming":false}`), &body); err != nil {
		t.Fatal(err)
	}
	if body.Name != "Model display name" || body.ProviderName == nil || *body.ProviderName != "Vendor" || body.APIKey != "test-secret" || body.Streaming == nil || *body.Streaming {
		t.Fatal("profile request did not preserve independent model/provider fields or key/streaming compatibility")
	}

	for _, providerName := range []string{"Vendor", ""} {
		encoded, err := json.Marshal(llmProfileDTO(&db.LLMProfile{
			ID: 42, Name: body.Name, ProviderName: providerName, APIKey: body.APIKey,
		}))
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(encoded, &got); err != nil {
			t.Fatal(err)
		}
		if got["provider_name"] != providerName || got["name"] != body.Name || got["id"] != "42" {
			t.Fatalf("DTO fields: %s", encoded)
		}
		if _, ok := got["api_key"]; ok || strings.Contains(string(encoded), body.APIKey) {
			t.Fatal("DTO exposed the API key")
		}
	}
}
