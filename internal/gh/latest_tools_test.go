package gh

import (
	"os"
	"strings"
	"testing"
)

func TestLatestToolsGraphQL(t *testing.T) {
	if os.Getenv("LATEST_TOOLS_INTEGRATION") != "1" {
		t.Skip("Set LATEST_TOOLS_INTEGRATION=1 to run against GitHub.")
	}
	repo, token := os.Getenv("LATEST_TOOLS_TEST_REPO"), os.Getenv("LATEST_TOOLS_TEST_TOKEN")
	if repo == "" || token == "" {
		t.Fatal("Set LATEST_TOOLS_TEST_REPO and LATEST_TOOLS_TEST_TOKEN.")
	}
	t.Setenv(TokenEnv, token)
	g := GH{}
	info, err := g.Version()
	if err != nil {
		t.Fatalf("gh --version: %s", strings.ReplaceAll(err.Error(), token, "[redacted]"))
	}
	if want := os.Getenv("LATEST_GH_VERSION"); info.Number == "" || (want != "" && info.Number != want) {
		t.Fatalf("gh --version parsed version %q, want %q when set", info.Number, want)
	}
	work, err := g.OpenWork(t.Context(), "github.com", "github.com/"+repo)
	if err != nil {
		t.Fatalf("gh api graphql: %s", strings.ReplaceAll(err.Error(), token, "[redacted]"))
	}
	if !strings.EqualFold(work.Name, repo) {
		t.Errorf("gh api graphql returned repository %q, want %q", work.Name, repo)
	}
}
