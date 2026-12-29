package sbctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"sbctl/contracts"
)

func contractRequest(t *testing.T, handler http.Handler, session **http.Cookie) func(string, string, any, string, string, string) *httptest.ResponseRecorder {
	return func(method, path string, body any, origin, token, key string) *httptest.ResponseRecorder {
		t.Helper()
		var data []byte
		if body != nil {
			data = canonical(body)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(data))
		r.RemoteAddr = "127.0.0.1:1234"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r.Header.Set("X-CSRF-Token", token)
		r.Header.Set("Idempotency-Key", key)
		if cookie := *session; cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
}

func contractValidator(t *testing.T) func(string, string, int, []byte) {
	schemaDoc := object(contracts.OpenAPI)
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", schemaDoc))
	return func(path, method string, status int, b []byte) {
		t.Helper()
		schemaPath := "https://schema.sbctl.test/openapi.json#/paths/" + strings.ReplaceAll(path, "/", "~1") + "/" + method + "/responses/" + fmt.Sprint(status) + "/content/application~1json/schema"
		schema, err := compiler.Compile(schemaPath)
		if err != nil {
			t.Fatalf("compile %s: %v", path, err)
		}
		var data any
		check(json.Unmarshal(b, &data))
		if err = schema.Validate(data); err != nil {
			t.Fatalf("contract %s: %v", path, err)
		}
	}
}
