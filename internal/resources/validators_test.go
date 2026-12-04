package resources

import (
	"context"
	"regexp"
	"testing"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The instance secrets used to refuse a blank with this regex (#7); they use
// railsBlank now, the package's one blank check (#82). Every rune is checked
// so the swap cannot have changed what a secret accepts: both are the Unicode
// White_Space property, which is Ruby's [[:space:]].
func TestRailsBlank_MatchesTheSecretValidatorItReplaced(t *testing.T) {
	nonBlank := regexp.MustCompile(`[^\s\v\p{Z}\x{85}]`)
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		s := string(r)
		if railsBlank(s) == nonBlank.MatchString(s) {
			t.Errorf("U+%04X: railsBlank says %v, the #7 regex says %v", r, railsBlank(s), !nonBlank.MatchString(s))
		}
	}
}

func runNotBlank(v notBlankValidator, value types.String) []string {
	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{
		Path:        path.Root("mongodb_username"),
		ConfigValue: value,
	}, resp)
	var details []string
	for _, d := range resp.Diagnostics.Errors() {
		details = append(details, d.Summary()+": "+d.Detail())
	}
	return details
}

func TestNotBlankValidator(t *testing.T) {
	strict := notBlankValidator{detail: "stored as admin"}
	clearable := notBlankValidator{allowEmpty: true, detail: "stored as null"}

	for _, value := range []types.String{types.StringNull(), types.StringUnknown(), types.StringValue("a"),
		types.StringValue(" a "), types.StringValue("\x00")} {
		if got := runNotBlank(strict, value); got != nil {
			t.Errorf("%s: expected no error, got %q", value, got)
		}
		if got := runNotBlank(clearable, value); got != nil {
			t.Errorf("%s (clearable): expected no error, got %q", value, got)
		}
	}

	if got := runNotBlank(clearable, types.StringValue("")); got != nil {
		t.Errorf(`"" clears a clearable setting, got %q`, got)
	}
	if got := runNotBlank(strict, types.StringValue("")); len(got) != 1 {
		t.Errorf(`"" must be refused where it does not clear, got %q`, got)
	}

	for _, blank := range []string{" ", "\t\n", "\v", " ", "\u0085", " ", "　 "} {
		for _, v := range []notBlankValidator{strict, clearable} {
			got := runNotBlank(v, types.StringValue(blank))
			if len(got) != 1 {
				t.Fatalf("%q must be refused, got %q", blank, got)
			}
			// The diagnostic is the fixed detail and nothing else, so the
			// value is never echoed: the validator guards credentials.
			if got[0] != "Blank Value: "+v.detail {
				t.Errorf("%q: unexpected diagnostic %q", blank, got[0])
			}
		}
	}
}
