package framework

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type named struct {
	Name types.String `tfsdk:"name"`
}

func TestObjectAs(t *testing.T) {
	ctx := context.Background()
	attrTypes := map[string]attr.Type{"name": types.StringType}
	at := path.Root("items").AtListIndex(0)

	var got named
	known := types.ObjectValueMust(attrTypes, map[string]attr.Value{"name": types.StringValue("Ana")})
	if diags := ObjectAs(ctx, known, &got, at, "why"); diags.HasError() || got.Name.ValueString() != "Ana" {
		t.Fatalf("known object: %v %+v", diags, got)
	}

	for _, v := range []attr.Value{types.ObjectNull(attrTypes), types.ObjectUnknown(attrTypes)} {
		diags := ObjectAs(ctx, v, &got, at, "it must be known when the thing is written")
		if !diags.HasError() || !strings.Contains(diags[0].Detail(), "when the thing is written") {
			t.Errorf("%s: %v", v, diags)
		}
	}

	if diags := ObjectAs(ctx, types.StringValue("x"), &got, at, "why"); !diags.HasError() ||
		diags[0].Summary() != "Unexpected value type" {
		t.Errorf("not an object: %v", diags)
	}
}
