package resources

import (
	"context"
	"net"
	"regexp"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.ResourceWithValidateConfig = &instanceResource{}

// The MongoDB settings live in a side table on the server
// (HostMongodbSetting), which normalizes every write before it validates it:
// it strips the strings, stores a blank host as 127.0.0.1 and a blank auth
// source as admin, upcases the auth mechanism, and stores a blank username,
// mechanism or TLS file as null. A value the normalization changes would be
// accepted and read back different from the plan, which Terraform rejects as
// an inconsistent result after apply, so each such value is refused at plan
// time instead. The rules below mirror the server's, rule for rule, where they
// can be checked from the configuration alone.

// mongodbAuthMechanisms is HostMongodbSetting::AUTH_MECHANISMS: what the agent
// accepts (PLAIN would send the password in clear; GSSAPI, MONGODB-AWS and
// MONGODB-OIDC need libraries the agent does not bundle).
var mongodbAuthMechanisms = []string{"SCRAM-SHA-256", "SCRAM-SHA-1", "MONGODB-X509"}

const mongodbX509 = "MONGODB-X509"

// settingStringClearable is settingStringTrimmed for a field the server stores
// as null when it is blank. "" is how a configuration clears one; the state
// keeps the "" (optionalNonEmptyStringOrKeep), so the plan stays empty. Any
// other blank is refused: the server's `strip` leaves a no-break space alone
// but its `presence` reads it as blank, so the value would be stored as null
// and the state, which keeps only "", would read back null against the plan.
func settingStringClearable(description string) schema.StringAttribute {
	attribute := settingStringTrimmed(description + " Set `\"\"` to clear it; any other blank value " +
		"(whitespace only, Unicode spaces included) is refused.")
	attribute.Validators = append(attribute.Validators, notBlankValidator{allowEmpty: true,
		detail: "The API stores a value of only whitespace (Unicode spaces such as a no-break space " +
			"included) as null, so the apply could never match the plan. Set \"\" to clear the setting."})
	return attribute
}

func mongodbHost() schema.StringAttribute {
	attribute := settingString("The instance's own `mongod`: a host name, an IP address (an IPv6 one " +
		"with or without brackets), or an absolute unix socket path ending in `.sock` (at most 107 bytes; " +
		"the API refuses one on a Windows host). Each agent reads the `mongod` of its own machine. The " +
		"server stores `127.0.0.1` until one is set, so a blank value is refused: omit the attribute instead.")
	attribute.Validators = []validator.String{mongodbHostValidator{}}
	return attribute
}

func mongodbAuthSource() schema.StringAttribute {
	attribute := settingStringTrimmed("The database the MongoDB user was created in. The server stores " +
		"`admin` until one is set, so a blank value (whitespace only, Unicode spaces included) is " +
		"refused: omit the attribute instead.")
	attribute.Validators = append(attribute.Validators, notBlankValidator{detail: "The API stores a " +
		"blank value as admin (whitespace only is blank, Unicode spaces included), so the apply could " +
		"never match the plan. Omit the attribute to keep what the instance has, or write admin explicitly."})
	return attribute
}

func mongodbAuthMechanism() schema.StringAttribute {
	attribute := settingString("How the agent authenticates to MongoDB: `SCRAM-SHA-256`, `SCRAM-SHA-1` or " +
		"`MONGODB-X509`, spelled exactly so. Null on the server negotiates SCRAM (SCRAM-SHA-256, else " +
		"SCRAM-SHA-1); set `\"\"` to return to that. `MONGODB-X509` takes its identity from the client " +
		"certificate, so it needs `mongodb_tls = true` and a `mongodb_tls_certificate_key_file`.")
	attribute.Validators = []validator.String{
		// Exact case: the server upcases what it stores, so a lowercase
		// spelling would read back different from the plan.
		stringvalidator.OneOf(append([]string{""}, mongodbAuthMechanisms...)...),
	}
	return attribute
}

// The host rules of HostMongodbSetting#address_format, themselves the agent's
// own validators (fivenines_agent mongodb.py `_tcp_host` / `_socket_path`).
var (
	mongodbHostLabel      = `[A-Za-z0-9_][A-Za-z0-9_-]{0,62}`
	mongodbHostnameFormat = regexp.MustCompile(`^` + mongodbHostLabel + `(?:\.` + mongodbHostLabel + `)*\.?$`)
	mongodbIPCharacters   = regexp.MustCompile(`^[0-9A-Fa-f:.]+$`)
)

const (
	mongodbHostnameMaxLength = 253
	mongodbSocketMaxBytes    = 107
)

type mongodbHostValidator struct{}

func (v mongodbHostValidator) Description(_ context.Context) string {
	return "must be a host name, an IP address, or an absolute unix socket path ending in .sock"
}

func (v mongodbHostValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v mongodbHostValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if detail := mongodbHostProblem(req.ConfigValue.ValueString()); detail != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MongoDB Host", detail)
	}
}

