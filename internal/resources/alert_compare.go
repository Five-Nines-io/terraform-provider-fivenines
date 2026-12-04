package resources

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// The read-back comparison of fivenines_alert.
//
// PUT /api/v1/workflows/{id}/alert refuses any value sent that does not read
// back unchanged ("Not kept as sent: <path>", the server's
// Workflows::AlertSpec::Kept), and what is left out reads back as the compiler
// writes it: ids, defaults, the derived host_group_ids, a later level's number,
// lists in the order the read sorts them. So the configured alert_json is never
// equal to the read back, but every value it holds is IN the read back for as
// long as nobody changes the alert elsewhere. alertKept is that check, with the
// server's rules:
//
//   - Before comparing, both sides are pruned: the keys `id`, `alert_gate_ids`,
//     `reminder_gate_ids` and `host_group_ids` are dropped at any depth, as is
//     `level` under `start.gate.data` (a later level's number is its place),
//     and `only_if_unacknowledged: false` (#59: the default, which a read never
//     writes). Then every empty value goes: null, {}, [], and objects and lists
//     holding only empty values. A list keeps its places: an empty element
//     reads as a hole, so [{}, {A}] and [{A}, {}] stay apart.
//   - An object is kept when each of ITS keys is kept in the read back's value
//     under the same key: keys only the read back has (defaults, ids) are
//     ignored.
//   - A scalar is kept when the read back holds the same JSON value. Numbers
//     compare as the server's Ruby does: an integer and a float are two values
//     (900 is not 900.0), as the server's own check refuses one for the other.
//   - A list is kept when each of its elements is matched to a distinct
//     element of the read back's list, whatever their order (the read sorts
//     destinations and some levels by id). A step (an object with a `type`:
//     a destination, a filter) is copied as sent, so it matches only an equal
//     element; any other object (a level, a route) matches an element that
//     keeps it, recursively. The read back's list may hold more.
//
// The server matches list elements greedily, this function finds a complete
// matching when one exists (Kuhn's augmenting paths), so it accepts everything
// the server accepted: an alert the server just published can never read here
// as changed, which would plan an update on every run.
//
// alertKept alone cannot see an addition (a destination added in the
// dashboard keeps every configured value) nor two levels or routes swapped, so
// Read also compares the read back with the one recorded at the last refresh
// (alertReadsAlike: alike both ways, and the ordered lists in the same order).

// alertIgnoredKeys are the keys the server's comparison never reads: ids are
// given when missing, gate id lists sit beside them, host_group_ids is derived
// from service_ids.
var alertIgnoredKeys = map[string]bool{
	"id":                true,
	"alert_gate_ids":    true,
	"reminder_gate_ids": true,
	"host_group_ids":    true,
}

const (
	alertOnlyIfUnacknowledged = "only_if_unacknowledged"
	// alertIndexSegment stands for a list index in a pruning tail: a JSON key
	// can be any string, but no key compares equal to the three names below
	// through it.
	alertIndexSegment = "\x00[]"
)

// alertLevelNumberPath is where a later level's number sits: levels[i].start.gate.data.level.
var alertLevelNumberPath = [3]string{"start", "gate", "data"}

// decodeAlertJSON parses an alert as the server would read it: numbers kept as
// written (json.Number), and the top level an object.
func decodeAlertJSON(s string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("unexpected data after the JSON value")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the alert must be a JSON object")
	}
	return obj, nil
}

// canonicalAlertJSON re-encodes raw JSON the way jsonencode() writes it: keys
// sorted, no whitespace, numbers as the server wrote them. A configuration
// that pastes a read back verbatim then plans nothing.
func canonicalAlertJSON(raw []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", err
	}
	out, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// alertKept reports whether every value of sent is kept in read, by the rules
