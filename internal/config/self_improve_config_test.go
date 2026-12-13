package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfig_MemorySkillsSelfImproveRoundTripAndValidation(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "config.toml")

	cfg := DefaultConfig()
	if !cfg.Memory.Enabled || !cfg.Memory.InjectInPrompt || cfg.Memory.MaxUserChars != 2500 || cfg.Memory.MaxWorkspaceChars != 4000 {
		t.Fatalf("unexpected default MemoryConfig: %+v", cfg.Memory)
	}
	if !cfg.Skills.Enabled || !cfg.Skills.CuratorEnabled || cfg.Skills.StaleAfterDays != 14 || cfg.Skills.ArchiveAfterDays != 30 {
		t.Fatalf("unexpected default SkillsConfig: %+v", cfg.Skills)
	}
	if cfg.SelfImprove.Mode != SelfImproveAuto || cfg.SelfImprove.MinToolCalls != 5 || cfg.SelfImprove.MaxReflectionSteps != 3 {
		t.Fatalf("unexpected default SelfImproveConfig: %+v", cfg.SelfImprove)
	}

	cfg.Memory.RequireApproval = true
	cfg.Memory.MaxWorkspaceChars = 6000
	cfg.Skills.CuratorEnabled = false
	cfg.SelfImprove.Mode = SelfImproveNudge
	cfg.SelfImprove.AuxProvider = "gemini"
	cfg.SelfImprove.AuxModel = "gemini-3.5-flash"

	if err := SaveToPath(cfg, tmpFile); err != nil {
		t.Fatalf("SaveToPath failed: %v", err)
	}
	loaded, err := LoadFromPath(tmpFile)
	if err != nil {
		t.Fatalf("LoadFromPath failed: %v", err)
	}
	if !loaded.Memory.RequireApproval || loaded.Memory.MaxWorkspaceChars != 6000 {
		t.Fatalf("MemoryConfig did not round-trip: %+v", loaded.Memory)
	}
	if loaded.Skills.CuratorEnabled {
		t.Fatalf("SkillsConfig did not round-trip: %+v", loaded.Skills)
	}
	if loaded.SelfImprove.Mode != SelfImproveNudge || loaded.SelfImprove.AuxProvider != "gemini" || loaded.SelfImprove.AuxModel != "gemini-3.5-flash" {
		t.Fatalf("SelfImproveConfig did not round-trip: %+v", loaded.SelfImprove)
	}

	// Invalid self_improve.mode must be rejected.
	badFile := filepath.Join(t.TempDir(), "bad.toml")
	if err := os.WriteFile(badFile, []byte("[self_improve]\nmode = \"magic\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFromPath(badFile); err == nil {
		t.Fatal("expected invalid self_improve.mode to be rejected")
	}

	// Negative limits must be rejected.
	negFile := filepath.Join(t.TempDir(), "neg.toml")
	if err := os.WriteFile(negFile, []byte("[memory]\nmax_user_chars = -10\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFromPath(negFile); err == nil {
		t.Fatal("expected negative memory.max_user_chars to be rejected")
	}
}
