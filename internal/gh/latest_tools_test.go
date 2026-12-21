package gh

import (
	"encoding/json"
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
	if want := os.Getenv("LATEST_GH_VERSION"); err != nil || info.Number == "" || (want != "" && info.Number != want) {
		t.Fatalf("gh --version parsed version %q, want %q when set", info.Number, want)
	}
	out, err := g.Query(t.Context(), "github.com", "github.com/"+repo,
		`query($owner:String!, $name:String!) {
			repository(owner:$owner, name:$name) { nameWithOwner }
		}`, nil)
	var result struct {
		Data struct {
			Repository struct {
				Name string `json:"nameWithOwner"`
			}
		}
	}
	if err != nil {
		t.Fatal("gh api graphql failed for LATEST_TOOLS_TEST_REPO.")
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal("gh api graphql returned invalid JSON.")
	}
	if !strings.EqualFold(result.Data.Repository.Name, repo) {
		t.Errorf("gh api graphql returned repository %q, want %q", result.Data.Repository.Name, repo)
	}
}