// above. When it is not, path names the first configured value missing, in the
// server's notation (levels[0].routes[0].alert[1]).
func alertKept(sent, read any) (path string, kept bool) {
	s := pruneAlert(sent, [3]string{})
	if s == nil {
		return "", true
	}
	r := pruneAlert(read, [3]string{})
	if p := missingFromAlert(s, r, ""); p != nil {
		return *p, false
	}
	return "", true
}

// alertReadsAlike reports whether two read backs hold the same alert, ids,
// derived keys and list order aside: each keeps the other.
func alertReadsAlike(a, b any) bool {
	_, ab := alertKept(a, b)
	_, ba := alertKept(b, a)
	return ab && ba && alertOrderAlike(a, b)
}

// alertOrderedKeys name the lists whose order means something on the server,
// so that two read backs holding them in another order are two alerts: the
// escalation `levels` run in sequence, and under a level's routing `routes[i]`
// belongs to `gates[i]` (severity) or to inside / outside the schedule (time).
// Containment alone matches list elements in any order, which is right for
// what the read sorts (destinations by id) but would hide two levels or two
// routes swapped in the dashboard.
var alertOrderedKeys = map[string]bool{"levels": true, "routes": true, "gates": true}

// alertOrderAlike reports whether every ordered list both read backs hold has
// alike elements (alertReadsAlike) at the same places, at any depth below
// objects. It compares two read backs, both in the server's order, never a
// configuration with a read back.
func alertOrderAlike(a, b any) bool {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if !aok || !bok {
		return true
	}
	for key, av := range am {
		bv, ok := bm[key]
		if !ok {
			continue
		}
		al, alist := av.([]any)
		bl, blist := bv.([]any)
		if alertOrderedKeys[key] && alist && blist {
			if len(al) != len(bl) {
				return false
			}
			for i := range al {
				if !alertReadsAlike(al[i], bl[i]) {
					return false
				}
			}
			continue
		}
		if !alertOrderAlike(av, bv) {
			return false
		}
	}
	return true
}

// pruneAlert returns v with what says nothing taken out, or nil when nothing
// is left. tail is the last three segments of v's path.
func pruneAlert(v any, tail [3]string) any {
	switch t := v.(type) {
	case map[string]any:
		kept := map[string]any{}
		for key, item := range t {
			if alertIgnoredKeys[key] || (key == "level" && tail == alertLevelNumberPath) {
				continue
			}
			if b, ok := item.(bool); ok && key == alertOnlyIfUnacknowledged && !b {
				continue
			}
			if p := pruneAlert(item, shiftTail(tail, key)); p != nil {
				kept[key] = p
			}
		}
		if len(kept) == 0 {
			return nil
		}
		return kept
	case []any:
		items := make([]any, len(t))
		nonEmpty := false
		for i, item := range t {
			items[i] = pruneAlert(item, shiftTail(tail, alertIndexSegment))
			if items[i] != nil {
				nonEmpty = true
			}
		}
		if !nonEmpty {
			return nil
		}
		return items
	default:
		return v
	}
}

func shiftTail(tail [3]string, segment string) [3]string {
	return [3]string{tail[1], tail[2], segment}
}

// missingFromAlert returns the path of the first value of sent (pruned, not
// nil) that read (pruned) does not keep, or nil.
func missingFromAlert(sent, read any, path string) *string {
	switch s := sent.(type) {
	case map[string]any:
		r, ok := read.(map[string]any)
		if !ok {
			return &path
		}
		for _, key := range sortedKeys(s) {
			if p := missingFromAlert(s[key], r[key], joinAlertPath(path, key)); p != nil {
				return p
			}
		}
		return nil
	case []any:
		r, ok := read.([]any)
		if !ok {
			return &path
		}
		return missingFromAlertList(s, r, path)
	default:
		if alertScalarsEqual(sent, read) {
			return nil
		}
		return &path
	}
}

