package figma

import (
	"net/http"
	"testing"
)

func TestTierOf(t *testing.T) {
	cases := []struct {
		method, path string
		want         Tier
	}{
		{http.MethodGet, "/v1/files/KEY", Tier1},
		{http.MethodGet, "/v1/files/KEY/nodes", Tier1},
		{http.MethodGet, "/v1/images/KEY", Tier1},
		{http.MethodGet, "/v1/files/KEY/images", Tier2},
		{http.MethodGet, "/v1/files/KEY/variables/local", Tier2},
		{http.MethodPost, "/v1/files/KEY/comments", Tier2},
		{http.MethodPost, "/v1/dev_resources", Tier2},
		{http.MethodGet, "/v1/teams/1/projects", Tier2},
		{http.MethodGet, "/v1/files/KEY/meta", Tier3},
		{http.MethodGet, "/v1/files/KEY/styles", Tier3},
		{http.MethodGet, "/v1/teams/1/components", Tier3},
		{http.MethodGet, "/v1/me", Tier3},
		{http.MethodGet, "/v2/teams/1/folders", Tier2},
		{http.MethodGet, "/v2/folders/1/files", Tier2},
		{http.MethodGet, "/v2/folders/1/meta", Tier3},
		{http.MethodGet, "/v1/unknown/1", TierNone},
	}
	for _, tc := range cases {
		if got := tierOf(tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s = Tier %d, want %d", tc.method, tc.path, got, tc.want)
		}
	}
}
