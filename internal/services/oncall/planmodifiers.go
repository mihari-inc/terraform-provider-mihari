package oncall

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

// The values the API derives in a rotation (its id, its hand-off time) are
// planned from the prior state's rotation of the same name, case ignored, as
// the API keys them — never from the rotation at the same position, so
// reordering rotations plans no change of them. A participant's name is not:
// the API names participants from their accounts on every write, so a name
// changed since the last write would not match the plan.

// priorRotation is the prior state's rotation named like the planned
// rotation at rotationAt; false on create, for a new name, or while the
// planned name is unknown.
func priorRotation(ctx context.Context, plan tfsdk.Plan, state tfsdk.State, rotationAt path.Path, diags *diag.Diagnostics) (rotationModel, bool) {
	if state.Raw.IsNull() {
		return rotationModel{}, false
	}
	var name types.String
	diags.Append(plan.GetAttribute(ctx, rotationAt.AtName("name"), &name)...)
	var list types.List
	diags.Append(state.GetAttribute(ctx, path.Root("rotations"), &list)...)
	if diags.HasError() || name.IsNull() || name.IsUnknown() {
		return rotationModel{}, false
	}
	rotations, d := rotationsOf(ctx, list)
	diags.Append(d...)
	return findRotation(rotations, name.ValueString())
}

// plannedCalendarRotation reports whether the planned rotation at rotationAt is a
// calendar rotation (its source has a default, so the plan knows it unless
// the configuration does not yet).
func plannedCalendarRotation(ctx context.Context, plan tfsdk.Plan, rotationAt path.Path, diags *diag.Diagnostics) bool {
	var source types.String
	diags.Append(plan.GetAttribute(ctx, rotationAt.AtName("source"), &source)...)
	return isCalendarRotation(source)
}

// shiftMinutesModifier plans the value the API derives when shift_minutes is
// not configured: 1440 for a daily rotation, null for a weekly one and for a
// calendar rotation (whose daily cadence nothing reads). The plan is then
// exact instead of "(known after apply)".
type shiftMinutesModifier struct{}

func (shiftMinutesModifier) Description(context.Context) string {
	return "Plans 1440 for a daily rotation and null for a weekly or calendar one when shift_minutes is not configured."
}

func (m shiftMinutesModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (shiftMinutesModifier) PlanModifyInt64(ctx context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	if !req.ConfigValue.IsNull() {
		return
	}
	if plannedCalendarRotation(ctx, req.Plan, req.Path.ParentPath(), &resp.Diagnostics) {
		resp.PlanValue = types.Int64Null()
		return
	}
	var rotation types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, req.Path.ParentPath().AtName("rotation_type"), &rotation)...)
	if resp.Diagnostics.HasError() || rotation.IsNull() || rotation.IsUnknown() {
		return
	}
	switch rotation.ValueString() {
	case RotationDaily:
		resp.PlanValue = types.Int64Value(DailyShiftMinutes)
	case RotationWeekly:
		resp.PlanValue = types.Int64Null()
	}
}

// rotationIDModifier keeps a rotation's id while its name is unchanged: the
// API keeps the id of the stored rotation with the same name.
type rotationIDModifier struct{}

func (rotationIDModifier) Description(context.Context) string {
	return "Keeps the id of the prior rotation with the same name."
}

func (m rotationIDModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (rotationIDModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.PlanValue.IsUnknown() {
		return
	}
	prior, ok := priorRotation(ctx, req.Plan, req.State, req.Path.ParentPath(), &resp.Diagnostics)
	if ok && framework.Known(prior.ID) {
		resp.PlanValue = prior.ID
	}
}

// handoffTimeModifier keeps a rotation's handoff_time while neither its start
// instant nor the schedule's time zone changes (it is derived from both).
// Respelling start with another offset for the same instant keeps it known.
// A calendar rotation has none.
type handoffTimeModifier struct{}

func (handoffTimeModifier) Description(context.Context) string {
	return "Keeps the prior value unless start (as an instant) or timezone changes."
}

func (m handoffTimeModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (handoffTimeModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.PlanValue.IsUnknown() {
		return
	}
	rotationAt := req.Path.ParentPath()
	if plannedCalendarRotation(ctx, req.Plan, rotationAt, &resp.Diagnostics) {
		resp.PlanValue = types.StringNull()
		return
	}
	prior, ok := priorRotation(ctx, req.Plan, req.State, rotationAt, &resp.Diagnostics)
	if !ok || prior.HandoffTime.IsNull() || prior.HandoffTime.IsUnknown() {
		return
	}
	var planStart, planTZ, stateTZ types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, rotationAt.AtName("start"), &planStart)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("timezone"), &planTZ)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("timezone"), &stateTZ)...)
	if resp.Diagnostics.HasError() || planTZ.IsUnknown() || stateTZ.IsNull() {
		return
	}
	if sameStart(planStart, prior.Start) && strings.EqualFold(planTZ.ValueString(), stateTZ.ValueString()) {
		resp.PlanValue = prior.HandoffTime
	}
}