// missingFromAlertList matches each element of sent to a distinct element of
// read that keeps it, and returns the path of an element no complete matching
// can place, or nil.
func missingFromAlertList(sent, read []any, path string) *string {
	candidates := make([][]int, len(sent))
	for i, item := range sent {
		if item == nil {
			continue
		}
		for j, other := range read {
			if other != nil && alertElementKept(item, other) {
				candidates[i] = append(candidates[i], j)
			}
		}
	}

	owner := make([]int, len(read))
	for j := range owner {
		owner[j] = -1
	}
	var place func(i int, seen []bool) bool
	place = func(i int, seen []bool) bool {
		for _, j := range candidates[i] {
			if seen[j] {
				continue
			}
			seen[j] = true
			if owner[j] == -1 || place(owner[j], seen) {
				owner[j] = i
				return true
			}
		}
		return false
	}
	for i, item := range sent {
		if item == nil {
			continue
		}
		if !place(i, make([]bool, len(read))) {
			return unmatchedAlertPath(item, read, i, path)
		}
	}
	return nil
}

// alertElementKept is one list element's test: a step (an object with a
// `type`), a list or a scalar must read back equal; any other object must be
// kept in the read element.
func alertElementKept(item, other any) bool {
	if obj, ok := item.(map[string]any); ok {
		if _, isStep := obj["type"]; !isStep {
			return missingFromAlert(item, other, "") == nil
		}
	}
	return alertValuesEqual(item, other)
}

// unmatchedAlertPath names an element no matching placed, as the server does:
// deeper against the read element that is the same step but for what it added
// (its type and data equal), or for any other object the read element at its
// place; else the element itself.
func unmatchedAlertPath(item any, read []any, index int, path string) *string {
	here := fmt.Sprintf("%s[%d]", path, index)
	var other any
	if obj, ok := item.(map[string]any); ok {
		if _, isStep := obj["type"]; isStep {
			for _, candidate := range read {
				c, ok := candidate.(map[string]any)
				if ok && alertValuesEqual(c["type"], obj["type"]) && alertValuesEqual(c["data"], obj["data"]) {
					other = c
					break
				}
			}
		} else if index < len(read) {
			other = read[index]
		}
	}
	if other != nil {
		if p := missingFromAlert(item, other, here); p != nil {
			return p
		}
	}
	return &here
}

// alertValuesEqual is deep equality of two pruned values, numbers compared as
// alertScalarsEqual does.
func alertValuesEqual(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, present := y[k]
			if !present || !alertValuesEqual(v, w) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !alertValuesEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	default:
		return alertScalarsEqual(a, b)
	}
}

// alertScalarsEqual compares two JSON scalars (or nil) the way Ruby's eql?
// compares what its JSON parser returns: an integer literal is an Integer, any
// other number a Float, and an Integer never equals a Float.
func alertScalarsEqual(a, b any) bool {
	na, aNum := a.(json.Number)
	nb, bNum := b.(json.Number)
	if aNum || bNum {
		if !aNum || !bNum {
			return false
		}
		aInt, bInt := isIntegerLiteral(na), isIntegerLiteral(nb)
		if aInt != bInt {
			return false
		}
		if aInt {
			x, okx := new(big.Int).SetString(string(na), 10)
			y, oky := new(big.Int).SetString(string(nb), 10)
			return okx && oky && x.Cmp(y) == 0
		}
		x, errx := strconv.ParseFloat(string(na), 64)
		y, erry := strconv.ParseFloat(string(nb), 64)
		return errx == nil && erry == nil && x == y
	}
	switch a.(type) {
	case map[string]any, []any:
		return false
	}
	switch b.(type) {
	case map[string]any, []any:
		return false
	}
	return reflect.DeepEqual(a, b)
}

func isIntegerLiteral(n json.Number) bool {
	return !strings.ContainsAny(string(n), ".eE")
}

func joinAlertPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// Sorted so the path a diagnostic names is the same on every run.
	sort.Strings(keys)
	return keys
}
