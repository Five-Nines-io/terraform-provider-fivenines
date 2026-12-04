package resources

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The server's credential re-entry rule (CredentialReentry on fivenines_server):
// a write-only secret left out of an update is kept, EXCEPT on an update that
// re-aims the row. Then every secret the row presents must be sent again, or
// the update is a 422: the API never presents a stored credential to a new
// endpoint, or an editor could point the agent at a box of their own and
// collect secrets they never knew.
//
// The provider's preserve-on-omission rule meets that one head on: a
// configuration that drops a secret and changes a trigger in the same apply
// plans fine and fails in Update. The helpers here let the two resources
// refuse it at plan time instead, from what state can see. A secret stored
// out of band (set in the dashboard, or on an imported row) is invisible to
// state, so the server's 422 stays the backstop for it; an unknown value
// decides nothing either way.

// changedString reports whether a known planned value differs from the prior
// one. An unknown plan value is never a change here: the plan cannot know
// yet, and refusing it would refuse an apply the server may accept. Null and
// "" are the same blank, the way the server's MeaningfulChanges reads blank
// to blank as no change.
func changedString(plan, state types.String) bool {
	if plan.IsUnknown() || state.IsUnknown() {
		return false
	}
	return plan.ValueString() != state.ValueString()
}

func changedInt64(plan, state types.Int64) bool {
	if plan.IsUnknown() || state.IsUnknown() || plan.IsNull() || state.IsNull() {
		return false
	}
	return plan.ValueInt64() != state.ValueInt64()
}

func changedBool(plan, state types.Bool) bool {
	if plan.IsUnknown() || state.IsUnknown() || plan.IsNull() || state.IsNull() {
		return false
	}
	return plan.ValueBool() != state.ValueBool()
}

// droppedSecret reports whether a secret the server stores is null in the
// configuration, so the update would not carry it. An unknown configured
// value is a value: it will be sent.
func droppedSecret(config types.String, stored bool) bool {
	return stored && config.IsNull()
}

// heldSecret is a secret state holds a usable copy of: the configuration set
// it and the apply sent it. A blank one is not stored as far as the server is
// concerned (its rule skips a blank stored value), so it asks for nothing.
func heldSecret(state types.String) bool {
	return !state.IsNull() && !state.IsUnknown() && !railsBlank(state.ValueString())
}

// credentialReentrySummary is the one summary both resources refuse with.
const credentialReentrySummary = "Stored credentials must be set again"

// credentialReentryDetail explains a refusal: what the plan changes, what the
// configuration no longer sets, and why the API will not keep it. It names
// attributes only and never a value: what it is about is credentials.
//
// object is "MQTT broker" or "network device", changed the triggers the plan
// changes, secrets the dropped secrets, triggers every attribute that asks
// for these secrets, and remedy the resource's own way out.
func credentialReentryDetail(object string, changed, secrets, triggers []string, remedy string) string {
	pronoun := "it"
	if len(secrets) > 1 {
		pronoun = "them"
	}
	return fmt.Sprintf("This plan changes %s, and the configuration no longer sets %s, which the %s has stored.\n\n"+
		"The API never reuses a stored credential on a new endpoint: an update that changes %s must send "+
		"every credential in use again, or the API refuses it (422). Leaving a credential out of the "+
		"configuration keeps the stored value only on an update that changes none of these.\n\n"+
		"Set %s in the configuration again for this apply (a variable keeps %s out of the file)%s.",
		nameList(changed, "and"), nameList(secrets, "and"), object,
		nameList(triggers, "or"), nameList(secrets, "and"), pronoun, remedy)
}

// nameList renders attribute names as "`a`", "`a` and `b`" or
// "`a`, `b` and `c`", with "or" in place of "and" when asked.
func nameList(names []string, conjunction string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = "`" + name + "`"
	}
	switch len(quoted) {
	case 0:
		return ""
	case 1:
		return quoted[0]
	}
	return strings.Join(quoted[:len(quoted)-1], ", ") + " " + conjunction + " " + quoted[len(quoted)-1]
}

// The address forms NetworkDevice.parse_poll_address reads a port from: a
// bracketed IPv6 address, or an address with no colon at all, each followed
// by a port with no leading zero.
var (
	bracketedIPv6WithPort = regexp.MustCompile(`^\[([^\[\]]+)\]:([1-9][0-9]{0,4})$`)
	addressWithPort       = regexp.MustCompile(`^([^:\[\]]+):([1-9][0-9]{0,4})$`)
)

// defaultSNMPPort is the port the agent polls when the address names none, so
// ":161" names the same target as no port at all.
const defaultSNMPPort = "161"

// canonicalPollAddress is NetworkDevice.canonical_poll_address on the server:
// the one spelling of a poll target, for comparing two addresses. A host name
// is downcased, an IP address written in its canonical form, and the default
// port dropped. The server reads a new spelling of the stored target
// ("SW1.LAN" over "sw1.lan", "10.0.0.1:161" over "10.0.0.1") as no change, so
// it neither asks for the community again nor refuses the update.
//
// Where this reading and the server's could differ, it leans towards "the
// same target": it downcases any address that is not an IP, where the server
// leaves an address it cannot parse as it is, and it trims Unicode spaces,
// where Ruby's strip trims ASCII ones. Calling two targets the same that the
// server calls different only lets through an update the server's 422 still
// catches; the other way round would refuse an update the server accepts.
func canonicalPollAddress(value string) string {
	s := strings.TrimSpace(value)

	address, port := s, ""
	if m := bracketedIPv6WithPort.FindStringSubmatch(s); m != nil {
		address, port = m[1], m[2]
	} else if m := addressWithPort.FindStringSubmatch(s); m != nil {
		address, port = m[1], m[2]
	}

	if ip, err := netip.ParseAddr(address); err == nil {
		address = ip.String()
		if ip.Is6() && port != "" && port != defaultSNMPPort {
			return "[" + address + "]:" + port
		}
	} else {
		address = strings.ToLower(address)
	}

	if port == "" || port == defaultSNMPPort {
		return address
	}
	return address + ":" + port
}