// mongodbHostProblem returns why the server would refuse or rewrite value, or
// "" when it stores it as written.
func mongodbHostProblem(value string) string {
	switch {
	case railsBlank(value):
		return "The API stores a blank host as 127.0.0.1 (whitespace only is blank, Unicode spaces included), so the apply could never match the plan. " +
			"Omit the attribute to keep what the instance has, or write 127.0.0.1 explicitly."
	case strings.HasPrefix(value, "/"):
		if mongodbSocketPath(value) {
			return ""
		}
		return "A unix socket path must end in .sock, be at most 107 bytes and hold no control character."
	case mongodbIPLiteral(value) || mongodbHostname(value):
		return ""
	}
	return "Must be a host name, an IP address, or an absolute unix socket path ending in .sock " +
		"(a host name ending in .sock is read as a socket by the driver, and a scoped IPv6 address or a " +
		"CIDR is refused). Surrounding whitespace is not allowed either."
}

func mongodbSocketPath(value string) bool {
	if !strings.HasSuffix(value, ".sock") || len(value) > mongodbSocketMaxBytes {
		return false
	}
	// Ruby's [[:cntrl:]] is the Unicode Cc category, which unicode.IsControl is.
	return strings.IndexFunc(value, unicode.IsControl) < 0
}

func mongodbHostname(value string) bool {
	return len(value) <= mongodbHostnameMaxLength &&
		mongodbHostnameFormat.MatchString(value) &&
		!strings.HasSuffix(strings.ToLower(value), ".sock")
}

func mongodbIPLiteral(value string) bool {
	literal := value
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		literal = value[1 : len(value)-1]
	}
	// The character class keeps out a zone (`%eth0`) and a CIDR (`/24`), which
	// the server refuses.
	return mongodbIPCharacters.MatchString(literal) && net.ParseIP(literal) != nil
}

// ValidateConfig refuses the MongoDB settings that contradict each other in the
// configuration itself: HostMongodbSetting#x509_needs_tls, which the API would
// answer with a 422 at apply. Only values the configuration sets are checked;
// one left unset is whatever the instance stores, which only the API knows.
func (r *instanceResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var mechanism, keyFile types.String
	var tls types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("mongodb_auth_mechanism"), &mechanism)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("mongodb_tls"), &tls)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("mongodb_tls_certificate_key_file"), &keyFile)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if mechanism.IsNull() || mechanism.IsUnknown() || mechanism.ValueString() != mongodbX509 {
		return
	}

	if !tls.IsNull() && !tls.IsUnknown() && !tls.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("mongodb_tls"), "MONGODB-X509 Needs TLS",
			"mongodb_auth_mechanism = \"MONGODB-X509\" authenticates with the client certificate, which "+
				"only a TLS connection presents: set mongodb_tls = true.")
	}
	if !keyFile.IsNull() && !keyFile.IsUnknown() && railsBlank(keyFile.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("mongodb_tls_certificate_key_file"),
			"MONGODB-X509 Needs a Client Certificate",
			"mongodb_auth_mechanism = \"MONGODB-X509\" takes its identity from the client certificate: "+
				"set mongodb_tls_certificate_key_file to its path on the instance.")
	}
}
