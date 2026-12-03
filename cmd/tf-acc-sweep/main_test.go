package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
	code := run(nil, env(map[string]string{"TF_ACC": "1", "FIVENINES_API_KEY": "k", "FIVENINES_ACC_ORG_ID": "42", "FIVENINES_BASE_URL": srv.URL}), &stdout, &stderr)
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
	code := run([]string{"-dry-run"}, env(map[string]string{"TF_ACC": "1", "FIVENINES_API_KEY": "k", "FIVENINES_ACC_ORG_ID": "42", "FIVENINES_BASE_URL": srv.URL}), &stdout, &stderr)
	if code != 1 {
		t.Errorf("code %d, want 1; stderr %q", code, stderr.String())
	}
	for _, want := range []string{`organisation "Terraform CI" (slug tf-acc-ci, id 42)`, "would delete 0"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout missing %q: %q", want, stdout.String())
		}
	}
}

func TestRun_refusesWithoutTheExpectedOrganisation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(nil, env(map[string]string{"TF_ACC": "1", "FIVENINES_API_KEY": "k"}), &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "FIVENINES_ACC_ORG_ID") {
		t.Errorf("code %d, stderr %q", code, stderr.String())
	}
}

// orgServer answers as organisation 42 holding one old tf-acc- monitor and
// counts every request after the organisation lookup.
func orgServer(t *testing.T, requests, deletes *atomic.Int32) string {
	t.Helper()
	old := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/organization" {
			_, _ = w.Write([]byte(`{"organization":{"id":42,"slug":"tf-acc-ci","display_name":"Terraform CI"}}`))
			return
		}
		requests.Add(1)
		key := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		switch {
		case r.Method == http.MethodDelete:
			deletes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case key == "uptime_monitors":
			_, _ = w.Write([]byte(`{"uptime_monitors":[{"id":"m1","name":"tf-acc-m","created_at":"` + old + `"}],"meta":{"current_page":1,"total_pages":1}}`))
		default:
			_, _ = w.Write([]byte(`{"` + key + `":[],"meta":{"current_page":1,"total_pages":1}}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A key of any other organisation is refused before a single list or delete.
func TestRun_refusesAnotherOrganisation(t *testing.T) {
	var requests, deletes atomic.Int32
	url := orgServer(t, &requests, &deletes)

	var stdout, stderr bytes.Buffer
	code := run(nil, env(map[string]string{"TF_ACC": "1", "FIVENINES_API_KEY": "k", "FIVENINES_ACC_ORG_ID": "1902", "FIVENINES_BASE_URL": url}), &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "not the acceptance organisation") {
		t.Errorf("code %d, stderr %q", code, stderr.String())
	}
	if requests.Load() != 0 {
		t.Errorf("sent %d requests to the wrong organisation", requests.Load())
	}
}

// -check-org is the guard the workflow and `make testacc` run before the suite:
// it confirms the organisation and touches nothing.
func TestRun_checkOrgStopsAfterTheCheck(t *testing.T) {
	var requests, deletes atomic.Int32
	url := orgServer(t, &requests, &deletes)

	var stdout, stderr bytes.Buffer
	code := run([]string{"-check-org"}, env(map[string]string{"TF_ACC": "1", "FIVENINES_API_KEY": "k", "FIVENINES_ACC_ORG_ID": "42", "FIVENINES_BASE_URL": url}), &stdout, &stderr)
	if code != 0 || requests.Load() != 0 {
		t.Errorf("code %d, %d requests after the check, stderr %q", code, requests.Load(), stderr.String())
	}
}

// Without -dry-run the sweep really deletes, and a clean sweep exits 0: the
// other tests only reach Sweep on a dry run or a failing server.
func TestRun_deletesAndExitsZero(t *testing.T) {
	var requests, deletes atomic.Int32
	url := orgServer(t, &requests, &deletes)

	var stdout, stderr bytes.Buffer
	code := run(nil, env(map[string]string{"TF_ACC": "1", "FIVENINES_API_KEY": "k", "FIVENINES_ACC_ORG_ID": "42", "FIVENINES_BASE_URL": url}), &stdout, &stderr)
	if code != 0 || deletes.Load() != 1 || !strings.Contains(stdout.String(), "deleted 1") {
		t.Errorf("code %d, %d DELETEs, stdout %q, stderr %q", code, deletes.Load(), stdout.String(), stderr.String())
	}
}
