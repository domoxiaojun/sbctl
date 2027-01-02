package sbctl

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

type goListPkg struct {
	ImportPath string   `json:"ImportPath"`
	Imports    []string `json:"Imports"`
	Deps       []string `json:"Deps"`
}

func TestModularMonolithArchitectureFitness(t *testing.T) {
	t.Parallel()

	cmd := exec.Command("go", "list", "-json", "sbctl/internal/...")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -json sbctl/internal/... failed: %v", err)
	}

	pkgs := map[string]goListPkg{}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p goListPkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decode go list json: %v", err)
		}
		pkgs[p.ImportPath] = p
	}

	requiredPkgs := []string{
		"sbctl/internal/kernel",
		"sbctl/internal/sqlitepool",
		"sbctl/internal/vault",
		"sbctl/internal/qr",
		"sbctl/internal/singbox",
		"sbctl/internal/subrender",
		"sbctl/internal/publicstore",
		"sbctl/internal/geoip",
		"sbctl/internal/node",
		"sbctl/internal/billing",
		"sbctl/internal/routing",
		"sbctl/internal/user",
		"sbctl/internal/traffic",
		"sbctl/internal/query",
		"sbctl/internal/agent",
		"sbctl/internal/ops",
		"sbctl/internal/sbctl",
	}
	for _, req := range requiredPkgs {
		if _, ok := pkgs[req]; !ok {
			t.Fatalf("missing required modular monolith package %s", req)
		}
	}

	internalOnly := func(list []string) []string {
		var res []string
		for _, imp := range list {
			if strings.HasPrefix(imp, "sbctl/internal/") {
				res = append(res, imp)
			}
		}
		slices.Sort(res)
		return res
	}

	// 1. Layer 0: kernel must have zero internal dependencies.
	if got := internalOnly(pkgs["sbctl/internal/kernel"].Imports); len(got) != 0 {
		t.Fatalf("internal/kernel must have 0 internal imports, got %v", got)
	}

	// 2. Layer 1: sqlitepool, vault, qr may only import kernel among internal packages.
	for _, l1 := range []string{"sbctl/internal/sqlitepool", "sbctl/internal/vault", "sbctl/internal/qr"} {
		for _, imp := range internalOnly(pkgs[l1].Imports) {
			if imp != "sbctl/internal/kernel" {
				t.Fatalf("%s may only import sbctl/internal/kernel, found %s", l1, imp)
			}
		}
	}

	// 3. Zero-privilege publicstore invariant: transitive closure must never touch vault, sqlitepool, or domain/control packages.
	pubDeps := internalOnly(pkgs["sbctl/internal/publicstore"].Deps)
	allowedPubDeps := map[string]bool{
		"sbctl/internal/kernel":    true,
		"sbctl/internal/qr":        true,
		"sbctl/internal/singbox":   true,
		"sbctl/internal/subrender": true,
	}
	for _, dep := range pubDeps {
		if !allowedPubDeps[dep] {
			t.Fatalf("zero-privilege violation: sbctl/internal/publicstore transitively depends on %s", dep)
		}
	}

	// 4. Domain & CQRS packages must never import sibling domain packages sideways or upward into coordinator sbctl.
	siblingDomains := []string{
		"sbctl/internal/node",
		"sbctl/internal/billing",
		"sbctl/internal/routing",
		"sbctl/internal/user",
		"sbctl/internal/traffic",
		"sbctl/internal/query",
		"sbctl/internal/agent",
		"sbctl/internal/ops",
	}
	forbiddenForDomain := map[string]bool{"sbctl/internal/sbctl": true}
	for _, d := range siblingDomains {
		forbiddenForDomain[d] = true
	}
	for _, dom := range siblingDomains {
		for _, dep := range internalOnly(pkgs[dom].Deps) {
			if dep != dom && forbiddenForDomain[dep] {
				t.Fatalf("horizontal/upward coupling violation: domain package %s depends on %s", dom, dep)
			}
		}
	}
}
