package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// Without TF_ACC the sweeper refuses before any request: an exported key alone
// must never delete anything.
func TestRun_refusesWithoutTFACC(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	code := run(nil, env(map[string]string{"FIVENINES_API_KEY": "k", "FIVENINES_BASE_URL": srv.URL}), &stdout, &stderr)

	if code != 2 || !strings.Contains(stderr.String(), "TF_ACC") {
		t.Errorf("code %d, stderr %q", code, stderr.String())
	}
	if hits.Load() != 0 {
		t.Errorf("sent %d requests without TF_ACC", hits.Load())
	}
}

func TestRun_refusesWithoutKey(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(nil, env(map[string]string{"TF_ACC": "1"}), &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "FIVENINES_API_KEY") {
		t.Errorf("code %d, stderr %q", code, stderr.String())
	}
}

// A key that cannot read its organisation is refused before any sweep.
func TestRun_refusesAnUnidentifiedOrganisation(t *testing.T) {
	var deletes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid token"}`))
	}))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	code := run(nil, env(map[string]string{"TF_ACC": "1", "FIVENINES_API_KEY": "k", "FIVENINES_BASE_URL": srv.URL}), &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "cannot identify the organisation") {
		t.Errorf("code %d, stderr %q", code, stderr.String())
	}
	if deletes.Load() != 0 {
		t.Errorf("sent %d DELETEs", deletes.Load())
	}
}

// The log names the organisation, and a list failure after that turns into a
// non-zero exit so the workflow step goes red.
func TestRun_namesTheOrganisationAndFailsOnErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/organization" {
			_, _ = w.Write([]byte(`{"organization":{"id":42,"slug":"tf-acc-ci","display_name":"Terraform CI"}}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	code := run([]string{"-dry-run"}, env(map[string]string{"TF_ACC": "1", "FIVENINES_API_KEY": "k", "FIVENINES_BASE_URL": srv.URL}), &stdout, &stderr)
	if code != 1 {
		t.Errorf("code %d, want 1; stderr %q", code, stderr.String())
	}
	for _, want := range []string{`organisation "Terraform CI" (slug tf-acc-ci, id 42)`, "would delete 0"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout missing %q: %q", want, stdout.String())
		}
	}
}
