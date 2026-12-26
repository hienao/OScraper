package config

import "testing"

func TestProductionRejectsPlaceholderSecrets(t *testing.T) {
	cfg := &Config{
		AppEnv:                  "production",
		JWTSecret:               placeholderJWTSecret,
		CredentialEncryptionKey: placeholderCredentialKey,
		AccessTokenHours:        24,
		ScrapeWorkers:           2, ScrapeQueueSize: 100, ScanWorkers: 1, ScanQueueSize: 20, MaxImageBytes: 20 << 20, JobRetentionDays: 7, LogRetentionDays: 7, DataRetentionDays: 30,
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected production placeholder secrets to be rejected")
	}
}

func TestProductionAcceptsConfiguredSecrets(t *testing.T) {
	cfg := &Config{
		AppEnv:                  "production",
		JWTSecret:               "a-strong-jwt-secret-with-more-than-32-characters",
		CredentialEncryptionKey: "abcdef0123456789abcdef0123456789",
		AccessTokenHours:        24,
		ScrapeWorkers:           2, ScrapeQueueSize: 100, ScanWorkers: 1, ScanQueueSize: 20, MaxImageBytes: 20 << 20, JobRetentionDays: 7, LogRetentionDays: 7, DataRetentionDays: 30,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestMediaRootConfiguration(t *testing.T) {
	t.Setenv("LOCAL_MEDIA_ROOT", "/legacy")
	t.Setenv("LOCAL_MEDIA_ROOTS", "")
	t.Setenv("MUSIC_MEDIA_ROOTS", "/albums, /shared/")
	cfg := Load()
	if cfg.LocalMediaRoot != "/legacy" || len(cfg.LocalMediaRoots) != 1 || len(cfg.MusicMediaRoots) != 2 || cfg.MusicMediaRoots[1] != "/shared" {
		t.Fatal("legacy or music roots lost")
	}
	t.Setenv("LOCAL_MEDIA_ROOTS", " /film/,/shared,/film ")
	cfg = Load()
	if len(cfg.LocalMediaRoots) != 2 || cfg.LocalMediaRoot != "/film" || cfg.LocalMediaRoots[1] != "/shared" {
		t.Fatal(cfg.LocalMediaRoots)
	}
	for _, value := range []string{"/", "relative", "/film/../other", ",,"} {
		t.Setenv("LOCAL_MEDIA_ROOTS", value)
		if Load().Validate() == nil {
			t.Fatalf("accepted %q", value)
		}
	}
}
