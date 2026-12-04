package provider_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Legacy state: a state file as an earlier release of this provider wrote it,
// holding a resource type or an attribute the current schema no longer has.
// The current provider cannot produce such a state itself, so a test seeds the
// working directory with it before a step runs. resource.TestCase.WorkingDir
// makes the directory known: the harness creates its one "work*" directory
// under it before the first step and keeps its terraform.tfstate across steps.

const legacyProviderAddress = `provider["registry.terraform.io/hashicorp/fivenines"]`

// legacyStatePath is the state file of the test's working directory.
func legacyStatePath(t *testing.T, base string) string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(base, "work*"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("expected one terraform working directory under %s, found %v (%v)", base, dirs, err)
	}
	return filepath.Join(dirs[0], "terraform.tfstate")
}

// readLegacyState decodes the working directory's state file.
func readLegacyState(t *testing.T, base string) map[string]interface{} {
	t.Helper()
	raw, err := os.ReadFile(legacyStatePath(t, base))
	if err != nil {
		t.Fatalf("reading the state file: %v", err)
	}
	var state map[string]interface{}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("decoding the state file: %v", err)
	}
	return state
}

// writeLegacyState replaces the working directory's state file.
func writeLegacyState(t *testing.T, base string, state map[string]interface{}) {
	t.Helper()
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatalf("encoding the state file: %v", err)
	}
	if err := os.WriteFile(legacyStatePath(t, base), raw, 0o600); err != nil {
		t.Fatalf("writing the state file: %v", err)
	}
}

// legacyResource is one managed resource of a seeded state, with a single
// instance at schema version 0.
func legacyResource(typ, name string, attributes map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"mode":     "managed",
		"type":     typ,
		"name":     name,
		"provider": legacyProviderAddress,
		"instances": []interface{}{map[string]interface{}{
			"schema_version":       0,
			"attributes":           attributes,
			"sensitive_attributes": []interface{}{},
		}},
	}
}

// seedLegacyState writes a whole state file holding the given resources, as
// Terraform 1.9 writes one.
func seedLegacyState(t *testing.T, base string, resources ...map[string]interface{}) {
	t.Helper()
	if resources == nil {
		resources = []map[string]interface{}{}
	}
	writeLegacyState(t, base, map[string]interface{}{
		"version":           4,
		"terraform_version": "1.9.8",
		"serial":            1,
		"lineage":           "6b1e3c0a-9f0e-4d5e-8a43-2f1c7d9e5b10",
		"outputs":           map[string]interface{}{},
		"resources":         resources,
		"check_results":     nil,
	})
}

// legacyStateResources returns the "type.name" of every resource in the
// working directory's state file.
func legacyStateResources(t *testing.T, base string) []string {
	t.Helper()
	var out []string
	resources, _ := readLegacyState(t, base)["resources"].([]interface{})
	for _, r := range resources {
		m := r.(map[string]interface{})
		out = append(out, m["type"].(string)+"."+m["name"].(string))
	}
	return out
}

// v028HostGroup is a fivenines_host_group as v0.27.x and v0.28.x stored it.
func v028HostGroup(name string, id int64, groupName string) map[string]interface{} {
	return legacyResource("fivenines_host_group", name, map[string]interface{}{
		"id":         id,
		"name":       groupName,
		"position":   0,
		"created_at": "2026-01-01T00:00:00Z",
		"updated_at": "2026-01-01T00:00:00Z",
	})
}
