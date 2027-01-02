package routing

import (
	"sbctl/internal/kernel"
	"testing"
)

func TestRoutingCompileSlotAndMergeInfraRules(t *testing.T) {
	t.Parallel()
	tpls := DefaultTemplates()
	plan := CompileNodePlan(tpls, NodeBinding{
		NodeID:      "node_hk",
		TemplateIDs: []string{"tpl-ai-unlock"},
		OutboundMap: map[string]string{"unlock": "warp-us"},
	})
	if len(plan.Rules) != 2 || len(plan.ActiveSlots) != 1 || plan.ActiveSlots[0] != "unlock" {
		t.Fatalf("unexpected compiled plan: %+v", plan)
	}
	if kernel.Str(plan.Rules[0]["outbound"]) != "warp-us" {
		t.Fatalf("expected slot bound to warp-us, got %v", plan.Rules[0]["outbound"])
	}
	route := M{
		"rules": []any{
			M{"action": "sniff"},
			M{"domain": []string{"custom.test"}, "outbound": "direct"},
		},
	}
	merged, hashes, tags := MergeCompiledIntoRoute(route, nil, plan)
	rules := merged["rules"].([]any)
	if len(rules) != 4 || kernel.Str(kernel.Mapping(rules[0])["action"]) != "sniff" {
		t.Fatalf("expected sniff preserved first, got %v", rules)
	}
	if len(hashes) != 2 || len(tags) != 4 {
		t.Fatalf("unexpected hashes/tags count: %d / %d", len(hashes), len(tags))
	}
}
