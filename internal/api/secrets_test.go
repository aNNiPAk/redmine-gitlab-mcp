package api

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigEnvironmentTokens(t *testing.T) {
	t.Setenv("REDMINE_API_KEY", "redmine-env-key")
	t.Setenv("GITLAB_TOKEN", "gitlab-env-token")
	file := filepath.Join(t.TempDir(), "config.local.json")
	if err := os.WriteFile(file, []byte(`{"redmineUrl":"http://localhost","gitlabUrl":"http://localhost","gitlabProject":"42","gitlabToken":"legacy"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RedmineAPIKey != "redmine-env-key" || cfg.GitlabToken != "gitlab-env-token" {
		t.Fatal("environment credentials failed to override the file")
	}
	if got := cfg.Redactor()("legacy redmine-env-key gitlab-env-token"); got != "[redacted] [redacted] [redacted]" {
		t.Fatal("redaction forgot overridden file credentials")
	}
}
