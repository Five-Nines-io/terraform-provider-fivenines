package client

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// jsonKeys indexes a struct's json tag names, following the anonymous embeds
// whose fields marshal flat.
func jsonKeys(tp reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for i := 0; i < tp.NumField(); i++ {
		field := tp.Field(i)
		if field.Anonymous && field.Tag.Get("json") == "" {
			for k := range jsonKeys(field.Type) {
				keys[k] = true
			}
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}

// The serializer's contract, mirrored: everything writable is readable back,
// EXCEPT the eleven secrets, which surface only as a `<key>_set` presence
// boolean. The per-field reflective suites guard input→wire and
// response→state, but not this partition — a field added to the write side
// without its read side would pass all of them while shipping with import and
// drift detection silently broken for that attribute.
func TestInstanceWritableFieldsAreReadable(t *testing.T) {
	secrets := make(map[string]bool, len(InstanceSecretKeys))
	for _, key := range InstanceSecretKeys {
		secrets[key] = true
	}

	writable := jsonKeys(reflect.TypeOf(UpdateInstanceInput{}))
	readable := jsonKeys(reflect.TypeOf(Instance{}))

	for key := range writable {
		switch {
		case secrets[key]:
			if readable[key] {
				t.Errorf("%s is write-only but Instance declares it readable", key)
			}
			if !readable[key+"_set"] {
				t.Errorf("%s has no %s_set presence field on Instance", key, key)
			}
		case !readable[key]:
			t.Errorf("%s is writable but not readable from Instance — import and refresh cannot see it", key)
		}
	}

	// The list itself has to name real fields, or a typo in it would silently
	// exempt a credential from every guard that derives from it.
	for _, key := range InstanceSecretKeys {
		if !writable[key] {
			t.Errorf("InstanceSecretKeys names %q, which is not a writable field", key)
		}
	}
}

// Since the API made a host a member of many services, POST and PATCH
// /instances refuse with 422 deprecated_parameter any body whose instance
// object carries the host_group_id KEY, whatever its value. The provider used
// to send an explicit null on every write, so every create and update failed.
// Structurally, neither input may declare the key; on the wire, the emptiest
// create and update (the case that used to send the null) must not carry it.
func TestInstanceInputsNeverCarryHostGroupID(t *testing.T) {
	for _, tp := range []reflect.Type{
		reflect.TypeOf(CreateInstanceInput{}),
		reflect.TypeOf(UpdateInstanceInput{}),
	} {
		if jsonKeys(tp)["host_group_id"] {
			t.Errorf("%s declares host_group_id; the API refuses a write carrying that key", tp.Name())
		}
	}

	var bodies []map[string]map[string]json.RawMessage
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("%s: undecodable body: %v", r.Method, err)
		}
		bodies = append(bodies, body)
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"instance": map[string]interface{}{"id": "abc-123", "display_name": "web-1"},
		})
	})

	if _, err := c.CreateInstance(context.Background(), CreateInstanceInput{DisplayName: "web-1"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := c.UpdateInstance(context.Background(), "abc-123", `"etag"`, UpdateInstanceInput{}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if len(bodies) != 2 {
		t.Fatalf("expected a create and an update body, got %d", len(bodies))
	}
	for i, body := range bodies {
		inst, ok := body["instance"]
		if !ok {
			t.Errorf("body %d is not wrapped in an instance object: %v", i, body)
			continue
		}
		if got, present := inst["host_group_id"]; present {
			t.Errorf("body %d carries host_group_id (%s); the API refuses it with 422", i, got)
		}
	}
}

// The read side keeps the legacy id while the API still reports it, and must
// tolerate the key being null or gone once the API drops it.
func TestInstance_HostGroupIDDecodesPresentNullOrAbsent(t *testing.T) {
	for name, tc := range map[string]struct {
		raw  string
		want *int64
	}{
		"present": {`{"id":"a","host_group_id":7}`, func() *int64 { v := int64(7); return &v }()},
		"null":    {`{"id":"a","host_group_id":null}`, nil},
		"absent":  {`{"id":"a"}`, nil},
	} {
		var inst Instance
		if err := json.Unmarshal([]byte(tc.raw), &inst); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		switch {
		case tc.want == nil && inst.HostGroupID != nil:
			t.Errorf("%s: expected nil, got %d", name, *inst.HostGroupID)
		case tc.want != nil && (inst.HostGroupID == nil || *inst.HostGroupID != *tc.want):
			t.Errorf("%s: expected %d, got %v", name, *tc.want, inst.HostGroupID)
		}
	}
}
