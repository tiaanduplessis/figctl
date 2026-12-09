package figma

import (
	"net/http"
	"strings"
)

// Tier is a Figma REST API rate limit tier. Each tier has its own budget
// per token: Tier 1 (file, nodes, image renders) is the smallest.
type Tier int

// Rate limit tiers. TierNone marks endpoints figctl does not throttle.
const (
	TierNone Tier = iota
	Tier1
	Tier2
	Tier3
)

// tierOf returns the rate limit tier of an endpoint, following Figma's
// published table. Endpoints it does not list are not throttled.
func tierOf(method, path string) Tier {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	if len(segs) == 4 && segs[0] == "v2" && (segs[1] == "teams" || segs[1] == "folders") {
		if segs[3] == "meta" {
			return Tier3
		}
		return Tier2
	}
	if len(segs) < 2 || segs[0] != "v1" {
		return TierNone
	}
	get := method == http.MethodGet
	switch segs[1] {
	case "files":
		switch {
		case len(segs) == 3 && get:
			return Tier1
		case len(segs) == 4 && get && segs[3] == "nodes":
			return Tier1
		case len(segs) == 4 && get && (segs[3] == "meta" || segs[3] == "components" || segs[3] == "component_sets" || segs[3] == "styles"):
			return Tier3
		case len(segs) >= 4:
			// images (fills), comments, versions, variables, dev_resources
			return Tier2
		}
	case "images":
		if get {
			return Tier1
		}
	case "me", "components", "component_sets", "styles":
		return Tier3
	case "teams":
		if len(segs) == 4 && segs[3] == "projects" {
			return Tier2
		}
		return Tier3
	case "projects", "dev_resources":
		return Tier2
	}
	return TierNone
}
