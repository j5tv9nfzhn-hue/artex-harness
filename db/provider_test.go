package db

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// A provider is a connection container: deleting its last model must leave the
// provider (and its endpoint/key) in place, and only an explicit delete of the
// empty container removes it.
func TestProviderSurvivesLastModelDelete(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	name := fmt.Sprintf("t-provider-%d", time.Now().UnixNano())
	pid, err := d.SaveProvider(&LLMProvider{
		Name: name, Format: "openai", BaseURL: "https://" + name + ".invalid/v1",
	}, "provider-key-1234")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Exec(`DELETE FROM llm_profiles WHERE provider_id=$1`, pid)
		d.Exec(`DELETE FROM llm_providers WHERE id=$1`, pid)
	})

	mid, err := d.SaveProfile(&LLMProfile{
		ProviderID: pid, Name: "m1", Model: "m1", Format: "openai",
	})
	if err != nil {
		t.Fatal(err)
	}
	load, err := d.ProfileByID(mid)
	if err != nil || load == nil {
		t.Fatalf("ProfileByID: %v %v", load, err)
	}
	if load.ProviderID != pid || load.APIKey != "provider-key-1234" {
		t.Fatalf("model did not inherit provider connection: %+v", load)
	}
	if err := d.DeleteProvider(pid); !errors.Is(err, ErrLLMProviderNotEmpty) {
		t.Fatalf("delete non-empty provider error=%v, want %v", err, ErrLLMProviderNotEmpty)
	}

	if err := d.DeleteProfile(mid); err != nil {
		t.Fatal(err)
	}
	providers, err := d.ListProviders()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range providers {
		if p.ID == pid {
			found = true
			if p.Name != name || p.APIKeyHint != "…1234" {
				t.Fatalf("provider changed after model delete: %+v", p)
			}
		}
	}
	if !found {
		t.Fatal("provider disappeared with its last model")
	}
	if err := d.DeleteProvider(pid); err != nil {
		t.Fatalf("delete empty provider: %v", err)
	}
	if p, _ := d.ProviderByID(pid); p != nil {
		t.Fatal("deleted provider still loads")
	}
}

// Deleting the active model is allowed and promotes a survivor in the same
// transaction, so no dangling default can remain.
func TestDeleteActiveProfilePromotesSurvivor(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	provName := fmt.Sprintf("t-promote-%d", time.Now().UnixNano())
	pid, err := d.SaveProvider(&LLMProvider{Name: provName, Format: "openai"}, "sk-promote-1234")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Exec(`DELETE FROM llm_profiles WHERE provider_id=$1`, pid)
		d.Exec(`DELETE FROM llm_providers WHERE id=$1`, pid)
	})
	a, err := d.SaveProfile(&LLMProfile{ProviderID: pid, Name: "a", Model: "m-a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.SaveProfile(&LLMProfile{ProviderID: pid, Name: "b", Model: "m-b"})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetActiveProfile(b); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteProfile(b); err != nil {
		t.Fatalf("delete active model: %v", err)
	}
	act, err := d.ActiveProfile()
	if err != nil || act == nil {
		t.Fatalf("no active profile after deleting the active model: %+v %v", act, err)
	}
	if act.ID == b {
		t.Fatal("deleted model is still the active profile")
	}
	// The survivor is some other row; with only a and b present it must be a.
	if act.ID != a {
		t.Logf("promoted profile %d (earlier rows exist in the shared test DB)", act.ID)
	}
}

// Editing a provider's connection fields must reach every model atomically.
func TestProviderUpdatePropagatesToModels(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	name := fmt.Sprintf("t-provider-edit-%d", time.Now().UnixNano())
	pid, err := d.SaveProvider(&LLMProvider{Name: name, Format: "openai", BaseURL: "https://old.invalid/v1"}, "old-key-1111")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Exec(`DELETE FROM llm_profiles WHERE provider_id=$1`, pid)
		d.Exec(`DELETE FROM llm_providers WHERE id=$1`, pid)
	})
	for _, model := range []string{"m1", "m2"} {
		if _, err := d.SaveProfile(&LLMProfile{ProviderID: pid, Name: model, Model: model}); err != nil {
			t.Fatal(err)
		}
	}
	newName := name + "-renamed"
	if _, err := d.SaveProvider(&LLMProvider{
		ID: pid, Name: newName, Format: "anthropic", BaseURL: "https://new.invalid/v1",
	}, "new-key-2222"); err != nil {
		t.Fatal(err)
	}
	profiles, err := d.ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, p := range profiles {
		if p.ProviderID != pid {
			continue
		}
		seen++
		if p.ProviderName != newName || p.Format != "anthropic" || p.BaseURL != "https://new.invalid/v1" {
			t.Fatalf("model not updated with provider: %+v", p)
		}
		if p.APIKeyHint != "…2222" {
			t.Fatalf("model key hint = %q, want …2222", p.APIKeyHint)
		}
	}
	if seen != 2 {
		t.Fatalf("updated %d models, want 2", seen)
	}
}
