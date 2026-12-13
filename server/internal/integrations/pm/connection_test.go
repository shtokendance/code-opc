package pm

import "testing"

func TestHasDuplicateConnectionPluginID(t *testing.T) {
	existing := []ConnectionConfig{
		{
			ID:       "conn-1",
			Provider: "feishu_project",
			Name:     "飞书项目（默认）",
			PluginID: "MII_6B0D1234",
		},
		{
			ID:       "conn-2",
			Provider: "feishu_project",
			Name:     "飞书项目二号",
			PluginID: "MII_OTHER999",
		},
		{
			ID:       "conn-3",
			Provider: "jira",
			Name:     "Jira",
			PluginID: "MII_6B0D1234",
		},
	}

	if name, dup := hasDuplicateConnectionPluginID(existing, "feishu_project", "MII_6B0D1234", ""); !dup || name != "飞书项目（默认）" {
		t.Fatalf("exact match got (%q, %v), want (飞书项目（默认）, true)", name, dup)
	}
	if name, dup := hasDuplicateConnectionPluginID(existing, "feishu_project", "  mii_6b0d1234 ", ""); !dup || name != "飞书项目（默认）" {
		t.Fatalf("trimmed case-insensitive match got (%q, %v), want true", name, dup)
	}
	if name, dup := hasDuplicateConnectionPluginID(existing, "feishu_project", "MII_6B0D1234", "conn-1"); dup {
		t.Fatalf("editing own connection must not trigger duplicate, got (%q, %v)", name, dup)
	}
	if name, dup := hasDuplicateConnectionPluginID(existing, "feishu_project", "MII_OTHER999", "conn-1"); !dup || name != "飞书项目二号" {
		t.Fatalf("editing to collide with another connection got (%q, %v), want (飞书项目二号, true)", name, dup)
	}
	if _, dup := hasDuplicateConnectionPluginID(existing, "linear", "MII_6B0D1234", ""); dup {
		t.Fatal("different provider must not collide")
	}
	if _, dup := hasDuplicateConnectionPluginID(existing, "feishu_project", "   ", ""); dup {
		t.Fatal("empty plugin_id must not collide")
	}
}

func TestResolveOAuthCredentialsFromConnection(t *testing.T) {
	t.Setenv("FEISHU_OAUTH_APP_ID", "env_app_id")
	t.Setenv("FEISHU_OAUTH_APP_SECRET", "env_app_secret")

	if appID, secret := resolveOAuthCredentialsFromConnection(true, "", ""); appID != "" || secret != "" {
		t.Fatalf("connection without app creds must not fall back to env, got (%q, %q)", appID, secret)
	}
	if appID, secret := resolveOAuthCredentialsFromConnection(true, "cli_only", ""); appID != "" || secret != "" {
		t.Fatalf("connection missing app_secret must return empty, got (%q, %q)", appID, secret)
	}
	if appID, secret := resolveOAuthCredentialsFromConnection(true, "", "sec_only"); appID != "" || secret != "" {
		t.Fatalf("connection missing app_id must return empty, got (%q, %q)", appID, secret)
	}
	if appID, secret := resolveOAuthCredentialsFromConnection(true, " cli_db ", " sec_db "); appID != "cli_db" || secret != "sec_db" {
		t.Fatalf("connection with both creds got (%q, %q), want (cli_db, sec_db)", appID, secret)
	}
	if appID, secret := resolveOAuthCredentialsFromConnection(false, "", ""); appID != "env_app_id" || secret != "env_app_secret" {
		t.Fatalf("no connection env fallback got (%q, %q), want (env_app_id, env_app_secret)", appID, secret)
	}
}
