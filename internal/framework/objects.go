package framework

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// ObjectAs decodes one list element, a known object, into target. A value
// that is not an object is a provider bug; one that is null or unknown is an
// error at `at` whose detail is `incomplete`, the caller's own wording of why
// it must be known.
func ObjectAs(ctx context.Context, v attr.Value, target any, at path.Path, incomplete string) diag.Diagnostics {
	var diags diag.Diagnostics
	obj, ok := v.(types.Object)
	if !ok {
		diags.AddAttributeError(at, "Unexpected value type",
			fmt.Sprintf("Expected an object, got %T. This is a bug in the provider, please report it.", v))
		return diags
	}
	if obj.IsNull() || obj.IsUnknown() {
		diags.AddAttributeError(at, "Incomplete value", incomplete)
		return diags
	}
	diags.Append(obj.As(ctx, target, basetypes.ObjectAsOptions{})...)
	return diags
}
