package db

import (
	"fmt"
	"testing"
	"time"
)

// Integration coverage; compile only on developer machines whose TestMain
// resets the configured database. Execute only against a disposable test DB.
func TestProfileProviderNameRoundTrip(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	providerName := fmt.Sprintf("t-provider-name-%d", time.Now().UnixNano())
	pid, err := d.SaveProvider(&LLMProvider{Name: providerName, Format: "openai", BaseURL: "https://provider.invalid/v1"}, "test-key-1234")
	if err != nil {
		t.Fatal(err)
	}
	id, err := d.SaveProfile(&LLMProfile{ProviderID: pid, Name: "model-display-independent", Model: "model-display-independent"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Exec(`DELETE FROM llm_profiles WHERE id=$1`, id)
		d.Exec(`DELETE FROM llm_providers WHERE id=$1`, pid)
	})

	check := func(wantProvider, wantKey string) {
		t.Helper()
		got, err := d.ProfileByID(id)
		if err != nil || got == nil {
			t.Fatalf("ProfileByID: %v, %v", got, err)
		}
		if got.ProviderName != wantProvider || got.Name != "model-display-independent" || got.APIKey != wantKey {
			t.Fatalf("round trip: provider=%q name=%q key matches=%v", got.ProviderName, got.Name, got.APIKey == wantKey)
		}
		profiles, err := d.ListProfiles()
		if err != nil {
			t.Fatal(err)
		}
		for _, listed := range profiles {
			if listed.ID == id {
				if listed.ProviderName != wantProvider || listed.APIKey != "" {
					t.Fatalf("list: provider=%q, key exposed=%v", listed.ProviderName, listed.APIKey != "")
				}
				return
			}
		}
		t.Fatal("profile absent from list")
	}
	check(providerName, "test-key-1234")

	// Renaming/rotating the provider updates the model's copied connection fields.
	renamed := providerName + "-renamed"
	if _, err := d.SaveProvider(&LLMProvider{ID: pid, Name: renamed, Format: "openai", BaseURL: "https://provider.invalid/v1"}, ""); err != nil {
		t.Fatal(err)
	}
	check(renamed, "test-key-1234")
	if _, err := d.SaveProvider(&LLMProvider{ID: pid, Name: renamed, Format: "openai", BaseURL: "https://provider.invalid/v1"}, "replacement-5678"); err != nil {
		t.Fatal(err)
	}
	check(renamed, "replacement-5678")
}

func TestProfileProviderNameScopesKeyInheritance(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	prefix := fmt.Sprintf("t-provider-key-%d", time.Now().UnixNano())
	baseURL := "https://" + prefix + ".invalid/v1"
	var ids []int64
	defer func() {
		for _, id := range ids {
			d.Exec(`DELETE FROM llm_profiles WHERE id=$1`, id)
		}
		d.Exec(`DELETE FROM llm_providers WHERE base_url LIKE $1`, "%"+prefix+"%")
	}()
	save := func(p *LLMProfile) *LLMProfile {
		t.Helper()
		p.Name = fmt.Sprintf("%s-%d", prefix, len(ids))
		p.Model = "test-model"
		id, err := d.SaveProfile(p)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		got, err := d.ProfileByID(id)
		if err != nil || got == nil {
			t.Fatalf("load inherited profile: %v", err)
		}
		return got
	}

	// An earlier unnamed or differently named provider must never win merely
	// because it uses the same endpoint. Empty-key matches must be skipped.
	save(&LLMProfile{Format: "openai", BaseURL: baseURL, APIKey: "legacy-0000"})
	save(&LLMProfile{ProviderName: "alpha", Format: "openai", BaseURL: baseURL})
	save(&LLMProfile{ProviderName: "alpha", Format: "openai", BaseURL: baseURL, APIKey: "alpha-1111"})
	save(&LLMProfile{ProviderName: "beta", Format: "openai", BaseURL: baseURL, APIKey: "beta-2222"})

	for _, tt := range []struct {
		name, provider, format, url, proxy, explicitKey, want string
	}{
		{"legacy", "", "openai", baseURL, "", "", "legacy-0000"},
		{"alpha", "alpha", "openai", baseURL, "", "", "alpha-1111"},
		{"beta", "beta", "openai", baseURL, "", "", "beta-2222"},
		{"different provider", "gamma", "openai", baseURL, "", "", ""},
		{"case sensitive name", "ALPHA", "openai", baseURL, "", "", ""},
		{"different format", "alpha", "anthropic", baseURL, "", "", ""},
		{"different URL", "alpha", "openai", baseURL + "/other", "", "", ""},
		{"different proxy", "alpha", "openai", baseURL, "http://proxy.invalid:8080", "", ""},
		{"explicit key", "alpha", "openai", baseURL, "", "explicit-3333", "explicit-3333"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := save(&LLMProfile{ProviderName: tt.provider, Format: tt.format,
				BaseURL: tt.url, Proxy: tt.proxy, APIKey: tt.explicitKey})
			if got.APIKey != tt.want {
				t.Fatal("API key inheritance did not respect provider/endpoint boundaries")
			}
			if len(tt.want) >= 4 && got.APIKeyHint != "…"+tt.want[len(tt.want)-4:] {
				t.Fatalf("inherited key hint = %q", got.APIKeyHint)
			}
		})
	}
}
