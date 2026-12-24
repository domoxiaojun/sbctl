package sbctl

import (
	"strings"
	"testing"
)

var defaultArgon2ParamsBeforeTestInit = activeArgon2Params

func init() {
	// Keep production Argon2id parameters unchanged in non-test builds while
	// avoiding hundreds of 64 MiB hashes during unit test runs.
	activeArgon2Params = argon2Params{time: 1, memory: 1024, threads: 1}
}

func TestProductionArgon2ParametersAndHashVerification(t *testing.T) {
	want := argon2Params{time: productionArgon2Time, memory: productionArgon2Memory, threads: productionArgon2Threads}
	if defaultArgon2ParamsBeforeTestInit != want {
		t.Fatalf("unexpected default production Argon2id params: got %+v want %+v", defaultArgon2ParamsBeforeTestInit, want)
	}
	if want.format() != "m=65536,t=3,p=4" {
		t.Fatalf("unexpected production Argon2id header: %s", want.format())
	}
	encoded := passwordHashWithParams("StrongPass!2026", want)
	if !strings.HasPrefix(encoded, "$argon2id$v=19$m=65536,t=3,p=4$") {
		t.Fatalf("unexpected encoded prefix: %s", encoded)
	}
	if !passwordValidWithParams(encoded, "StrongPass!2026", want) {
		t.Fatal("valid password rejected under production Argon2id parameters")
	}
	if passwordValidWithParams(encoded, "WrongPass!2026", want) {
		t.Fatal("wrong password accepted under production Argon2id parameters")
	}
	if passwordValidWithParams(encoded, "StrongPass!2026", activeArgon2Params) {
		t.Fatal("hash with production parameters must not validate under mismatched parameters")
	}
}
