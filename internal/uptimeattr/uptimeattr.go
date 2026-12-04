// Package uptimeattr holds the read-only nested shapes an uptime monitor
// carries (its IP versions and its TLS certificate) once, for the resource and
// the data sources alike. The resource and data source schema packages are
// distinct types, so each builds its own schema attributes from Fields; the
// object types and the values come from here, so the three cannot drift apart.
package uptimeattr

import (
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Kind is the Terraform type of a Field.
type Kind int

const (
	String Kind = iota
	Bool
	Int64
	StringList
	// Object is a single nested object, ObjectList a list of them; both read
	// their attributes from Field.Fields.
	Object
	ObjectList
)

// Field is one computed attribute of a nested shape.
type Field struct {
	Name        string
	Kind        Kind
	Description string
	Fields      []Field
}

// PublicKeyFields is UptimeMonitorCertificate.public_key.
var PublicKeyFields = []Field{
	{Name: "type", Kind: String, Description: "RSA, EC, DSA, or the key's algorithm name (ED25519)."},
	{Name: "bits", Kind: Int64, Description: "The key size in bits; null for a key read with no size (Ed25519)."},
	{Name: "curve", Kind: String, Description: "An EC key's curve (P-256, P-384, P-521, else OpenSSL's name)."},
}

// ChainFields is one entry of UptimeMonitorCertificate.chain.
var ChainFields = []Field{
	{Name: "subject", Kind: String, Description: "The certificate's subject."},
	{Name: "issuer", Kind: String, Description: "The certificate's issuer."},
	{Name: "fingerprint", Kind: String, Description: "SHA-256 of the certificate's DER encoding, hex."},
	{Name: "issued_at", Kind: String, Description: "Its `notBefore`."},
	{Name: "expires_at", Kind: String, Description: "Its `notAfter`."},
	{Name: "is_ca", Kind: Bool, Description: "Whether it is a CA certificate."},
}

// CertificateFields is the UptimeMonitorCertificate schema. A detail a check
// could not read, or has not read yet, is null rather than guessed.
var CertificateFields = []Field{
	{Name: "fingerprint", Kind: String, Description: "SHA-256 of the certificate's DER encoding, hex."},
	{Name: "common_name", Kind: String, Description: "The subject's common name (CN), null when it has none."},
	{Name: "dns_names", Kind: StringList, Description: "The DNS names in its subjectAltName, at most 100. Null when not read; an empty list is a certificate naming none."},
	{Name: "ip_addresses", Kind: StringList, Description: "The IP addresses in its subjectAltName, at most 100. Null when not read; an empty list is a certificate naming none."},
	{Name: "names_truncated", Kind: Bool, Description: "True when a name was left out of the two lists: more than 100 of a kind, or a name longer than 253 characters."},
	{Name: "serial", Kind: String, Description: "The serial number, uppercase hex."},
	{Name: "issuer", Kind: String, Description: "The issuer's distinguished name."},
	{Name: "issued_at", Kind: String, Description: "Its `notBefore`."},
	{Name: "expires_at", Kind: String, Description: "Its `notAfter`."},
	{Name: "signature_algorithm", Kind: String, Description: "OpenSSL's name of the algorithm the issuer signed it with (a SHA-1 one reads `sha1WithRSAEncryption`)."},
	{Name: "public_key", Kind: Object, Description: "The public key's type and size, never the key itself.", Fields: PublicKeyFields},
	{Name: "tls_version", Kind: String, Description: "The TLS version the check's connection negotiated."},
	{Name: "cipher", Kind: String, Description: "The cipher suite the check's connection negotiated."},
	{Name: "chain", Kind: ObjectList, Description: "The chain the server sent, leaf first.", Fields: ChainFields},
}

// FamilyFields is one entry of the UptimeMonitor schema's `families`.
var FamilyFields = []Field{
	{Name: "family", Kind: String, Description: `The IP version: "ipv4" or "ipv6".`},
	{Name: "enabled", Kind: Bool, Description: "Whether this version is checked."},
	{Name: "status", Kind: String, Description: `This version's verdict: "unknown", "up", "down" or "recovering"; null while it is off.`},
	{Name: "disabled_reason", Kind: String, Description: `Why the version is off: "customer" (switched off), "rollout_failed" (left off by its trial checks or by a re-check after a target edit; it may answer now), "no_record" (the host has no address of that version) or "kept_ip_version" (the monitor's earlier ip_version setting kept it off). Null while it is on.`},
	{Name: "address", Kind: String, Description: "The last address this version's check tried (after any redirect, so possibly another host's); null before its first result."},
	{Name: "last_result_at", Kind: String, Description: "When this version's last result landed."},
	{Name: "last_error", Kind: String, Description: "This version's last error."},
	{Name: "certificate", Kind: Object, Description: "This version's TLS certificate as its checks read it; null until one is seen, and for a non-TLS monitor.", Fields: CertificateFields},
}

// StatusFamilyFields is one entry of the UptimeMonitorStatus schema's
// `families`, a narrower shape than FamilyFields.
var StatusFamilyFields = []Field{
	{Name: "family", Kind: String, Description: `The IP version: "ipv4" or "ipv6".`},
	{Name: "enabled", Kind: Bool, Description: "Whether this version is checked."},
	{Name: "status", Kind: String, Description: `This version's verdict: "unknown", "up", "down" or "recovering"; null while it is off.`},
	{Name: "last_result_at", Kind: String, Description: "When this version's last result landed: the field to poll after checking that version."},
}

// AttrType is the Terraform type of f.
func (f Field) AttrType() attr.Type {
	switch f.Kind {
	case Bool:
		return types.BoolType
	case Int64:
		return types.Int64Type
	case StringList:
		return types.ListType{ElemType: types.StringType}
	case Object:
		return ObjectType(f.Fields)
	case ObjectList:
		return types.ListType{ElemType: ObjectType(f.Fields)}
	default:
		return types.StringType
	}
}

// ObjectType is the object type of a nested shape.
func ObjectType(fields []Field) types.ObjectType {
	attrTypes := make(map[string]attr.Type, len(fields))
	for _, f := range fields {
		attrTypes[f.Name] = f.AttrType()
	}
	return types.ObjectType{AttrTypes: attrTypes}
}

// CertificateValue is c as a Terraform object, null when there is none.
func CertificateValue(c *client.UptimeMonitorCertificate) types.Object {
	objType := ObjectType(CertificateFields)
	if c == nil {
		return types.ObjectNull(objType.AttrTypes)
	}

	publicKey := types.ObjectNull(ObjectType(PublicKeyFields).AttrTypes)
	if c.PublicKey != nil {
		publicKey = types.ObjectValueMust(ObjectType(PublicKeyFields).AttrTypes, map[string]attr.Value{
			"type":  types.StringPointerValue(c.PublicKey.Type),
			"bits":  types.Int64PointerValue(c.PublicKey.Bits),
			"curve": types.StringPointerValue(c.PublicKey.Curve),
		})
	}

	chainType := ObjectType(ChainFields)
	chain := make([]attr.Value, 0, len(c.Chain))
	for _, entry := range c.Chain {
		chain = append(chain, types.ObjectValueMust(chainType.AttrTypes, map[string]attr.Value{
			"subject":     types.StringPointerValue(entry.Subject),
			"issuer":      types.StringPointerValue(entry.Issuer),
			"fingerprint": types.StringPointerValue(entry.Fingerprint),
			"issued_at":   types.StringPointerValue(entry.IssuedAt),
			"expires_at":  types.StringPointerValue(entry.ExpiresAt),
			"is_ca":       types.BoolPointerValue(entry.IsCA),
		}))
	}

	return types.ObjectValueMust(objType.AttrTypes, map[string]attr.Value{
		"fingerprint":         types.StringPointerValue(c.Fingerprint),
		"common_name":         types.StringPointerValue(c.CommonName),
		"dns_names":           NullableStringList(c.DNSNames),
		"ip_addresses":        NullableStringList(c.IPAddresses),
		"names_truncated":     types.BoolPointerValue(c.NamesTruncated),
		"serial":              types.StringPointerValue(c.Serial),
		"issuer":              types.StringPointerValue(c.Issuer),
		"issued_at":           types.StringPointerValue(c.IssuedAt),
		"expires_at":          types.StringPointerValue(c.ExpiresAt),
		"signature_algorithm": types.StringPointerValue(c.SignatureAlgorithm),
		"public_key":          publicKey,
		"tls_version":         types.StringPointerValue(c.TLSVersion),
		"cipher":              types.StringPointerValue(c.Cipher),
		// The API renders a missing chain as [], so an empty list, never null.
		"chain": types.ListValueMust(chainType, chain),
	})
}

// FamiliesValue is the monitor's `families`: an empty list, never null, when
// it runs a single check, so `length(...) == 0` is the test for that.
func FamiliesValue(families []client.UptimeMonitorFamily) types.List {
	objType := ObjectType(FamilyFields)
	values := make([]attr.Value, 0, len(families))
	for _, f := range families {
		values = append(values, types.ObjectValueMust(objType.AttrTypes, map[string]attr.Value{
			"family":          types.StringValue(f.Family),
			"enabled":         types.BoolValue(f.Enabled),
			"status":          types.StringPointerValue(f.Status),
			"disabled_reason": types.StringPointerValue(f.DisabledReason),
			"address":         types.StringPointerValue(f.Address),
			"last_result_at":  types.StringPointerValue(f.LastResultAt),
			"last_error":      types.StringPointerValue(f.LastError),
			"certificate":     CertificateValue(f.Certificate),
		}))
	}
	return types.ListValueMust(objType, values)
}

// StatusFamiliesValue is the status payload's `families`, empty rather than
// null for a monitor that runs a single check.
func StatusFamiliesValue(families []client.UptimeMonitorStatusFamily) types.List {
	objType := ObjectType(StatusFamilyFields)
	values := make([]attr.Value, 0, len(families))
	for _, f := range families {
		values = append(values, types.ObjectValueMust(objType.AttrTypes, map[string]attr.Value{
			"family":         types.StringValue(f.Family),
			"enabled":        types.BoolValue(f.Enabled),
			"status":         types.StringPointerValue(f.Status),
			"last_result_at": types.StringPointerValue(f.LastResultAt),
		}))
	}
	return types.ListValueMust(objType, values)
}

// NullableStringList keeps the API's null apart from its []: nil is a null
// list, an empty slice an empty one.
func NullableStringList(values []string) types.List {
	if values == nil {
		return types.ListNull(types.StringType)
	}
	return StringListValue(values)
}

// StringListValue is values as a list, empty (never null) for a nil slice.
func StringListValue(values []string) types.List {
	elems := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elems = append(elems, types.StringValue(v))
	}
	return types.ListValueMust(types.StringType, elems)
}
